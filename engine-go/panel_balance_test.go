package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPanelTrunkBalanceCheckAndStatus(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "balance.local" {
			t.Errorf("host %q, want balance.local (router proxy only)", r.Host)
		}
		switch r.URL.Path {
		case "/egress-ip":
			w.Write([]byte("198.51.100.21"))
		case "/api/login":
			w.Write([]byte(`{"token":"tok-panel"}`))
		case "/api/clients/me":
			w.Write([]byte(`{"balance":88.25}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxy.Close()
	t.Setenv("BALANCE_PROXY_URL", proxy.URL)
	egressMu.Lock()
	egressIPVal, egressIPAt, egressIPError = "", time.Time{}, ""
	egressMu.Unlock()

	p := testPanel(t)
	en := false // disabled: no REGISTER goroutine in test
	p.srv.applyTrunks([]trunkConfig{
		{ID: "t1", SipHost: "provider.example.com", SipUser: "09649000001", SipPass: "sip-secret",
			MaxCalls: 2, Enabled: &en, ApiUser: "panel-bal-user", ApiPass: "portal-secret"},
		{ID: "t2", SipHost: "provider.example.com", SipUser: "09649000000", SipPass: "sip-secret",
			MaxCalls: 2, Enabled: &en},
	})
	p.sessions["tok"] = time.Now().Add(time.Hour)
	handler := p.auth(p.trunkAction)

	// CSRF: missing X-Panel-Request is rejected.
	req := httptest.NewRequest("POST", "/api/trunks/t1/balance", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("no CSRF header status %d", rec.Code)
	}

	// Missing API credentials: clear error state.
	req = httptest.NewRequest("POST", "/api/trunks/t2/balance", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	req.Header.Set("X-Panel-Request", "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "not set") {
		t.Fatalf("missing creds %d %s", rec.Code, rec.Body.String())
	}

	// Force refresh returns balance + checked time, no secrets.
	req = httptest.NewRequest("POST", "/api/trunks/t1/balance", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	req.Header.Set("X-Panel-Request", "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("balance check %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "88.25") || !strings.Contains(body, "balance_checked_at") {
		t.Fatalf("balance response %s", body)
	}
	if strings.Contains(body, "portal-secret") || strings.Contains(body, "sip-secret") {
		t.Fatal("secret leaked in balance response")
	}

	// Status carries cached balance + checked_at per trunk.
	req = httptest.NewRequest("GET", "/api/status", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec = httptest.NewRecorder()
	p.auth(p.status).ServeHTTP(rec, req)
	body = rec.Body.String()
	if !strings.Contains(body, `"balance":88.25`) || !strings.Contains(body, "balance_checked_at") {
		t.Fatalf("status missing balance: %s", body)
	}
	if !strings.Contains(body, `"balance_egress_ip":"198.51.100.21"`) || !strings.Contains(body, "balance_egress_checked_at") {
		t.Fatalf("status missing egress ip: %s", body)
	}
	if strings.Contains(body, "portal-secret") || strings.Contains(body, "sip-secret") {
		t.Fatal("secret leaked in status")
	}
}
