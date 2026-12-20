package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- local admin panel ----------

type panelServer struct {
	srv      *Server
	password string
	admin    adminCreds
	mu       sync.Mutex
	sessions map[string]time.Time
	port     int
	fails    map[string][]time.Time
}

var usernameRe = regexp.MustCompile(`^[a-z0-9_.-]{3,32}$`)

func (s *Server) startPanel(password string) {
	p := &panelServer{srv: s, password: password, sessions: map[string]time.Time{}, fails: map[string][]time.Time{}}
	p.loadAdmin()
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.index)
	mux.HandleFunc("/api/login", p.login)
	mux.HandleFunc("/api/status", p.auth(p.status))
	mux.HandleFunc("/api/logs", p.auth(p.logs))
	mux.HandleFunc("/api/trunks", p.auth(p.trunks))
	mux.HandleFunc("/api/trunks/", p.auth(p.trunkAction))
	mux.HandleFunc("/api/users", p.auth(p.users))
	mux.HandleFunc("/api/users/", p.auth(p.userAction))
	mux.HandleFunc("/api/settings", p.auth(p.settings))
	mux.HandleFunc("/api/admin/change", p.auth(p.changeAdmin))
	mux.HandleFunc("/api/logout", p.auth(p.logout))
	candidates := []int{8080, 8081, 8082, 8888, 8090, 9000, 18080, 28080}
	if s.cfg.PanelPort > 0 {
		candidates = append([]int{s.cfg.PanelPort}, candidates...)
	}
	var ln net.Listener
	var err error
	if s.cfg.PanelUnix != "" {
		os.Remove(s.cfg.PanelUnix)
		ln, err = net.Listen("unix", s.cfg.PanelUnix)
		if err == nil {
			os.Chmod(s.cfg.PanelUnix, 0660)
			log.Printf("Admin panel unix socket %s", s.cfg.PanelUnix)
			go http.Serve(ln, securityHeaders(mux))
			return
		}
		log.Printf("Panel unix listen fail: %v", err)
		return
	}
	for _, port := range candidates {
		ln, err = net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			p.port = port
			break
		}
	}
	if ln == nil {
		log.Printf("Panel: no free port available")
		return
	}
	dir := filepath.Dir(s.cfg.TrunksFile)
	os.WriteFile(filepath.Join(dir, "..", "panel.port"),
		[]byte(fmt.Sprintf("%d", p.port)), 0644)
	log.Printf("Admin panel (router) port %d", p.port)
	go http.Serve(ln, securityHeaders(mux))
}

func (p *panelServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sip_admin")
		if err != nil || c == nil {
			jsonOut(w, 401, map[string]interface{}{"ok": false, "error": "login required"})
			return
		}
		p.mu.Lock()
		exp, ok := p.sessions[c.Value]
		p.mu.Unlock()
		if !ok || exp.Before(time.Now()) {
			p.mu.Lock()
			delete(p.sessions, c.Value)
			p.mu.Unlock()
			jsonOut(w, 401, map[string]interface{}{"ok": false, "error": "login required"})
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("X-Panel-Request") != "1" {
			jsonOut(w, 403, map[string]interface{}{"ok": false, "error": "missing request header"})
			return
		}
		next(w, r)
	}
}

