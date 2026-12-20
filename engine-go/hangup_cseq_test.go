package main

import (
	"net"
	"strings"
	"testing"
)

func TestByePerDialogCSeq(t *testing.T) {
	s, ct := testServer(t)
	leg := &Leg{CallID: "abc", Kind: "inbound-trunk", Dest: "09649000004",
		RemoteURI: "sip:09649000004@103.170.231.10:5060",
		LocalURI:  "sip:09649000001@103.170.231.10", RemoteDialogURI: "sip:09649000004@103.170.231.10:5060",
		LocalTag: "ourtag", RemoteTag: "973170", CSeq: 1,
		Addr: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651}}
	s.SendBye(leg, "")
	sent := string(ct.sent[len(ct.sent)-1].data)
	if !strings.Contains(sent, "CSeq: 2 BYE") {
		t.Fatalf("BYE CSeq not INVITE+1:\n%s", sent)
	}
	if !strings.Contains(sent, "From: <sip:09649000001@103.170.231.10>;tag=ourtag") {
		t.Fatalf("BYE From/tag wrong:\n%s", sent)
	}
	if !strings.Contains(sent, "To: <sip:09649000004@103.170.231.10:5060>;tag=973170") {
		t.Fatalf("BYE To/tag wrong:\n%s", sent)
	}
}

func TestTraceHeadersExcludesAuth(t *testing.T) {
	tr := TraceHeaders([]byte("BYE sip:x SIP/2.0\r\nAuthorization: Digest secret\r\nCall-ID: 1\r\n\r\n"))
	if strings.Contains(tr, "secret") || !strings.Contains(tr, "Call-ID: 1") {
		t.Fatalf("trace wrong: %s", tr)
	}
}
