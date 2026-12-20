package main

// Router UDP forwarder: SIP from frpc goes to provider:5060, and after the
// SIPMEDIA control packet, RTP goes to the provider media address. All egress uses the BD IP.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ipMu     sync.Mutex
	publicIP string
	ipAt     time.Time
)

// Mutable provider config: env defaults, updated at runtime by the
// engine from GUI trunk/settings values via POST /provider-config
// (only reachable through the relay tunnel / loopback proxy).
var providerCfg = struct {
	sync.Mutex
	host    string
	ip      string
	apiBase string
	version int
}{host: envOr("PROVIDER_HOST", "provider.example.com"), ip: envOr("PROVIDER_IP", "103.170.231.10"),
	apiBase: envOr("PROVIDER_API_BASE", "https://provider.example.com")}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func providerAddr() *net.UDPAddr {
	providerCfg.Lock()
	defer providerCfg.Unlock()
	ip := net.ParseIP(providerCfg.ip)
	if ip == nil {
		if addrs, err := net.LookupIP(providerCfg.host); err == nil && len(addrs) > 0 {
			ip = addrs[0]
			providerCfg.ip = ip.String()
		}
	}
	if ip == nil {
		ip = net.IPv4zero
	}
	return &net.UDPAddr{IP: ip, Port: 5060}
}

func providerHost() string {
	providerCfg.Lock()
	defer providerCfg.Unlock()
	return providerCfg.host
}

func providerAPIBase() string {
	providerCfg.Lock()
	defer providerCfg.Unlock()
	return strings.TrimSuffix(providerCfg.apiBase, "/")
}

func setProviderConfig(host, apiBase string) error {
	host = strings.TrimSpace(host)
	apiBase = strings.TrimSuffix(strings.TrimSpace(apiBase), "/")
	if host != "" && (strings.Contains(host, "example.com") || strings.ContainsAny(host, " /")) {
		return fmt.Errorf("invalid provider host")
	}
	if apiBase != "" && !strings.HasPrefix(apiBase, "https://") && !strings.HasPrefix(apiBase, "http://") {
		return fmt.Errorf("provider API base must start with https://")
	}
	providerCfg.Lock()
	defer providerCfg.Unlock()
	if host != "" && host != providerCfg.host {
		providerCfg.host = host
		providerCfg.ip = ""
		if ip := net.ParseIP(host); ip != nil {
			providerCfg.ip = host
		} else if addrs, err := net.LookupIP(host); err == nil && len(addrs) > 0 {
			providerCfg.ip = addrs[0].String()
		}
	}
	if apiBase != "" {
		providerCfg.apiBase = apiBase
	} else if host != "" {
		providerCfg.apiBase = "https://" + host
	}
	providerCfg.version++
	log.Printf("provider config updated: host=%s ip=%s api_base=%s", providerCfg.host, providerCfg.ip, providerCfg.apiBase)
	return nil
}

func egressIP() string {
	ipMu.Lock()
	defer ipMu.Unlock()
	if publicIP != "" && time.Since(ipAt) < 5*time.Minute {
		return publicIP
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get("http://api.ipify.org")
	if err == nil {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			publicIP, ipAt = ip, time.Now()
		}
	}
	return publicIP
}

// balanceProxyHandler forwards only the two provider portal API paths
// the balance IVR needs, plus GET /egress-ip which fetches the
// router public IP from ipify so the panel can show exactly which
// IP balance checks egress from. Anything else is refused: this is
// not a general-purpose proxy.
func balanceProxyHandler(upstream string) http.HandlerFunc {
	return balanceProxyHandlerWithEgress(upstream, "https://api.ipify.org")
}

