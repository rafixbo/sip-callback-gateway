package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogsAuthRedactionAndNoStore(t *testing.T) {
	p := testPanel(t)
	// Engine log lives one level above the config dir.
	logPath := filepath.Join(filepath.Dir(filepath.Dir(p.srv.cfg.TrunksFile)), "engine.log")
	secretLines := strings.Join([]string{
		`2026/12/20 10:00:00 Gateway user registered: alice from 198.51.100.21:9745 (expires 3600s)`,
		`SIP-TRACE in REGISTER: REGISTER sip:x SIP/2.0 | Authorization: Digest username="alice", response="abc123digest", nonce="n1" | Via: SIP/2.0/UDP 198.51.100.21:9745`,
		`Proxy-Authorization: Digest response="deadbeefcafe"`,
		`balance login {"username":"09649000001","password":"portal-secret-1"}`,
		`Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJ1c2VyX2lkIjoxNjg2NH0.signaturepart`,
		`fetch https://example.test/api/engine/config?token=engine-token-9&x=1 password=hunter2 sip_admin=sessionvalue`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(secretLines), 0600); err != nil {
		t.Fatal(err)
	}
	handler := securityHeaders(p.auth(p.logs))

	// Unauthenticated: 401, no log content, no-store.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/logs", nil))
	if rec.Code != 401 {
		t.Fatalf("unauthenticated /api/logs status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "alice") {
		t.Fatal("unauthenticated response leaked log lines")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("401 Cache-Control %q", rec.Header().Get("Cache-Control"))
	}

	// Authenticated: secrets masked, IPs kept, no-store.
	p.sessions["tok"] = time.Now().Add(time.Hour)
	req := httptest.NewRequest("GET", "/api/logs", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("authenticated /api/logs status %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("Pragma") != "no-cache" {
		t.Fatalf("Cache-Control %q Pragma %q",
			rec.Header().Get("Cache-Control"), rec.Header().Get("Pragma"))
	}
	body := rec.Body.String()
	for _, secret := range []string{
		"abc123digest", "deadbeefcafe", "portal-secret-1",
		"eyJhbGciOiJIUzI1NiJ9", "signaturepart", "engine-token-9",
		"hunter2", "sessionvalue",
	} {
		if strings.Contains(body, secret) {
			t.Fatalf("secret %q leaked in /api/logs: %s", secret, body)
		}
	}
	if !strings.Contains(body, "198.51.100.21") {
		t.Fatal("IP address was redacted; admin needs IPs")
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatal("no redaction marker in response")
	}
}

func TestAPIResponsesNoStore(t *testing.T) {
	p := testPanel(t)
	p.sessions["tok"] = time.Now().Add(time.Hour)
	handler := securityHeaders(p.auth(p.status))
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("/api/status Cache-Control %q", rec.Header().Get("Cache-Control"))
	}
	// Non-API pages are not forced no-store by the header wrapper.
	page := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	rec = httptest.NewRecorder()
	page.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Cache-Control") == "no-store" {
		t.Fatal("index page unexpectedly no-store")
	}
}

func TestRedactLogLineKeepsNormalLines(t *testing.T) {
	line := "2026/12/20 10:03:17 DTMF digit=1 method=rfc2833 kind=balance-user from 198.51.100.22"
	if got := redactLogLine(line); got != line {
		t.Fatalf("normal line changed: %q", got)
	}
}