func jsonOut(w http.ResponseWriter, code int, v interface{}) {
	// API responses may carry account data or logs: never let a
	// browser or intermediary cache them.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (p *panelServer) login(w http.ResponseWriter, r *http.Request) {
	ip := r.Header.Get("CF-Connecting-IP")
	if ip == "" {
		ip = r.RemoteAddr
	}
	p.mu.Lock()
	recent := p.fails[ip][:0]
	for _, t := range p.fails[ip] {
		if time.Since(t) < 10*time.Minute {
			recent = append(recent, t)
		}
	}
	p.fails[ip] = recent
	locked := len(recent) >= 5
	p.mu.Unlock()
	if locked {
		jsonOut(w, 429, map[string]interface{}{"ok": false, "error": "too many attempts, try later"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	if body.Username == "" {
		body.Username = defaultAdminUsername
	}
	if !p.checkAdmin(body.Username, body.Password) {
		p.mu.Lock()
		p.fails[ip] = append(p.fails[ip], time.Now())
		p.mu.Unlock()
		time.Sleep(time.Second)
		jsonOut(w, 401, map[string]interface{}{"ok": false, "error": "wrong username or password"})
		return
	}
	p.mu.Lock()
	delete(p.fails, ip)
	p.mu.Unlock()
	token := randHex(24)
	p.mu.Lock()
	p.sessions[token] = time.Now().Add(7 * 24 * time.Hour)
	p.mu.Unlock()
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(r.Header.Get("CF-Visitor"), `{"scheme":"https"}`)
	http.SetCookie(w, &http.Cookie{Name: "sip_admin", Value: token, Path: "/",
		MaxAge: 7 * 24 * 3600, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
	jsonOut(w, 200, map[string]interface{}{"ok": true})
}

func (p *panelServer) status(w http.ResponseWriter, r *http.Request) {
	s := p.srv
	users := s.LoadUsers()
	s.mu.Lock()
	var trunks []map[string]interface{}
	routerConnected := false
	var routerLastSeen time.Time
	for _, t := range s.trunks {
		if t.Registered && !t.RelayOffline {
			routerConnected = true
		}
		if t.RelayLastSeen.After(routerLastSeen) {
			routerLastSeen = t.RelayLastSeen
		}
		balance, checkedAt, balanceErr := trunkBalanceInfo(t.ApiUser)
		regState := "registering"
		if !t.Enabled {
			regState = "disabled"
		} else if t.RelayOffline {
			regState = "relay_offline"
		} else if t.Registered {
			regState = "registered"
		} else if t.LastRegError != "" {
			regState = "failed"
		}
		nextReg := ""
		retryIn := 0
		if !t.nextRegisterAt.IsZero() {
			nextReg = t.nextRegisterAt.Format(time.RFC3339)
			if d := int(time.Until(t.nextRegisterAt).Seconds()); d > 0 {
				retryIn = d
			}
		}
		lastReg := ""
		if !t.LastRegAt.IsZero() {
			lastReg = t.LastRegAt.Format(time.RFC3339)
		}
		trunks = append(trunks, map[string]interface{}{
			"id": t.ID, "sip_host": t.Host, "sip_user": t.User,
			"api_base": normalizeApiBase(t.Host, t.ApiBase), "register_state": regState,
			"last_register_error": t.LastRegError, "last_register_at": lastReg,
			"last_register_code": t.LastRegCode, "next_register_at": nextReg,
			"register_retry_in_sec": retryIn,
			"max_calls":             t.MaxCalls, "active": t.Active,
			"enabled": t.Enabled, "registered": t.Registered,
			"relay_offline": t.RelayOffline, "api_user": t.ApiUser,
			"has_api_pass": t.ApiPass != "",
			"balance":      balance, "balance_checked_at": checkedAt,
			"balance_error": balanceErr,
			"assigned_to":   trunkMembers(users, t.User)})
	}
	s.mu.Unlock()
	s.mu.Lock()
	bindings := map[string]string{}
	for name, a := range s.bindings {
		bindings[name] = a.String()
	}
	var calls []map[string]interface{}
	for _, leg := range s.legs {
		if leg.Kind == "gateway-user" {
			dur := int64(0)
			if !leg.StartedAt.IsZero() {
				dur = int64(time.Since(leg.StartedAt).Seconds())
			}
			trunkName := ""
			if leg.Peer != nil && leg.Peer.Trunk != nil {
				trunkName = leg.Peer.Trunk.User
			}
			direction := "outbound"
			if leg.Inbound {
				direction = "inbound"
			}
			startedAt := ""
			if !leg.StartedAt.IsZero() {
				startedAt = leg.StartedAt.UTC().Format(time.RFC3339)
			}
			clientIP := leg.UserRemoteIP
			if clientIP == "" && leg.Addr != nil {
				clientIP = leg.Addr.IP.String()
			}
			var bytesRx, bytesTx int64
			if leg.RTP != nil {
				bytesRx = leg.RTP.RxPackets.Load() * 172
				bytesTx = leg.RTP.TxPackets.Load() * 172
			}
			mediaIP := ""
			if leg.Peer != nil && leg.Peer.Addr != nil {
				mediaIP = leg.Peer.Addr.IP.String()
			}
			calls = append(calls, map[string]interface{}{
				"user": leg.RemoteUser, "dest": leg.Dest, "trunk": trunkName,
				"direction": direction, "started_at": startedAt,
				"client_ip": clientIP, "media_ip": mediaIP,
				"network": networkOf(leg.Dest), "codec": "G.711a",
				"bytes_rx": bytesRx, "bytes_tx": bytesTx,
				"answered": leg.Answered, "duration_sec": dur})
		}
	}
	cdr := append([]map[string]interface{}{}, s.cdr...)
	s.mu.Unlock()
	var ulist []map[string]interface{}
	for name, u := range users {
		ulist = append(ulist, map[string]interface{}{
			"username": name, "enabled": u.Enabled,
			"max_minutes": u.MaxMinutes, "used_seconds": u.UsedSeconds,
			"max_concurrent": u.MaxConcurrent, "registered_from": bindings[name],
			"assigned_trunk": u.AssignedTrunk, "allow_fallback": u.AllowFallback,
			"max_call_seconds": u.MaxCallSeconds,
			"blocked_prefixes": u.BlockedPrefixes, "allowed_prefixes": u.AllowedPrefixes})
	}
	egressIP, egressCheckedAt, egressErr := balanceEgressInfo()
	if egressIP != "" {
		if at, err := time.Parse(time.RFC3339, egressCheckedAt); err == nil {
			if at.After(routerLastSeen) {
				routerLastSeen = at
			}
			if time.Since(at) < 2*time.Minute { // heartbeat every 30s
				routerConnected = true
			}
		}
	}
	routerLastSeenStr := ""
	if !routerLastSeen.IsZero() {
		routerLastSeenStr = routerLastSeen.Format(time.RFC3339)
	}
	router := map[string]interface{}{"connected": routerConnected, "egress_ip": egressIP, "last_seen": routerLastSeenStr}
	serverIP := strings.TrimSpace(os.Getenv("SERVER_IP"))
	if serverIP == "" {
		serverIP = strings.TrimSpace(os.Getenv("GW_PUBLIC_IP"))
	}
	if serverIP == "" {
		serverIP = s.cfg.GwPublicIP
	}
	gatewayHost := strings.TrimSpace(os.Getenv("GW_PUBLIC_HOST"))
	if gatewayHost == "" {
		gatewayHost = serverIP
	}
	jsonOut(w, 200, map[string]interface{}{"ok": true, "trunks": trunks, "users": ulist,
		"balance_code": s.balanceCode(), "provider_host": s.providerHost(), "admin_username": p.adminUsername(),
		"balance_egress_ip": egressIP, "balance_egress_checked_at": egressCheckedAt,
		"balance_egress_error": egressErr,
		"router":               router, "server_ip": serverIP, "gateway_host": gatewayHost, "frp_token": os.Getenv("FRP_TOKEN"),
		"active_calls": calls, "cdr": cdr})
}

// ---------- trunk/user file persistence ----------

func (s *Server) saveTrunksFile(configs []trunkConfig) {
	data, _ := json.MarshalIndent(map[string]interface{}{"trunks": configs}, "", "  ")
	os.MkdirAll(filepath.Dir(s.cfg.TrunksFile), 0755)
	tmp := s.cfg.TrunksFile + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.cfg.TrunksFile)
	}
	s.mu.Lock()
	s.trunksMtime = time.Time{}
	s.mu.Unlock()
}

func (s *Server) readTrunkConfigs() []trunkConfig {
	data, err := os.ReadFile(s.cfg.TrunksFile)
	if err == nil {
		var parsed struct {
			Trunks []trunkConfig `json:"trunks"`
		}
		if json.Unmarshal(data, &parsed) == nil && len(parsed.Trunks) > 0 {
			return parsed.Trunks
		}
	}
	// fall back to live pool (seeded from panel sync)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []trunkConfig
	for _, t := range s.trunks {
		en := t.Enabled
		out = append(out, trunkConfig{ID: t.ID, SipHost: t.Host, SipPort: t.Port,
			SipUser: t.User, SipPass: t.Pass, MaxCalls: t.MaxCalls, Enabled: &en,
			ApiUser: t.ApiUser, ApiPass: t.ApiPass, ApiBase: t.ApiBase})
	}
	return out
}

func (s *Server) applyTrunks(configs []trunkConfig) {
	s.saveTrunksFile(configs)
	s.SetTrunks(configs)
	s.mu.Lock()
	trunks := append([]*Trunk{}, s.trunks...)
	s.mu.Unlock()
	for _, t := range trunks {
		if t.Enabled && !t.Registered {
			go s.Register(t, "")
		}
	}
}

func validProviderHost(h string) bool {
	h = strings.TrimSpace(strings.ToLower(h))
	return h != "" && !strings.Contains(h, "example.com") && !strings.Contains(h, " ") && !strings.Contains(h, "/")
}

func (p *panelServer) trunks(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonOut(w, 405, map[string]interface{}{"ok": false})
		return
	}
	var body struct {
		Host     string `json:"sip_host"`
		User     string `json:"sip_user"`
		Pass     string `json:"sip_pass"`
		MaxCalls int    `json:"max_calls"`
		ApiUser  string `json:"api_user"`
		ApiPass  string `json:"api_pass"`
		ApiBase  string `json:"api_base"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	body.Host = strings.TrimSpace(body.Host)
	if body.Host == "" {
		body.Host = p.srv.providerHost()
	}
	body.User = strings.TrimSpace(body.User)
	if !validProviderHost(body.Host) || body.User == "" || body.Pass == "" {
		jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "enter your real provider SIP host (not an example), user and password"})
		return
	}
	if body.MaxCalls < 1 || body.MaxCalls > 100 {
		body.MaxCalls = 2
	}
	configs := p.srv.readTrunkConfigs()
	for _, c := range configs {
		if c.SipUser == body.User && c.SipHost == body.Host {
			jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "this SIP trunk already exists"})
			return
		}
	}
	en := true
	configs = append(configs, trunkConfig{ID: randHex(4), SipHost: body.Host,
		SipUser: body.User, SipPass: body.Pass, MaxCalls: body.MaxCalls, Enabled: &en,
		ApiUser: strings.TrimSpace(body.ApiUser), ApiPass: body.ApiPass, ApiBase: normalizeApiBase(body.Host, body.ApiBase)})
	p.srv.applyTrunks(configs)
	jsonOut(w, 200, map[string]interface{}{"ok": true})
}

func (p *panelServer) trunkAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/trunks/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	configs := p.srv.readTrunkConfigs()
	if r.Method == "DELETE" {
		var out []trunkConfig
		for _, c := range configs {
			if c.ID != id {
				out = append(out, c)
			}
		}
		p.srv.applyTrunks(out)
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "toggle" {
		for i := range configs {
			if configs[i].ID == id {
				en := !(configs[i].Enabled == nil || *configs[i].Enabled)
				configs[i].Enabled = &en
			}
		}
		p.srv.applyTrunks(configs)
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "edit" && r.Method == "POST" {
		var body struct {
			Host     string `json:"sip_host"`
			User     string `json:"sip_user"`
			Pass     string `json:"sip_pass"`
			MaxCalls int    `json:"max_calls"`
			Enabled  *bool  `json:"enabled"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		for i := range configs {
			if configs[i].ID == id {
				if strings.TrimSpace(body.Host) != "" {
					if !validProviderHost(body.Host) {
						jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "enter your real provider SIP host (not an example)"})
						return
					}
					configs[i].SipHost = strings.TrimSpace(body.Host)
				}
				if strings.TrimSpace(body.User) != "" {
					configs[i].SipUser = strings.TrimSpace(body.User)
				}
				if body.Pass != "" {
					configs[i].SipPass = body.Pass
				}
				if body.MaxCalls >= 1 && body.MaxCalls <= 100 {
					configs[i].MaxCalls = body.MaxCalls
				}
				if body.Enabled != nil {
					configs[i].Enabled = body.Enabled
				}
			}
		}
		p.srv.applyTrunks(configs)
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "reveal-pass" && r.Method == "POST" {
		// Authenticated admin + CSRF header enforced by p.auth wrapper.
		for _, c := range configs {
			if c.ID == id {
				log.Printf("AUDIT admin revealed SIP password for trunk %s@%s", c.SipUser, c.SipHost)
				jsonOut(w, 200, map[string]interface{}{"ok": true, "sip_pass": c.SipPass})
				return
			}
		}
		jsonOut(w, 404, map[string]interface{}{"ok": false, "error": "trunk not found"})
		return
	}
	if len(parts) == 2 && parts[1] == "api" && r.Method == "POST" {
		var body struct {
			ApiUser string `json:"api_user"`
			ApiPass string `json:"api_pass"`
			ApiBase string `json:"api_base"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		for i := range configs {
			if configs[i].ID == id {
				configs[i].ApiBase = normalizeApiBase(configs[i].SipHost, body.ApiBase)
				configs[i].ApiUser = strings.TrimSpace(body.ApiUser)
				if body.ApiPass != "" {
					configs[i].ApiPass = body.ApiPass
				}
				if configs[i].ApiUser == "" {
					configs[i].ApiPass = ""
				}
			}
		}
		p.srv.applyTrunks(configs)
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "balance" && r.Method == "POST" {
		for _, c := range configs {
			if c.ID == id {
				if c.ApiUser == "" || c.ApiPass == "" {
					jsonOut(w, 400, map[string]interface{}{"ok": false,
						"error": "balance API credentials are not set for this trunk"})
					return
				}
				bal, err := refreshTrunkBalanceFor(c.SipHost, c.ApiBase, c.ApiUser, c.ApiPass)
				if err != nil {
					jsonOut(w, 502, map[string]interface{}{"ok": false,
						"error": "balance check failed: " + err.Error()})
					return
				}
				_, checkedAt, _ := trunkBalanceInfo(c.ApiUser)
				egressIP, egressCheckedAt, _ := balanceEgressInfo()
				jsonOut(w, 200, map[string]interface{}{"ok": true,
					"balance": bal, "balance_checked_at": checkedAt,
					"balance_egress_ip": egressIP, "balance_egress_checked_at": egressCheckedAt})
				return
			}
		}
		jsonOut(w, 404, map[string]interface{}{"ok": false, "error": "trunk not found"})
		return
	}
	jsonOut(w, 404, map[string]interface{}{"ok": false})
}

func (p *panelServer) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var body struct {
			BalanceCode  string `json:"balance_code"`
			ProviderHost string `json:"provider_host"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if strings.TrimSpace(body.ProviderHost) != "" {
			if !validProviderHost(body.ProviderHost) {
				jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "enter your real provider host (not an example)"})
				return
			}
			p.srv.saveProviderHost(strings.TrimSpace(body.ProviderHost))
			// Settings provider host is only a default for new trunks.
			// Never push it to the relay: it must not override an
			// existing trunk's provider host / balance API base.
		}
		code := strings.TrimSpace(body.BalanceCode)
		if code != "" {
			valid := len(code) >= 2 && len(code) <= 8
			for _, c := range code {
				if c < '0' || c > '9' {
					valid = false
				}
			}
			if !valid {
				jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "balance code must be 2-8 digits"})
				return
			}
			p.srv.saveBalanceCode(code)
		}
	}
	jsonOut(w, 200, map[string]interface{}{"ok": true, "balance_code": p.srv.balanceCode(), "provider_host": p.srv.providerHost(), "admin_username": p.adminUsername()})
}

