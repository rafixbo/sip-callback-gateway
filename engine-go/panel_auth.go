package main

// Admin panel credentials: username + password. Default username is
// "admin" and the initial password is the ADMIN_PASSWORD env value.
// Once changed in Settings, credentials persist hashed (iterated
// SHA-256 with a random salt) in config/admin.json (mode 600) and the
// env password no longer applies.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultAdminUsername = "admin"

type adminCreds struct {
	Username string `json:"username"`
	Salt     string `json:"salt,omitempty"`
	Hash     string `json:"hash,omitempty"`
}

func hashAdminPassword(salt, password string) string {
	sum := sha256.Sum256([]byte(salt + ":" + password))
	for i := 0; i < 60000; i++ {
		sum = sha256.Sum256(sum[:])
	}
	return hex.EncodeToString(sum[:])
}

func (p *panelServer) adminFile() string {
	return filepath.Join(filepath.Dir(p.srv.cfg.TrunksFile), "admin.json")
}

func (p *panelServer) loadAdmin() {
	p.admin = adminCreds{Username: defaultAdminUsername}
	data, err := os.ReadFile(p.adminFile())
	if err != nil {
		return
	}
	var c adminCreds
	if json.Unmarshal(data, &c) == nil && c.Username != "" {
		p.admin = c
	}
}

func (p *panelServer) saveAdmin() error {
	data, _ := json.MarshalIndent(p.admin, "", "  ")
	os.MkdirAll(filepath.Dir(p.adminFile()), 0755)
	tmp := p.adminFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p.adminFile())
}

// checkAdmin verifies username and password in constant time. Both
// comparisons always run so timing does not reveal which part failed.
func (p *panelServer) checkAdmin(username, password string) bool {
	p.mu.Lock()
	admin := p.admin
	p.mu.Unlock()
	userOK := subtle.ConstantTimeCompare(
		[]byte(strings.ToLower(strings.TrimSpace(username))),
		[]byte(strings.ToLower(admin.Username))) == 1
	var passOK bool
	if admin.Hash != "" {
		got := hashAdminPassword(admin.Salt, password)
		passOK = subtle.ConstantTimeCompare([]byte(got), []byte(admin.Hash)) == 1
	} else {
		// Initial fallback: env password, hashed both sides for
		// equal-length constant-time compare.
		a := sha256.Sum256([]byte(password))
		b := sha256.Sum256([]byte(p.password))
		passOK = subtle.ConstantTimeCompare(a[:], b[:]) == 1 && p.password != ""
	}
	return userOK && passOK
}

func (p *panelServer) adminUsername() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.admin.Username == "" {
		return defaultAdminUsername
	}
	return p.admin.Username
}

// changeAdmin handles POST /api/admin/change: current password is
// required; username and/or password may change. All sessions are
// invalidated so the admin must sign in again with the new details.
func (p *panelServer) changeAdmin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonOut(w, 405, map[string]interface{}{"ok": false})
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewUsername     string `json:"new_username"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	if !p.checkAdmin(p.adminUsername(), body.CurrentPassword) {
		jsonOut(w, 401, map[string]interface{}{"ok": false, "error": "current password is wrong"})
		return
	}
	p.mu.Lock()
	next := p.admin
	p.mu.Unlock()
	if u := strings.ToLower(strings.TrimSpace(body.NewUsername)); u != "" {
		if !usernameRe.MatchString(u) {
			jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "username must be 3-32 characters: a-z 0-9 _ . -"})
			return
		}
		next.Username = u
	}
	if body.NewPassword != "" {
		if len(body.NewPassword) < 8 {
			jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "new password must be at least 8 characters"})
			return
		}
		if body.NewPassword != body.ConfirmPassword {
			jsonOut(w, 400, map[string]interface{}{"ok": false, "error": "new password and confirmation do not match"})
			return
		}
		next.Salt = randHex(16)
		next.Hash = hashAdminPassword(next.Salt, body.NewPassword)
	}
	p.mu.Lock()
	p.admin = next
	err := p.saveAdmin()
	p.sessions = map[string]time.Time{}
	p.mu.Unlock()
	if err != nil {
		jsonOut(w, 500, map[string]interface{}{"ok": false, "error": "could not save credentials"})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "sip_admin", Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	jsonOut(w, 200, map[string]interface{}{"ok": true, "username": next.Username})
}

func (p *panelServer) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("sip_admin"); err == nil && c != nil {
		p.mu.Lock()
		delete(p.sessions, c.Value)
		p.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "sip_admin", Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	jsonOut(w, 200, map[string]interface{}{"ok": true})
}

// securityHeaders wraps every panel response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			// Account data and logs must never be cached.
			h.Set("Cache-Control", "no-store")
			h.Set("Pragma", "no-cache")
		}
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
