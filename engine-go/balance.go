package main

// provider balance IVR: a gateway user dials the balance code (default
// 000), the engine answers locally (no trunk call, no minutes deducted),
// fetches the balance from the provider portal API and speaks it.
//
// The API request MUST egress via the router BD IP, never the server
// Poland IP. Path: engine -> frps vhost (127.0.0.1:7530, Host
// balance.local) -> frpc http proxy on the router -> forwarder HTTP
// proxy on 127.0.0.1:18080 -> https://provider.example.com. Credentials and the
// bearer token are never logged.

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultBalanceCode = "000"

// balanceProxyBase is where the engine reaches the router proxy.
// BALANCE_PROXY_URL overrides it (tests / alternate topology).
func balanceProxyBase() string {
	if v := strings.TrimSpace(os.Getenv("BALANCE_PROXY_URL")); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	return "http://127.0.0.1:7530"
}

func (s *Server) balanceCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.balanceCodeVal == "" {
		return defaultBalanceCode
	}
	return s.balanceCodeVal
}

type balanceSettings struct {
	BalanceCode  string `json:"balance_code"`
	ProviderHost string `json:"provider_host,omitempty"`
}

func (s *Server) settingsFile() string {
	return filepath.Join(filepath.Dir(s.cfg.TrunksFile), "settings.json")
}

func (s *Server) loadSettings() {
	data, err := os.ReadFile(s.settingsFile())
	if err != nil {
		return
	}
	var st balanceSettings
	if json.Unmarshal(data, &st) == nil {
		s.mu.Lock()
		if st.BalanceCode != "" {
			s.balanceCodeVal = st.BalanceCode
		}
		s.providerHostVal = st.ProviderHost
		s.mu.Unlock()
	}
}

func (s *Server) providerHost() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerHostVal
}

func (s *Server) saveProviderHost(host string) {
	s.mu.Lock()
	s.providerHostVal = host
	s.mu.Unlock()
	s.persistSettings()
}

func (s *Server) persistSettings() {
	s.mu.Lock()
	st := balanceSettings{BalanceCode: s.balanceCodeVal, ProviderHost: s.providerHostVal}
	s.mu.Unlock()
	data, _ := json.MarshalIndent(st, "", "  ")
	os.MkdirAll(filepath.Dir(s.settingsFile()), 0755)
	tmp := s.settingsFile() + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.settingsFile())
	}
}

func (s *Server) saveBalanceCode(code string) {
	s.mu.Lock()
	s.balanceCodeVal = code
	s.mu.Unlock()
	data, _ := json.MarshalIndent(balanceSettings{BalanceCode: code, ProviderHost: s.providerHost()}, "", "  ")
	os.MkdirAll(filepath.Dir(s.settingsFile()), 0755)
	tmp := s.settingsFile() + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.settingsFile())
	}
}

// pickBalanceTrunk: assigned trunk first; shared user -> first enabled
// trunk with API credentials. Returns nil when none qualify.
func (s *Server) pickBalanceTrunk(u GwUser) *Trunk {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.AssignedTrunk != "" {
		for _, t := range s.trunks {
			if t.User == u.AssignedTrunk && t.Enabled && t.ApiUser != "" && t.ApiPass != "" {
				return t
			}
		}
		if !u.AllowFallback {
			return nil
		}
	}
	for _, t := range s.trunks {
		if t.Enabled && t.ApiUser != "" && t.ApiPass != "" {
			return t
		}
	}
	return nil
}