func (s *Server) saveUsersFile(users map[string]GwUser) {
	data, _ := json.MarshalIndent(map[string]interface{}{
		"realm": s.cfg.GatewayRealm, "users": users}, "", "  ")
	os.MkdirAll(filepath.Dir(s.cfg.UsersFile), 0755)
	tmp := s.cfg.UsersFile + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.cfg.UsersFile)
	}
	s.mu.Lock()
	s.users = users
	s.usersMtime = time.Time{}
	s.mu.Unlock()
}

// trunkMembers returns the sorted usernames a trunk is dedicated to.
// A trunk may be assigned to a group of users; an empty result means it
// belongs to the shared pool.
func trunkMembers(users map[string]GwUser, trunk string) []string {
	trunk = strings.TrimSpace(trunk)
	members := []string{}
	if trunk == "" {
		return members
	}
	for name, u := range users {
		if strings.TrimSpace(u.AssignedTrunk) == trunk {
			members = append(members, name)
		}
	}
	sort.Strings(members)
	return members
}

type userSettingsBody struct {
	MaxMinutes      int    `json:"max_minutes"`
	MaxConcurrent   int    `json:"max_concurrent"`
	AssignedTrunk   string `json:"assigned_trunk"`
	AllowFallback   bool   `json:"allow_fallback"`
	MaxCallSeconds  int    `json:"max_call_seconds"`
	BlockedPrefixes string `json:"blocked_prefixes"`
	AllowedPrefixes string `json:"allowed_prefixes"`
}

