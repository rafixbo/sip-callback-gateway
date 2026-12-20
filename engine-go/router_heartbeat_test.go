package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Regression: fresh install, PC relay running, no trunk yet. The
// panel showed Router Offline/unknown/never because the egress IP
// was only fetched when a trunk had balance API credentials. The
// heartbeat alone must mark the router connected.
func TestRouterHeartbeatNoTrunk(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "balance.local" {
			t.Errorf("host %q, want balance.local (router proxy only)", r.Host)
		}
		if r.URL.Path != "/egress-ip" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("203.0.113.7"))
	}))
	defer proxy.Close()

	egressMu.Lock()
	egressIPVal, egressIPAt, egressIPError = "", time.Time{}, ""
	egressMu.Unlock()

	if err := routerHeartbeatOnce(proxy.URL); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	ip, checkedAt, errText := balanceEgressInfo()
	if ip != "203.0.113.7" || checkedAt == "" || errText != "" {
		t.Fatalf("egress info ip=%q checked=%q err=%q", ip, checkedAt, errText)
	}

	// Status with zero trunks reports the router connected.
	p := testPanel(t)
	p.sessions["tok"] = time.Now().Add(time.Hour)
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec := httptest.NewRecorder()
	p.auth(p.status).ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `"connected":true`) ||
		!strings.Contains(body, `"egress_ip":"203.0.113.7"`) ||
		strings.Contains(body, `"last_seen":""`) {
		t.Fatalf("status router not connected: %s", body)
	}

	// Relay gone: heartbeat fails and records the error; a stale
	// last-seen must not keep the router connected forever.
	proxy.Close()
	egressMu.Lock()
	egressIPAt = time.Now().Add(-10 * time.Minute)
	egressMu.Unlock()
	if err := routerHeartbeatOnce(proxy.URL); err == nil {
		t.Fatal("heartbeat to dead relay succeeded")
	}
	req = httptest.NewRequest("GET", "/api/status", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec = httptest.NewRecorder()
	p.auth(p.status).ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), `"connected":true`) {
		t.Fatalf("stale heartbeat still connected: %s", rec.Body.String())
	}
}
