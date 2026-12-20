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

func testPanel(t *testing.T) *panelServer {
	t.Helper()
	dir := t.TempDir()
	srv := &Server{cfg: Config{TrunksFile: filepath.Join(dir, "trunks.json")}}
	p := &panelServer{srv: srv, password: "env-password-1",
		sessions: map[string]time.Time{}, fails: map[string][]time.Time{}}
	p.loadAdmin()
	return p
}

func TestAdminLoginDefaultAndChange(t *testing.T) {
	p := testPanel(t)
	if p.adminUsername() != "admin" {
		t.Fatalf("default username %q", p.adminUsername())
	}
	if !p.checkAdmin("admin", "env-password-1") {
		t.Fatal("env fallback login failed")
	}
	if p.checkAdmin("wrong", "env-password-1") || p.checkAdmin("admin", "wrong") {
		t.Fatal("bad credentials accepted")
	}
	// Change username + password.
	p.sessions["tok"] = time.Now().Add(time.Hour)
	req := httptest.NewRequest("POST", "/api/admin/change", strings.NewReader(
		`{"current_password":"env-password-1","new_username":"rafi","new_password":"new-password-9","confirm_password":"new-password-9"}`))
	rec := httptest.NewRecorder()
	p.changeAdmin(rec, req)
	if rec.Code != 200 {
		t.Fatalf("change status %d body %s", rec.Code, rec.Body.String())
	}
	if len(p.sessions) != 0 {
		t.Fatal("sessions not invalidated after change")
	}
	if p.checkAdmin("admin", "env-password-1") {
		t.Fatal("old credentials still work")
	}
	if !p.checkAdmin("rafi", "new-password-9") {
		t.Fatal("new credentials do not work")
	}
	// Persisted hashed only, mode 600, reload works.
	data, _ := os.ReadFile(p.adminFile())
	if strings.Contains(string(data), "new-password-9") {
		t.Fatal("plaintext password persisted")
	}
	if st, _ := os.Stat(p.adminFile()); st.Mode().Perm() != 0600 {
		t.Fatalf("admin.json mode %v", st.Mode().Perm())
	}
	p2 := testPanel(t)
	p2.srv.cfg.TrunksFile = p.srv.cfg.TrunksFile
	p2.loadAdmin()
	if !p2.checkAdmin("rafi", "new-password-9") {
		t.Fatal("reloaded credentials do not work")
	}
	// Wrong current password and short new password rejected.
	for _, body := range []string{
		`{"current_password":"bad","new_password":"long-enough-1","confirm_password":"long-enough-1"}`,
		`{"current_password":"new-password-9","new_password":"short","confirm_password":"short"}`,
		`{"current_password":"new-password-9","new_password":"long-enough-1","confirm_password":"different-1"}`,
	} {
		rec := httptest.NewRecorder()
		p.changeAdmin(rec, httptest.NewRequest("POST", "/api/admin/change", strings.NewReader(body)))
		if rec.Code == 200 {
			t.Fatalf("invalid change accepted: %s", body)
		}
	}
}

func TestPanelCSRFAndHeaders(t *testing.T) {
	p := testPanel(t)
	p.sessions["tok"] = time.Now().Add(time.Hour)
	handler := securityHeaders(p.auth(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]interface{}{"ok": true})
	}))
	// POST without custom header is blocked.
	req := httptest.NewRequest("POST", "/api/trunks", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("CSRF POST status %d", rec.Code)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" ||
		rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("security headers missing")
	}
	// POST with header passes; no session is 401.
	req = httptest.NewRequest("POST", "/api/trunks", nil)
	req.AddCookie(&http.Cookie{Name: "sip_admin", Value: "tok"})
	req.Header.Set("X-Panel-Request", "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("valid POST status %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/status", nil))
	if rec.Code != 401 {
		t.Fatalf("unauthenticated status %d", rec.Code)
	}
}