func (b userSettingsBody) apply(u *GwUser) {
	u.MaxMinutes = b.MaxMinutes
	u.MaxConcurrent = b.MaxConcurrent
	u.AssignedTrunk = strings.TrimSpace(b.AssignedTrunk)
	u.AllowFallback = b.AllowFallback
	u.MaxCallSeconds = b.MaxCallSeconds
	u.BlockedPrefixes = strings.TrimSpace(b.BlockedPrefixes)
	u.AllowedPrefixes = strings.TrimSpace(b.AllowedPrefixes)
}

func (p *panelServer) users(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonOut(w, 405, map[string]interface{}{"ok": false})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		userSettingsBody
	}
	json.NewDecoder(r.Body).Decode(&body)
	body.Username = strings.ToLower(strings.TrimSpace(body.Username))
	if !usernameRe.MatchString(body.Username) {
		jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "username must be 3-32 characters: a-z 0-9 _ . -"})
		return
	}
	if len(body.Password) < 6 {
		jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "password must be at least 6 characters"})
		return
	}
	users := p.srv.LoadUsers()
	if _, exists := users[body.Username]; exists {
		jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "this username already exists"})
		return
	}
	newUser := GwUser{
		HA1:     md5hex(body.Username + ":" + p.srv.cfg.GatewayRealm + ":" + body.Password),
		Enabled: true}
	body.apply(&newUser)
	users[body.Username] = newUser
	p.srv.saveUsersFile(users)
	jsonOut(w, 200, map[string]interface{}{"ok": true})
}

