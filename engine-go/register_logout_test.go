package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func qopAuth(user, pass, realm, nonce, method, uri, nc string) string {
	ha1 := md5hex(user + ":" + realm + ":" + pass)
	ha2 := md5hex(method + ":" + uri)
	resp := md5hex(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, nc, "cnonce1", ha2))
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", algorithm=MD5, qop=auth, nc=%s, cnonce="cnonce1"`,
		user, realm, nonce, uri, resp, nc)
}

func registerMsg(auth string, expires int, cseq int) *SipMessage {
	authLine := ""
	if auth != "" {
		authLine = "Authorization: " + auth + "\r\n"
	}
	return ParseSip([]byte(fmt.Sprintf("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKb%d\r\n"+
		"From: <sip:alice1@sip-gateway>;tag=u1\r\nTo: <sip:alice1@sip-gateway>\r\n"+
		"Call-ID: reg@phone\r\nCSeq: %d REGISTER\r\nContact: <sip:alice1@10.0.0.5:5060>\r\n%sExpires: %d\r\nContent-Length: 0\r\n\r\n",
		cseq, cseq, authLine, expires)))
}

func lastResp(ct *captureTransport) string {
	return string(ct.sent[len(ct.sent)-1].data)
}

// A phone asking for a short Expires is granted a full hour so it
// does not re-register constantly; Expires 0 still unregisters.
func TestRegisterGrantsOneHour(t *testing.T) {
	srv, ct := testServer(t)
	srv.handleRegister(registerMsg("", 60, 1), userAddr)
	nonce := ParseAuth(ParseSip(ct.sent[len(ct.sent)-1].data).Get("www-authenticate"))["nonce"]
	auth := qopAuth("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", "00000001")
	srv.handleRegister(registerMsg(auth, 60, 2), userAddr)
	resp := lastResp(ct)
	if !strings.Contains(resp, "200 OK") || !strings.Contains(resp, "Expires: 3600") || !strings.Contains(resp, "expires=3600") {
		t.Fatalf("expected 200 with granted 3600, got %s", resp)
	}
	if exp := srv.bindingExp["alice1"]; exp.Before(time.Now().Add(3590 * time.Second)) {
		t.Fatalf("binding expiry too short: %v", exp)
	}
	auth2 := qopAuth("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", "00000002")
	srv.handleRegister(registerMsg(auth2, 0, 3), userAddr)
	if srv.bindings["alice1"] != nil {
		t.Fatal("Expires 0 did not unregister")
	}
}

// An expired/unknown nonce must get a 401 stale=true re-challenge,
// never a 403 (which makes PortSIP show logged out), and must not
// count toward the auth lockout.
func TestRegisterStaleNonceRechallenges(t *testing.T) {
	srv, ct := testServer(t)
	auth := qopAuth("alice1", "secret123", "sip-gateway", "deadbeefdeadbeef", "REGISTER", "sip:sip-gateway", "00000001")
	srv.handleRegister(registerMsg(auth, 3600, 1), userAddr)
	resp := lastResp(ct)
	if !strings.Contains(resp, "401") || !strings.Contains(resp, "stale=true") {
		t.Fatalf("expected 401 stale=true, got %s", resp)
	}
	if len(srv.authFails[userAddr.IP.String()]) != 0 {
		t.Fatal("stale nonce counted toward auth lockout")
	}
	// Retrying with the fresh nonce succeeds.
	nonce := ParseAuth(ParseSip(ct.sent[len(ct.sent)-1].data).Get("www-authenticate"))["nonce"]
	auth2 := qopAuth("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", "00000001")
	srv.handleRegister(registerMsg(auth2, 3600, 2), userAddr)
	if !strings.Contains(lastResp(ct), "200 OK") {
		t.Fatalf("retry with fresh nonce failed: %s", lastResp(ct))
	}
}

// REGISTER nc repeats (UDP retransmission) and resets (app restart
// reusing a cached nonce) are accepted; a wrong password still 403s.
func TestRegisterNcTolerant(t *testing.T) {
	srv, ct := testServer(t)
	srv.handleRegister(registerMsg("", 3600, 1), userAddr)
	nonce := ParseAuth(ParseSip(ct.sent[len(ct.sent)-1].data).Get("www-authenticate"))["nonce"]
	for i, nc := range []string{"00000005", "00000005", "00000001"} {
		auth := qopAuth("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", nc)
		srv.handleRegister(registerMsg(auth, 3600, 2+i), userAddr)
		if !strings.Contains(lastResp(ct), "200 OK") {
			t.Fatalf("nc %s rejected: %s", nc, lastResp(ct))
		}
	}
	bad := qopAuth("alice1", "wrongpass", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", "00000009")
	srv.handleRegister(registerMsg(bad, 3600, 9), userAddr)
	if !strings.Contains(lastResp(ct), "403") {
		t.Fatalf("wrong password not 403: %s", lastResp(ct))
	}
}
