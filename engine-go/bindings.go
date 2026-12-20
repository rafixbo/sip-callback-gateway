package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Gateway registration bindings survive an engine restart.
//
// Before this, bindings lived only in memory: every deploy/restart
// cleared them, the phone still believed it was registered (its
// Expires had not run out), and inbound calls to a dedicated DID
// were rejected 486 Busy until the phone happened to re-register.
// Persisting the binding (address + expiry) next to users.json lets
// a restarted engine ring the last known contact immediately.
//
// Granted Expires is at least one hour (grantedBindingExpires):
// the old 300s grant made phones re-register constantly and any
// auth hiccup showed as an auto-logout. NAT mappings stay warm via
// OPTIONS keepalives to the binding (pingBindings), not via short
// registration lifetimes.

const grantedBindingExpires = 3600 // minimum seconds granted to gateway REGISTERs
const maxBindingExpires = 86400    // cap on a phone-requested Expires

type persistedBinding struct {
	Addr      string `json:"addr"`
	ExpiresAt int64  `json:"expires_at"` // unix seconds
}

func (s *Server) bindingsPath() string {
	return filepath.Join(filepath.Dir(s.cfg.UsersFile), "bindings.json")
}

// loadBindings restores unexpired bindings from disk. Called once
// from NewServer before the engine serves traffic.
func (s *Server) loadBindings() {
	data, err := os.ReadFile(s.bindingsPath())
	if err != nil {
		return
	}
	var stored map[string]persistedBinding
	if json.Unmarshal(data, &stored) != nil {
		return
	}
	now := time.Now()
	restored := 0
	for name, b := range stored {
		exp := time.Unix(b.ExpiresAt, 0)
		if !exp.After(now) {
			continue // expired while the engine was down
		}
		addr, err := net.ResolveUDPAddr("udp", b.Addr)
		if err != nil || addr == nil || addr.IP == nil || addr.Port == 0 {
			continue
		}
		s.bindings[name] = addr
		s.bindingExp[name] = exp
		restored++
	}
	if restored > 0 {
		log.Printf("Restored %d gateway registration binding(s) from disk", restored)
	}
}

// saveBindingsLocked snapshots the current bindings; the caller
// writes the snapshot after releasing s.mu. Expired entries are
// dropped so the file never resurrects a dead registration.
func (s *Server) saveBindingsLocked() map[string]persistedBinding {
	now := time.Now()
	out := make(map[string]persistedBinding, len(s.bindings))
	for name, addr := range s.bindings {
		exp, ok := s.bindingExp[name]
		if !ok || !exp.After(now) || addr == nil {
			continue
		}
		out[name] = persistedBinding{Addr: addr.String(), ExpiresAt: exp.Unix()}
	}
	return out
}

func (s *Server) writeBindings(snapshot map[string]persistedBinding) {
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.bindingsPath()), 0755); err != nil {
		return
	}
	tmp := s.bindingsPath() + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.bindingsPath())
	}
}

// contactWithExpires returns the REGISTER Contact with any expires
// parameter replaced by the granted value, so the phone refreshes
// on the registrar's schedule instead of its requested one.
func contactWithExpires(contact string, expires int) string {
	head, tail := contact, ""
	if i := strings.Index(contact, ">"); i >= 0 {
		head, tail = contact[:i+1], contact[i+1:]
	}
	var params []string
	for _, p := range strings.Split(tail, ";") {
		p = strings.TrimSpace(p)
		if p == "" || strings.HasPrefix(strings.ToLower(p), "expires=") {
			continue
		}
		params = append(params, p)
	}
	params = append(params, fmt.Sprintf("expires=%d", expires))
	return head + ";" + strings.Join(params, ";")
}

// contactExpires extracts an expires parameter from a Contact
// header value, or 3600 when absent/unparseable.
func contactExpires(contact string) int {
	for _, p := range strings.Split(contact, ";") {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(strings.ToLower(p), "expires=") {
			if n, err := strconv.Atoi(strings.TrimSpace(p[len("expires="):])); err == nil {
				return n
			}
		}
	}
	return grantedBindingExpires
}