func (p *panelServer) userAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/users/")
	parts := strings.Split(rest, "/")
	name := strings.ToLower(parts[0])
	users := p.srv.LoadUsers()
	if r.Method == "DELETE" {
		delete(users, name)
		p.srv.saveUsersFile(users)
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "limit" {
		var body userSettingsBody
		json.NewDecoder(r.Body).Decode(&body)
		if u, ok := users[name]; ok {
			body.apply(&u)
			users[name] = u
			p.srv.saveUsersFile(users)
		}
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "reset-usage" {
		if u, ok := users[name]; ok {
			u.UsedSeconds = 0
			users[name] = u
			p.srv.saveUsersFile(users)
		}
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "toggle" {
		if u, ok := users[name]; ok {
			u.Enabled = !u.Enabled
			users[name] = u
			p.srv.saveUsersFile(users)
		}
		jsonOut(w, 200, map[string]interface{}{"ok": true})
		return
	}
	jsonOut(w, 404, map[string]interface{}{"ok": false})
}

//go:embed all:paneldist
var panelDist embed.FS

func (p *panelServer) index(w http.ResponseWriter, r *http.Request) {
	sub, err := fs.Sub(panelDist, "paneldist")
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(panelHTML))
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	data, err := fs.ReadFile(sub, path)
	if err != nil {
		data, _ = fs.ReadFile(sub, "index.html")
		path = "index.html"
	}
	switch {
	case strings.HasSuffix(path, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(path, ".js"):
		w.Header().Set("Content-Type", "text/javascript")
	case strings.HasSuffix(path, ".css"):
		w.Header().Set("Content-Type", "text/css")
	case strings.HasSuffix(path, ".txt"):
		w.Header().Set("Content-Type", "text/plain")
	}
	w.Write(data)
}

func (p *panelServer) logs(w http.ResponseWriter, r *http.Request) {
	if lines := panelLogRing.Lines(); len(lines) > 0 {
		if len(lines) > 200 {
			lines = lines[len(lines)-200:]
		}
		for i := range lines {
			lines[i] = redactLogLine(lines[i])
		}
		jsonOut(w, 200, map[string]interface{}{"ok": true, "lines": lines})
		return
	}
	path := filepath.Join(filepath.Dir(p.srv.cfg.TrunksFile), "..", "engine.log")
	data, err := os.ReadFile(path)
	if err != nil {
		data, err = os.ReadFile(filepath.Join(filepath.Dir(p.srv.cfg.TrunksFile), "engine.log"))
	}
	if err != nil {
		jsonOut(w, 200, map[string]interface{}{"ok": true, "lines": []string{}})
		return
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	for i := range lines {
		lines[i] = redactLogLine(lines[i])
	}
	jsonOut(w, 200, map[string]interface{}{"ok": true, "lines": lines})
}

// Log redaction: the engine never logs secrets on purpose, but the
// log API is defense in depth - if a credential, digest response or
// token ever reaches the log file, it must not reach the browser.
// IP addresses are kept: the admin needs them to debug calls.
var logRedactions = []struct {
	re   *regexp.Regexp
	repl string
}{
	// Whole Authorization / Proxy-Authorization header value
	// (SIP trace lines separate headers with " | ").
	{regexp.MustCompile(`(?i)((?:Proxy-)?Authorization\s*:\s*)[^|\r\n]+`), "${1}[redacted]"},
	// Bearer tokens.
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [redacted]"},
	// JWTs anywhere.
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`), "[redacted-jwt]"},
	// Digest auth parameters.
	{regexp.MustCompile(`(?i)\b(response|cnonce)=("[^"]*"|[^,\s|]+)`), "${1}=[redacted]"},
	// JSON secret fields: "password": "...", "token": "...", etc.
	{regexp.MustCompile(`(?i)("(?:password|passwd|pass|api_pass|sip_pass|token|secret|authorization)"\s*:\s*")[^"]*(")`), "${1}[redacted]${2}"},
	// key=value / key: value secrets.
	{regexp.MustCompile(`(?i)\b(password|passwd|api_pass|sip_pass|token|secret)\s*[:=]\s*[^\s,|]+`), "${1}=[redacted]"},
	// Secret query parameters in URLs.
	{regexp.MustCompile(`(?i)([?&](?:token|password|api_key|key)=)[^&\s|]+`), "${1}[redacted]"},
	// Admin session cookie.
	{regexp.MustCompile(`\bsip_admin=[^;\s|]+`), "sip_admin=[redacted]"},
}

func redactLogLine(line string) string {
	for _, r := range logRedactions {
		line = r.re.ReplaceAllString(line, r.repl)
	}
	return line
}

// networkOf maps a BD destination prefix to its operator name (Semux CDR style).
func networkOf(dest string) string {
	d := dest
	for _, p := range []string{"+880", "880"} {
		if len(d) > len(p) && d[:len(p)] == p {
			d = "0" + d[len(p):]
			break
		}
	}
	if len(d) >= 3 {
		switch d[:3] {
		case "013", "017":
			return "Grameenphone"
		case "014", "019":
			return "Banglalink"
		case "016", "018":
			return "Robi/Airtel"
		case "015":
			return "Teletalk"
		case "096":
			return "IPTSP"
		}
	}
	return "Other"
}