func balanceProxyHandlerWithEgress(upstream, egressURL string) http.HandlerFunc {
	providerCfg.Lock()
	startVersion := providerCfg.version
	providerCfg.Unlock()
	// /api/clients/me returns the full CDR + payments and can take
	// >20s upstream; allow 60s and stream the body through.
	// Transport left with compression enabled so Go sends
	// Accept-Encoding: gzip and transparently decompresses.
	transport := &http.Transport{
		MaxIdleConns: 4, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	client := &http.Client{Timeout: 60 * time.Second, Transport: transport}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/provider-config" {
			if r.Method != http.MethodPost {
				http.Error(w, "not allowed", http.StatusForbidden)
				return
			}
			var body struct {
				Host    string `json:"provider_host"`
				APIBase string `json:"provider_api_base"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
				http.Error(w, "bad provider config", http.StatusBadRequest)
				return
			}
			if err := setProviderConfig(body.Host, body.APIBase); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.URL.Path == "/egress-ip" {
			if r.Method != http.MethodGet {
				http.Error(w, "not allowed", http.StatusForbidden)
				return
			}
			resp, err := client.Get(egressURL)
			if err != nil {
				http.Error(w, "upstream error", http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			ip := strings.TrimSpace(string(body))
			if resp.StatusCode != http.StatusOK || net.ParseIP(ip) == nil {
				http.Error(w, "upstream error", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte(ip))
			return
		}
		if r.URL.Path != "/api/login" && r.URL.Path != "/api/clients/me" {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		effectiveUpstream := upstream
		providerCfg.Lock()
		if providerCfg.version != startVersion && providerCfg.apiBase != "" {
			effectiveUpstream = strings.TrimSuffix(providerCfg.apiBase, "/")
		}
		providerCfg.Unlock()
		req, err := http.NewRequest(r.Method, effectiveUpstream+r.URL.Path, bytes.NewReader(body))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		for _, h := range []string{"Content-Type", "Authorization", "Accept"} {
			if v := r.Header.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36")
		req.Header.Set("Origin", effectiveUpstream)
		req.Header.Set("Referer", effectiveUpstream+"/")
		resp, err := client.Do(req)
		if err != nil {
			http.Error(w, "cannot reach provider API at "+effectiveUpstream+": "+err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 32<<10)
		var copied int64
		for copied < 16<<20 {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				copied += int64(n)
				if flusher != nil {
					flusher.Flush()
				}
			}
			if rerr != nil {
				return
			}
		}
	}
}

func main() {
	// Balance API proxy: frpc http proxy (customDomains balance.local)
	// lands here; egress is the router BD IP.
	go func() {
		ln, err := net.Listen("tcp", "127.0.0.1:18080")
		if err != nil {
			log.Printf("balance proxy listen failed: %v", err)
			return
		}
		log.Printf("balance proxy on 127.0.0.1:18080")
		http.Serve(ln, balanceProxyHandler(providerAPIBase()))
	}()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 15060})
	if err != nil {
		log.Fatal(err)
	}
	provider := providerAddr()
	// NAT keepalive: credential-free OPTIONS every 25s keeps the router
	// CGNAT mapping for inbound INVITEs alive.
	go func() {
		for {
			time.Sleep(25 * time.Second)
			host := providerHost()
			ping := "OPTIONS sip:" + host + " SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15060;branch=z9hG4bK-keepalive\r\nMax-Forwards: 70\r\nFrom: <sip:probe@" + host + ">;tag=keepalive\r\nTo: <sip:probe@" + host + ">\r\nCall-ID: keepalive@forwarder\r\nCSeq: 1 OPTIONS\r\nContact: <sip:probe@127.0.0.1:15060>\r\nContent-Length: 0\r\n\r\n"
			conn.WriteToUDP([]byte(ping), providerAddr())
		}
	}()
	var mu sync.Mutex
	var client *net.UDPAddr
	var media *net.UDPAddr
	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		data := append([]byte{}, buf[:n]...)
		provider = providerAddr()
		mu.Lock()
		if src.Port == 5060 && src.IP.Equal(provider.IP) {
			if client != nil {
				conn.WriteToUDP(data, client)
			}
			mu.Unlock()
			continue
		}
		if media != nil && src.IP.Equal(media.IP) && src.Port == media.Port {
			if client != nil {
				conn.WriteToUDP(data, client)
			}
			mu.Unlock()
			continue
		}
		// client side (frpc)
		client = src
		if bytes.HasPrefix(data, []byte("SIPMEDIA ")) {
			parts := strings.Fields(string(data))
			if len(parts) == 3 {
				port, _ := strconv.Atoi(parts[2])
				media = &net.UDPAddr{IP: net.ParseIP(parts[1]), Port: port}
				log.Printf("media target %v", media)
			}
			mu.Unlock()
			continue
		}
		if n >= 12 && data[0]&0xC0 == 0x80 {
			if media != nil {
				conn.WriteToUDP(data, media)
			}
		} else {
			// Hide the server IP in every SIP packet: portal/CDR must
			// show only the router BD IP, media included.
			if ip := egressIP(); ip != "" {
				data = bytes.ReplaceAll(data,
					[]byte("203.0.113.10:5060"), []byte(ip+":15060"))
				data = bytes.ReplaceAll(data,
					[]byte("203.0.113.10"), []byte(ip))
				data = bytes.ReplaceAll(data,
					[]byte("m=audio 5060"), []byte("m=audio 15060"))
			}
			conn.WriteToUDP(data, provider)
		}
		mu.Unlock()
	}
}