// parseBalance extracts the balance from an provider /api/clients/me body.
func parseBalance(data []byte) (float64, error) {
	var body struct {
		Balance *float64 `json:"balance"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return 0, err
	}
	if body.Balance == nil {
		return 0, fmt.Errorf("balance field missing")
	}
	return *body.Balance, nil
}

// parseBalanceStream scans top-level JSON keys and returns as soon as
// "balance" is read, without waiting for the huge CDR/payments tail
// of /api/clients/me (the cause of the 20s+ 502s).
func parseBalanceStream(r io.Reader) (float64, error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return 0, fmt.Errorf("unexpected JSON start")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, err
		}
		key, _ := keyTok.(string)
		if key == "balance" {
			var bal float64
			if err := dec.Decode(&bal); err != nil {
				return 0, err
			}
			return bal, nil
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return 0, err
		}
	}
	return 0, fmt.Errorf("balance field missing")
}

func parseToken(data []byte) (string, error) {
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", err
	}
	if body.Token == "" {
		return "", fmt.Errorf("token missing")
	}
	return body.Token, nil
}

// Token cache: provider JWTs live about a day; caching avoids a login
// round-trip (and its latency) on every 000 call.
type cachedToken struct {
	token string
	exp   time.Time
}

var (
	tokenCacheMu sync.Mutex
	tokenCache   = map[string]cachedToken{}
)

// Balance cache: /api/clients/me is slow (huge body), so a fresh
// cached value (60s) answers 000 instantly and a background prefetch
// every 5 minutes keeps it warm for trunks with API credentials.
type cachedBalance struct {
	balance float64
	at      time.Time
}

var (
	balanceCacheMu sync.Mutex
	balanceCache   = map[string]cachedBalance{}
	balanceErrors  = map[string]string{}
)

// trunkBalanceInfo returns the cached balance for the panel:
// balance (nil when never fetched), checked-at time and last error.
func trunkBalanceInfo(apiUser string) (interface{}, string, string) {
	if apiUser == "" {
		return nil, "", ""
	}
	balanceCacheMu.Lock()
	defer balanceCacheMu.Unlock()
	errText := balanceErrors[apiUser]
	c, ok := balanceCache[apiUser]
	if !ok {
		return nil, "", errText
	}
	return c.balance, c.at.Format(time.RFC3339), errText
}

// Balance egress IP: fetched through the same router proxy
// (GET /egress-ip -> forwarder -> https://api.ipify.org from the
// router), so the panel shows exactly which IP provider sees for
// balance checks. Cached 5 minutes.
var (
	egressMu      sync.Mutex
	egressIPVal   string
	egressIPAt    time.Time
	egressIPError string
)

const egressIPTTL = 5 * time.Minute

func balanceEgressInfo() (string, string, string) {
	egressMu.Lock()
	defer egressMu.Unlock()
	checked := ""
	if !egressIPAt.IsZero() {
		checked = egressIPAt.Format(time.RFC3339)
	}
	return egressIPVal, checked, egressIPError
}

func fetchBalanceEgressIP(base string) (string, error) {
	return fetchEgressIP(base, false)
}

// fetchEgressIP reads the router public IP through the relay proxy.
// force bypasses the cache so the router heartbeat proves the relay
// is alive right now, not five minutes ago.
func fetchEgressIP(base string, force bool) (string, error) {
	egressMu.Lock()
	if !force && egressIPVal != "" && time.Since(egressIPAt) < egressIPTTL {
		ip := egressIPVal
		egressMu.Unlock()
		return ip, nil
	}
	egressMu.Unlock()
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", base+"/egress-ip", nil)
	if err != nil {
		return "", err
	}
	req.Host = "balance.local"
	resp, err := client.Do(req)
	if err != nil {
		egressMu.Lock()
		egressIPError = err.Error()
		egressMu.Unlock()
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	ip := strings.TrimSpace(string(body))
	if resp.StatusCode != http.StatusOK || net.ParseIP(ip) == nil {
		err = fmt.Errorf("egress-ip status %d", resp.StatusCode)
		egressMu.Lock()
		egressIPError = err.Error()
		egressMu.Unlock()
		return "", err
	}
	egressMu.Lock()
	changed := egressIPVal != ip || egressIPError != ""
	egressIPVal, egressIPAt, egressIPError = ip, time.Now(), ""
	egressMu.Unlock()
	if changed {
		log.Printf("Router relay connected, egress IP %s via router", ip)
	}
	return ip, nil
}

// routerHeartbeatOnce proves the router/SBC relay is alive by
// fetching its egress IP through the relay proxy. It needs no trunk
// and no balance credentials: a fresh install with only the relay
// client running must already show Router: Connected in the panel.
func routerHeartbeatOnce(base string) error {
	_, err := fetchEgressIP(base, true)
	return err
}

// routerHeartbeatLoop keeps router.connected/egress_ip/last_seen
// fresh from the relay alone, every 30 seconds.
func (s *Server) routerHeartbeatLoop() {
	wasConnected := false
	for {
		err := routerHeartbeatOnce(balanceProxyBase())
		if err != nil {
			if wasConnected {
				log.Printf("Router relay heartbeat failed: %v", err)
			}
			wasConnected = false
		} else {
			wasConnected = true
		}
		time.Sleep(30 * time.Second)
	}
}

func storeBalanceError(apiUser string, err error) {
	balanceCacheMu.Lock()
	if err == nil {
		delete(balanceErrors, apiUser)
	} else {
		balanceErrors[apiUser] = err.Error()
	}
	balanceCacheMu.Unlock()
}

// normalizeApiBase defaults the provider portal API base to
// https://<trunk SIP host>. A stored api_base on an unrelated domain
// (for example the panel/settings domain saved by mistake) must never
// override the trunk provider: it would send balance login to the
// wrong site and fail with 404. An explicit api_base on the same
// provider domain (portal subdomain) is kept.
func normalizeApiBase(host, apiBase string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	apiBase = strings.TrimSuffix(strings.TrimSpace(apiBase), "/")
	if host == "" {
		return apiBase
	}
	if apiBase == "" {
		return "https://" + host
	}
	if !strings.Contains(apiBase, "://") {
		apiBase = "https://" + apiBase
	}
	rest := apiBase[strings.Index(apiBase, "://")+3:]
	apiHost := strings.ToLower(strings.SplitN(rest, "/", 2)[0])
	apiHost = strings.SplitN(apiHost, ":", 2)[0]
	if apiHost == "" || !sameProviderDomain(host, apiHost) {
		return "https://" + host
	}
	return apiBase
}

func sameProviderDomain(a, b string) bool {
	if a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a) {
		return true
	}
	lastTwo := func(h string) string {
		parts := strings.Split(h, ".")
		if len(parts) <= 2 {
			return h
		}
		return strings.Join(parts[len(parts)-2:], ".")
	}
	return lastTwo(a) == lastTwo(b)
}

// pushProviderConfig tells the relay forwarder which provider host /
// API base to use, so GUI trunk values take effect without editing
// forwarder environment variables on the router/PC. The trunk host
// always wins: settings/provider defaults never override it.
func pushProviderConfig(host, apiBase string) error {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" && strings.TrimSpace(apiBase) == "" {
		return nil
	}
	apiBase = normalizeApiBase(host, apiBase)
	body, _ := json.Marshal(map[string]string{"provider_host": host, "provider_api_base": apiBase})
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("POST", balanceProxyBase()+"/provider-config", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Host = "balance.local"
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("relay/forwarder unreachable for provider config: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == 404 {
		// Older forwarder without /provider-config: keep going with
		// its built-in provider; balance error will say if it fails.
		log.Printf("Relay forwarder is old (no provider-config); update relay client to use GUI provider host")
		return nil
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("forwarder rejected provider config (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	log.Printf("Provider config pushed to relay: host=%s api_base=%s", host, apiBase)
	return nil
}

func humanBalanceError(stage string, status int, detail string) error {
	detail = strings.TrimSpace(detail)
	if len(detail) > 180 {
		detail = detail[:180]
	}
	switch {
	case status == 401 || status == 403:
		return fmt.Errorf("provider %s rejected credentials (HTTP %d) - check balance API username/password", stage, status)
	case status == 502 || status == 503 || status == 504:
		if detail != "" {
			return fmt.Errorf("provider %s failed via relay (HTTP %d): %s - check provider API base in trunk API settings and relay connection", stage, status, detail)
		}
		return fmt.Errorf("provider %s failed via relay (HTTP %d) - check provider API base in trunk API settings and relay connection", stage, status)
	case status != 0:
		if detail != "" {
			return fmt.Errorf("provider %s failed (HTTP %d): %s", stage, status, detail)
		}
		return fmt.Errorf("provider %s failed (HTTP %d)", stage, status)
	default:
		return fmt.Errorf("provider %s failed: %s", stage, detail)
	}
}

// refreshTrunkBalance forces a live fetch through the router proxy
// (panel Check balance button), bypassing the cache.
func refreshTrunkBalance(apiUser, apiPass string) (float64, error) {
	return refreshTrunkBalanceFor("", "", apiUser, apiPass)
}

func refreshTrunkBalanceFor(host, apiBase, apiUser, apiPass string) (float64, error) {
	if err := pushProviderConfig(host, apiBase); err != nil {
		storeBalanceError(apiUser, err)
		return 0, err
	}
	fetchBalanceEgressIP(balanceProxyBase())
	bal, err := fetchProviderBalanceLive(balanceProxyBase(), apiUser, apiPass)
	if err == nil {
		storeBalanceCache(apiUser, bal)
		storeBalanceError(apiUser, nil)
	} else {
		storeBalanceError(apiUser, err)
	}
	return bal, err
}

const balanceCacheTTL = 60 * time.Second

func cachedBalanceFresh(apiUser string) (float64, bool) {
	balanceCacheMu.Lock()
	defer balanceCacheMu.Unlock()
	c, ok := balanceCache[apiUser]
	if ok && time.Since(c.at) < balanceCacheTTL {
		return c.balance, true
	}
	return 0, false
}

func storeBalanceCache(apiUser string, balance float64) {
	balanceCacheMu.Lock()
	balanceCache[apiUser] = cachedBalance{balance: balance, at: time.Now()}
	balanceCacheMu.Unlock()
}

// prefetchBalancesLoop warms the balance cache in the background so
// dialling 000 answers instantly. Still via the router proxy only.
func (s *Server) prefetchBalancesLoop() {
	for {
		s.mu.Lock()
		type cred struct{ host, apiBase, user, pass string }
		var creds []cred
		seen := map[string]bool{}
		for _, t := range s.trunks {
			if t.Enabled && t.ApiUser != "" && t.ApiPass != "" && !seen[t.ApiUser] {
				seen[t.ApiUser] = true
				creds = append(creds, cred{t.Host, t.ApiBase, t.ApiUser, t.ApiPass})
			}
		}
		s.mu.Unlock()
		if len(creds) > 0 {
			if _, err := fetchBalanceEgressIP(balanceProxyBase()); err != nil {
				log.Printf("Balance egress IP check failed: %v", err)
			}
		}
		for _, c := range creds {
			if err := pushProviderConfig(c.host, c.apiBase); err != nil {
				storeBalanceError(c.user, err)
				log.Printf("Balance prefetch failed: %v", err)
				continue
			}
			if bal, err := fetchProviderBalanceLive(balanceProxyBase(), c.user, c.pass); err == nil {
				storeBalanceCache(c.user, bal)
				storeBalanceError(c.user, nil)
				log.Printf("Balance prefetch ok for trunk api user")
			} else {
				storeBalanceError(c.user, err)
				log.Printf("Balance prefetch failed: %v", err)
			}
		}
		time.Sleep(5 * time.Minute)
	}
}

func tokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Now().Add(time.Hour)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Now().Add(time.Hour)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp == 0 {
		return time.Now().Add(time.Hour)
	}
	return time.Unix(claims.Exp, 0).Add(-5 * time.Minute)
}

func balanceRequest(client *http.Client, method, url string, body []byte, token string) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Host = "balance.local"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	resp, err := client.Do(req)
	log.Printf("Balance API %s %s took %s err=%v", method, url, time.Since(start).Round(time.Millisecond), err != nil)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, nil
}

// balanceMeRequest streams /api/clients/me and stops reading once the
// balance field is parsed; the CDR tail is never downloaded.
func balanceMeRequest(client *http.Client, url, token string) (int, float64, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Host = "balance.local"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Balance API GET %s took %s err=true", url, time.Since(start).Round(time.Millisecond))
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		log.Printf("Balance API GET %s took %s status=%d", url, time.Since(start).Round(time.Millisecond), resp.StatusCode)
		return resp.StatusCode, 0, nil
	}
	var body io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, gerr := gzip.NewReader(resp.Body)
		if gerr != nil {
			return resp.StatusCode, 0, gerr
		}
		defer gz.Close()
		body = gz
	}
	bal, perr := parseBalanceStream(body)
	log.Printf("Balance API GET %s took %s err=%v", url, time.Since(start).Round(time.Millisecond), perr != nil)
	return resp.StatusCode, bal, perr
}

// fetchProviderBalance logs in (cached token when valid) and reads the
// balance through the router proxy, retrying once on failure.
// base is injectable for tests. Secrets are never logged.
func fetchProviderBalance(base, apiUser, apiPass string) (float64, error) {
	if bal, ok := cachedBalanceFresh(apiUser); ok {
		return bal, nil
	}
	// Stale fallback: provider can take 23-27s; never make the caller
	// wait when a last-known balance exists. Refresh in background.
	balanceCacheMu.Lock()
	stale, hasStale := balanceCache[apiUser]
	balanceCacheMu.Unlock()
	if hasStale {
		go func() {
			if bal, err := fetchProviderBalanceLive(base, apiUser, apiPass); err == nil {
				storeBalanceCache(apiUser, bal)
			}
		}()
		log.Printf("Balance served from stale cache (age %s)", time.Since(stale.at).Round(time.Second))
		return stale.balance, nil
	}
	bal, err := fetchProviderBalanceLive(base, apiUser, apiPass)
	if err == nil {
		storeBalanceCache(apiUser, bal)
	}
	return bal, err
}

func fetchProviderBalanceLive(base, apiUser, apiPass string) (float64, error) {
	client := &http.Client{Timeout: 65 * time.Second}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		tokenCacheMu.Lock()
		cached, ok := tokenCache[apiUser]
		tokenCacheMu.Unlock()
		token := ""
		if ok && time.Now().Before(cached.exp) {
			token = cached.token
		} else {
			loginBody, _ := json.Marshal(map[string]string{
				"username": apiUser, "password": apiPass})
			status, data, err := balanceRequest(client, "POST", base+"/api/login", loginBody, "")
			if err != nil {
				lastErr = humanBalanceError("login", 0, err.Error())
				continue
			}
			if status != 200 {
				lastErr = humanBalanceError("login", status, string(data))
				continue
			}
			token, err = parseToken(data)
			if err != nil {
				lastErr = err
				continue
			}
			tokenCacheMu.Lock()
			tokenCache[apiUser] = cachedToken{token: token, exp: tokenExpiry(token)}
			tokenCacheMu.Unlock()
		}
		status, bal, err := balanceMeRequest(client, base+"/api/clients/me", token)
		if err != nil {
			lastErr = err
			continue
		}
		if status == 401 || status == 403 {
			// Stale cached token: drop it and retry with a fresh login.
			tokenCacheMu.Lock()
			delete(tokenCache, apiUser)
			tokenCacheMu.Unlock()
			lastErr = humanBalanceError("balance fetch", status, "")
			continue
		}
		if status != 200 {
			lastErr = humanBalanceError("balance fetch", status, "")
			continue
		}
		return bal, nil
	}
	return 0, lastErr
}

// balanceSpeechText renders e.g. 123.45 as digit words for prompts/logs.
func balanceSpeechText(balance float64) string {
	neg := balance < 0
	if neg {
		balance = -balance
	}
	whole := int64(balance)
	frac := int64(math.Round((balance - float64(whole)) * 100))
	if frac == 100 {
		whole++
		frac = 0
	}
	text := strconv.FormatInt(whole, 10) + "." + fmt.Sprintf("%02d", frac)
	if neg {
		text = "-" + text
	}
	return text
}

// digitToneFrames builds PCMU frames: one DTMF tone per digit (and a
// low beep for the decimal point), used when no digit prompt wavs exist.
func digitToneFrames(text string) [][]byte {
	dtmf := map[byte][2]float64{
		'1': {697, 1209}, '2': {697, 1336}, '3': {697, 1477},
		'4': {770, 1209}, '5': {770, 1336}, '6': {770, 1477},
		'7': {852, 1209}, '8': {852, 1336}, '9': {852, 1477},
		'0': {941, 1336}, '.': {440, 440}, '-': {350, 350},
	}
	var frames [][]byte
	silence := make([]byte, 160)
	for i := range silence {
		silence[i] = 0x7f
	}
	for i := 0; i < len(text); i++ {
		f, ok := dtmf[text[i]]
		if !ok {
			continue
		}
		// 300 ms tone, 150 ms gap, 8 kHz mono.
		samples := make([]int16, 2400)
		for n := range samples {
			t := float64(n) / 8000
			v := 6000*math.Sin(2*math.Pi*f[0]*t) + 6000*math.Sin(2*math.Pi*f[1]*t)
			samples[n] = int16(v)
		}
		ulaw := pcm16ToUlaw(samples)
		for j := 0; j+160 <= len(ulaw); j += 160 {
			frames = append(frames, ulaw[j:j+160])
		}
		for j := 0; j < 7; j++ {
			frames = append(frames, silence)
		}
	}
	return frames
}

// handleIvrCall answers the gateway user locally. Dialling the balance
// code (default 000) opens a DTMF menu; 001-003 announce directly.
// No trunk INVITE, no minute deduction.
func (s *Server) handleIvrCall(msg *SipMessage, addr *net.UDPAddr, username string, gwUser GwUser, code string) {
	trunk := s.pickBalanceTrunk(gwUser)
	if code == s.balanceCode() && trunk == nil {
		s.transport.Send(BuildResponse(msg, 503, "Service Unavailable", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
		log.Printf("Balance call %s: no trunk with API credentials", username)
		return
	}
	_, userRemotePort := SdpParse(msg.Body)
	leg := &Leg{
		CallID: msg.Get("call-id"), Dest: code, Addr: addr, Kind: "gateway-user",
		RemoteURI: fmt.Sprintf("sip:%s@%s", username, hostPort(addr.IP.String(), addr.Port)),
		LocalTag:  NewTag(), RemoteTag: msg.Tag("from"),
		LocalUser: ivrLocalUser(trunk), RemoteUser: username, Trunk: trunk,
		InviteMsg: msg, CSeq: msg.CSeqNum(), UserRTPPort: s.gwUserRtpLocalPort(),
		UserRemoteIP: addr.IP.String(), UserRemotePort: userRemotePort,
		Inbound: true, Ivr: true,
	}
	leg.RouteSet = RouteSetForDialog(msg, true)
	leg.LocalURI = HeaderURI(msg.Get("to"))
	leg.RemoteDialogURI = HeaderURI(msg.Get("from"))
	if cu := ContactURI(msg); cu != "" {
		leg.RemoteURI = cu
	}
	leg.LocalHost = UriHost(msg.Get("to"))
	if leg.LocalHost == "" {
		leg.LocalHost = s.cfg.GatewayRealm
	}
	leg.RemoteHost = UriHost(msg.Get("from"))
	if leg.RemoteHost == "" {
		leg.RemoteHost = s.cfg.GatewayRealm
	}
	s.mu.Lock()
	s.legs[leg.CallID] = leg
	s.mu.Unlock()

	rtp, err := s.newRTPSession(leg.UserRTPPort, leg.UserRemoteIP, leg.UserRemotePort)
	if rtp != nil {
		rtp.Kind = "balance-user"
		rtp.EventPt = sdpTelephoneEventPt(msg.Body)
		rtp.Start()
	}
	if err != nil {
		log.Printf("Balance RTP bind failed: %v", err)
	}
	leg.RTP = rtp
	leg.Answered = true
	leg.StartedAt = time.Now()
	// Register the DTMF collector before answering so a key pressed
	// the instant the call connects (barge-in) is never lost.
	digits := make(chan string, 16)
	leg.DtmfSink = func(d, method string) {
		logDtmf(d, method, "balance-user")
		select {
		case digits <- d:
		default:
		}
	}
	if rtp != nil {
		rtp.DetectInband = true
		rtp.OnDigit = func(d string) {
			select {
			case digits <- d:
			default:
			}
		}
	}
	sdp := SdpOfferEvent(s.GwIPFor(addr), s.GwRtpAdvertisePort(addr, leg.UserRTPPort), sdpTelephoneEventPt(msg.Body))
	s.transport.Send(buildResponseContact(msg, 200, "OK", s.GwIPFor(addr), s.GwPortFor(addr), leg.LocalTag, sdp, nil, code), addr)
	log.Printf("IVR call %s code %s (local, free)", username, code)

	go func() {
		if rtp != nil {
			silence := make([]byte, 160)
			for i := range silence {
				silence[i] = 0x7f
			}
			for i := 0; i < 25; i++ {
				rtp.SendAudioFrame(silence)
				time.Sleep(40 * time.Millisecond)
			}
		}
		if code == s.balanceCode() {
			s.ivrMenu(rtp, digits, username, gwUser, trunk)
		} else {
			s.announceIvr(rtp, code, username, gwUser, trunk, nil)
		}
		s.SendBye(leg, "")
		s.TeardownLeg(leg)
	}()
}

// ivrMenu: 1 balance, 2 remaining minutes, 3 trunk status,
// 4 last call, 0 repeat menu, # exit. 15s timeout, barge-in.
func (s *Server) ivrMenu(rtp *RTPSession, digits chan string, username string, gwUser GwUser, trunk *Trunk) {
	for {
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, name := range []string{"menu", "en-menu"} {
				if frames, ok := s.prompts[name]; ok && rtp != nil {
					rtp.PlayWav(frames, stop)
				}
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
		var digit string
		select {
		case digit = <-digits:
			close(stop)
			<-done
		case <-done:
			select {
			case digit = <-digits:
			case <-time.After(15 * time.Second):
				return
			}
		case <-time.After(45 * time.Second):
			close(stop)
			<-done
			return
		}
		log.Printf("IVR menu %s pressed %s", username, digit)
		switch digit {
		case "#":
			return
		case "0":
			continue
		case "1":
			s.announceIvr(rtp, s.balanceCode(), username, gwUser, trunk, digits)
		case "2":
			s.announceIvr(rtp, "001", username, gwUser, trunk, digits)
		case "3":
			s.announceIvr(rtp, "002", username, gwUser, trunk, digits)
		case "4":
			s.announceIvr(rtp, "003", username, gwUser, trunk, digits)
		default:
			continue
		}
		// Drain keys pressed during the announcement.
		for {
			select {
			case <-digits:
				continue
			default:
			}
			break
		}
	}
}

// announceIvr speaks one info item: 2 sets (Bangla + English).
func (s *Server) announceIvr(rtp *RTPSession, code, username string, gwUser GwUser, trunk *Trunk, digits chan string) {
	type ivrResult struct {
		sp  ivrSpeech
		err error
	}
	resCh := make(chan ivrResult, 1)
	go func() {
		sp, e := s.ivrInfo(code, username, gwUser, trunk)
		resCh <- ivrResult{sp, e}
	}()
	if code == s.balanceCode() && rtp != nil {
		// Only say please-wait when no cached balance can answer now.
		if _, fresh := cachedBalanceFresh(trunk.ApiUser); !fresh {
			balanceCacheMu.Lock()
			_, hasStale := balanceCache[trunk.ApiUser]
			balanceCacheMu.Unlock()
			if !hasStale {
				if frames, ok := s.prompts["please-wait"]; ok {
					rtp.PlayWav(frames, nil)
				}
			}
		}
	}
	res := <-resCh
	if rtp == nil {
		return
	}
	if res.err != nil {
		log.Printf("IVR %s for %s failed: %v", code, username, res.err)
		for i := 0; i < 2; i++ {
			played := false
			for _, name := range []string{"balance-error", "en-balance-error"} {
				if frames, ok := s.prompts[name]; ok {
					rtp.PlayWav(frames, nil)
					played = true
				}
			}
			if !played {
				rtp.PlayWav(digitToneFrames("."), nil)
			}
			if i == 0 {
				time.Sleep(500 * time.Millisecond)
			}
		}
		return
	}
	for i := 0; i < 2; i++ {
		s.speakIvrPhrase(rtp, res.sp, "")
		s.speakIvrPhrase(rtp, res.sp, "en-")
		if i == 0 {
			time.Sleep(500 * time.Millisecond)
		}
	}
}

func ivrLocalUser(trunk *Trunk) string {
	if trunk == nil {
		return "ivr"
	}
	return trunk.User
}

// ivrSpeech is one announcement: prompt, then either a natural amount,
// digit-by-digit text (phone numbers), or the unlimited phrase.
type ivrSpeech struct {
	prompt    string
	amount    float64
	hasAmount bool
	money     bool // amount is taka.poisha
	digits    string
	unlimited bool
	suffix    string // prompt after the amount, e.g. seconds
}

func (s *Server) speakIvrPhrase(rtp *RTPSession, sp ivrSpeech, prefix string) {
	if sp.unlimited {
		if frames, ok := s.prompts[prefix+"unlimited"]; ok {
			rtp.PlayWav(frames, nil)
			return
		}
	}
	if frames, ok := s.prompts[prefix+sp.prompt]; ok {
		rtp.PlayWav(frames, nil)
	}
	if sp.hasAmount {
		if sp.money {
			s.speakMoney(rtp, sp.amount, prefix)
		} else {
			s.speakAmount(rtp, int64(math.Round(sp.amount)), prefix)
		}
	}
	if sp.digits != "" {
		s.speakDigits(rtp, sp.digits, prefix)
	}
	if sp.suffix != "" {
		if frames, ok := s.prompts[prefix+sp.suffix]; ok {
			rtp.PlayWav(frames, nil)
		}
	}
}

// amountWords decomposes n (lakh system) into prompt names for a
// language prefix: "" Bangla (n0..n99, hundred/thousand/lakh),
// "en-" English (en-n0..en-n19, tens, en-hundred/...).
func amountWords(n int64, prefix string) []string {
	if n == 0 {
		return []string{prefix + "n0"}
	}
	var out []string
	part := func(v int64, scale string) {
		if v == 0 {
			return
		}
		out = append(out, numberWords(v, prefix)...)
		out = append(out, prefix+scale)
	}
	part(n/100000, "lakh")
	n %= 100000
	part(n/1000, "thousand")
	n %= 1000
	part(n/100, "hundred")
	n %= 100
	if n > 0 {
		out = append(out, numberWords(n, prefix)...)
	}
	return out
}

// numberWords speaks 1..99 (also used for lakh/thousand multipliers).
func numberWords(n int64, prefix string) []string {
	if n >= 100 {
		return amountWords(n, prefix)
	}
	if prefix == "" {
		return []string{fmt.Sprintf("n%d", n)}
	}
	if n < 20 || n%10 == 0 {
		return []string{fmt.Sprintf("en-n%d", n)}
	}
	return []string{fmt.Sprintf("en-n%d", n-n%10), fmt.Sprintf("en-n%d", n%10)}
}

func (s *Server) speakAmount(rtp *RTPSession, n int64, prefix string) {
	for _, name := range amountWords(n, prefix) {
		if frames, ok := s.prompts[name]; ok {
			rtp.PlayWav(frames, nil)
		} else {
			s.speakDigits(rtp, strconv.FormatInt(n, 10), prefix)
			return
		}
	}
}

// speakMoney: 125.50 -> amount words + taka + fifty + poisha.
func (s *Server) speakMoney(rtp *RTPSession, balance float64, prefix string) {
	if balance < 0 {
		if frames, ok := s.prompts[prefix+"minus"]; ok {
			rtp.PlayWav(frames, nil)
		}
		balance = -balance
	}
	whole := int64(balance)
	frac := int64(math.Round((balance - float64(whole)) * 100))
	if frac == 100 {
		whole++
		frac = 0
	}
	s.speakAmount(rtp, whole, prefix)
	if frames, ok := s.prompts[prefix+"taka"]; ok {
		rtp.PlayWav(frames, nil)
	}
	if frac > 0 {
		s.speakAmount(rtp, frac, prefix)
		if frames, ok := s.prompts[prefix+"poisha"]; ok {
			rtp.PlayWav(frames, nil)
		}
	}
}

// speakDigits speaks digit prompts when present, DTMF tones otherwise.
func (s *Server) speakDigits(rtp *RTPSession, text, prefix string) {
	digitNames := map[byte]string{'0': prefix + "zero", '1': prefix + "one", '2': prefix + "two",
		'3': prefix + "three", '4': prefix + "four", '5': prefix + "five", '6': prefix + "six",
		'7': prefix + "seven", '8': prefix + "eight", '9': prefix + "nine", '.': prefix + "point", '-': prefix + "minus"}
	spoken := len(text) > 0
	for i := 0; i < len(text); i++ {
		if _, ok := s.prompts[digitNames[text[i]]]; !ok {
			spoken = false
			break
		}
	}
	if spoken {
		for i := 0; i < len(text); i++ {
			rtp.PlayWav(s.prompts[digitNames[text[i]]], nil)
		}
	} else {
		rtp.PlayWav(digitToneFrames(text), nil)
	}
}

// ivrInfo per code: balance code = provider balance, 001 = remaining
// minutes, 002 = trunk number + registered(1/0), 003 = last call secs.
func (s *Server) ivrInfo(code, username string, gwUser GwUser, trunk *Trunk) (ivrSpeech, error) {
	switch code {
	case s.balanceCode():
		if perr := pushProviderConfig(trunk.Host, trunk.ApiBase); perr != nil {
			log.Printf("Balance provider config push failed: %v", perr)
		}
		balance, err := fetchProviderBalance(balanceProxyBase(), trunk.ApiUser, trunk.ApiPass)
		if err != nil {
			return ivrSpeech{}, err
		}
		return ivrSpeech{prompt: "balance-is", amount: balance, hasAmount: true, money: true}, nil
	case "001":
		// Fresh user record: the INVITE-time copy can be stale.
		if u, ok := s.LoadUsers()[username]; ok {
			gwUser = u
		}
		if gwUser.MaxMinutes <= 0 {
			return ivrSpeech{unlimited: true}, nil
		}
		left := int64(gwUser.MaxMinutes)*60 - gwUser.UsedSeconds
		if left < 0 {
			left = 0
		}
		return ivrSpeech{prompt: "minutes-left", amount: float64(left) / 60, hasAmount: true}, nil
	case "002":
		if trunk == nil {
			s.mu.Lock()
			for _, t := range s.trunks {
				if t.Enabled {
					trunk = t
					break
				}
			}
			s.mu.Unlock()
		}
		if trunk == nil {
			return ivrSpeech{}, fmt.Errorf("no trunk")
		}
		reg := "0"
		s.mu.Lock()
		if trunk.Registered && !trunk.RelayOffline {
			reg = "1"
		}
		s.mu.Unlock()
		return ivrSpeech{prompt: "trunk-status", digits: trunk.User + "." + reg}, nil
	case "003":
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, row := range s.cdr {
			if row["user"] != username {
				continue
			}
			// Skip IVR entries themselves; last real call only.
			if dest, _ := row["dest"].(string); isIvrCode(dest, s.balanceCodeVal) || dest == "000" {
				continue
			}
			switch v := row["duration_sec"].(type) {
			case int64:
				return ivrSpeech{prompt: "last-call", amount: float64(v), hasAmount: true, suffix: "seconds"}, nil
			case float64:
				return ivrSpeech{prompt: "last-call", amount: v, hasAmount: true, suffix: "seconds"}, nil
			case int:
				return ivrSpeech{prompt: "last-call", amount: float64(v), hasAmount: true, suffix: "seconds"}, nil
			}
		}
		return ivrSpeech{prompt: "last-call", amount: 0, hasAmount: true, suffix: "seconds"}, nil
	}
	return ivrSpeech{}, fmt.Errorf("unknown IVR code")
}

func isIvrCode(code, balanceCode string) bool {
	if balanceCode == "" {
		balanceCode = defaultBalanceCode
	}
	return code == balanceCode || code == "001" || code == "002" || code == "003"
}
