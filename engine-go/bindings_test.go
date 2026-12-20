package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A restart must not lose gateway registrations: the phone still
// believes it is registered, so inbound calls would get 486 Busy
// until its next refresh. Bindings persist to bindings.json and
// a fresh Server on the same config directory restores them.
func TestBindingsSurviveRestart(t *testing.T) {
	srv, ct := testServer(t)
	reg := ParseSip([]byte("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKb1\r\n" +
		"From: <sip:alice1@sip-gateway>;tag=u1\r\nTo: <sip:alice1@sip-gateway>\r\n" +
		"Call-ID: regb@phone\r\nCSeq: 1 REGISTER\r\nContact: <sip:alice1@10.0.0.5:5060>;expires=3600\r\nExpires: 3600\r\nContent-Length: 0\r\n\r\n"))
	srv.handleRegister(reg, userAddr)
	nonce := ParseAuth(ParseSip(ct.sent[len(ct.sent)-1].data).Get("www-authenticate"))["nonce"]
	auth := DigestResponse("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway")
	reg2 := ParseSip([]byte("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKb2\r\n" +
		"From: <sip:alice1@sip-gateway>;tag=u1\r\nTo: <sip:alice1@sip-gateway>\r\n" +
		"Call-ID: regb@phone\r\nCSeq: 2 REGISTER\r\nContact: <sip:alice1@10.0.0.5:5060>;expires=3600\r\n" +
		"Authorization: " + auth + "\r\nExpires: 3600\r\nContent-Length: 0\r\n\r\n"))
	srv.handleRegister(reg2, userAddr)
	resp := string(ct.sent[len(ct.sent)-1].data)
	if !strings.Contains(resp, "200 OK") {
		t.Fatalf("expected 200, got %s", resp)
	}
	// Granted expiry is a full hour so the phone stays logged in.
	if !strings.Contains(resp, "Expires: 3600") || !strings.Contains(resp, "expires=3600") {
		t.Fatalf("granted expires not 3600: %s", resp)
	}
	// bindings.json written beside users.json, mode 0600.
	info, err := os.Stat(filepath.Join(filepath.Dir(srv.cfg.UsersFile), "bindings.json"))
	if err != nil {
		t.Fatalf("bindings.json not written: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("bindings.json mode = %o, want 600", info.Mode().Perm())
	}
	// Simulated restart: new Server, same config files.
	srv2 := NewServer(srv.cfg)
	got := srv2.bindings["alice1"]
	if got == nil || got.String() != userAddr.String() {
		t.Fatalf("binding not restored after restart: %v", got)
	}
	if exp := srv2.bindingExp["alice1"]; !exp.After(time.Now()) || exp.After(time.Now().Add(3601*time.Second)) {
		t.Fatalf("restored expiry out of range: %v", exp)
	}
}

// Expired or malformed persisted bindings are never restored.
func TestLoadBindingsSkipsExpiredAndBad(t *testing.T) {
	srv, _ := testServer(t)
	stored := map[string]persistedBinding{
		"expired": {Addr: "10.0.0.9:5060", ExpiresAt: time.Now().Add(-time.Minute).Unix()},
		"badaddr": {Addr: "not-an-address", ExpiresAt: time.Now().Add(time.Minute).Unix()},
		"good":    {Addr: "10.0.0.10:5070", ExpiresAt: time.Now().Add(time.Minute).Unix()},
	}
	srv.writeBindings(stored)
	srv2 := NewServer(srv.cfg)
	if srv2.bindings["expired"] != nil || srv2.bindings["badaddr"] != nil {
		t.Fatalf("expired/bad binding restored: %v", srv2.bindings)
	}
	if got := srv2.bindings["good"]; got == nil || got.Port != 5070 {
		t.Fatalf("good binding not restored: %v", got)
	}
}

func TestContactWithExpires(t *testing.T) {
	cases := map[string]string{
		"<sip:alice1@10.0.0.5:5060>":                  "<sip:alice1@10.0.0.5:5060>;expires=300",
		"<sip:alice1@10.0.0.5:5060>;expires=3600":     "<sip:alice1@10.0.0.5:5060>;expires=300",
		"<sip:alice1@10.0.0.5:5060>;q=1;expires=3600": "<sip:alice1@10.0.0.5:5060>;q=1;expires=300",
		"<sip:alice1@10.0.0.5:5060;transport=udp>":    "<sip:alice1@10.0.0.5:5060;transport=udp>;expires=300",
	}
	for in, want := range cases {
		if got := contactWithExpires(in, 300); got != want {
			t.Fatalf("contactWithExpires(%q) = %q, want %q", in, got, want)
		}
	}
}
