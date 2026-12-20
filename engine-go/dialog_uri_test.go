package main

import (
	"net"
	"strings"
	"testing"
)

// Live trace 19 Dec: inbound INVITE To was the DID at the router BD
// IP:15060, Contact at provider, no Record-Route. Our BYE guessed
// From/To as user@103.170.231.10; provider answered 200 OK but the
// caller leg stayed up. BYE must swap the exact original dialog URIs.
func TestInboundByeExactDialogURIs(t *testing.T) {
	srv, ct := testServer(t)
	msg := ParseSip([]byte("INVITE sip:09649000001@203.0.113.21:15060 SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 103.170.231.10:5060;branch=z9hG4bK9;rport\r\n" +
		"From: \"09638954227\" <sip:09638954227@provider.example.com>;tag=callertag\r\n" +
		"To: <sip:09649000001@203.0.113.21:15060>\r\n" +
		"Call-ID: inbound-uri-1\r\nCSeq: 1 INVITE\r\n" +
		"Contact: <sip:09638954227@103.170.231.10:5060>\r\n" +
		"Content-Length: 0\r\n\r\n"))
	leg := &Leg{CallID: "inbound-uri-1", Dest: "09638954227", Kind: "inbound-trunk",
		Addr:      &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651},
		RemoteURI: ContactURI(msg), RouteSet: RouteSetForDialog(msg, true),
		LocalURI: HeaderURI(msg.Get("to")), RemoteDialogURI: HeaderURI(msg.Get("from")),
		LocalTag: "localtag", RemoteTag: msg.Tag("from"),
		LocalUser: "09649000001", LocalHost: "103.170.231.10",
		RemoteUser: "09638954227", RemoteHost: "103.170.231.10", Answered: true}
	srv.SendBye(leg, "")
	bye := string(lastMethod(ct, "BYE"))
	if !strings.Contains(bye, "From: <sip:09649000001@203.0.113.21:15060>;tag=localtag") {
		t.Fatalf("BYE From must be exact original To URI:\n%s", bye)
	}
	if !strings.Contains(bye, "To: <sip:09638954227@provider.example.com>;tag=callertag") {
		t.Fatalf("BYE To must be exact original From URI:\n%s", bye)
	}
	if strings.Contains(bye, "@103.170.231.10>;tag=") {
		t.Fatalf("BYE dialog URI guessed from Contact host:\n%s", bye)
	}
}

func TestOutboundByeExactDialogURIsFrom200(t *testing.T) {
	srv, ct := testServer(t)
	ok := ParseSip([]byte("SIP/2.0 200 OK\r\n" +
		"Via: SIP/2.0/UDP 203.0.113.10:5060;branch=z9hG4bK2;rport\r\n" +
		"From: <sip:09649000001@provider.example.com>;tag=localtag\r\n" +
		"To: <sip:+8801300000000@provider.example.com>;tag=calleetag\r\n" +
		"Call-ID: outbound-uri-1\r\nCSeq: 101 INVITE\r\n" +
		"Contact: <sip:+8801300000000@103.170.231.10:5060>\r\n" +
		"Content-Length: 0\r\n\r\n"))
	trunk := &Trunk{Host: "provider.example.com", Port: 5060, User: "09649000001", MaxCalls: 2}
	pend := &Pend{Type: "gateway-trunk", Dest: "+8801300000000", FromTag: "localtag",
		ToTag: "calleetag", Trunk: trunk, RTPPort: 5060,
		FromURI: "sip:09649000001@provider.example.com", ToURI: "sip:+8801300000000@provider.example.com"}
	leg := srv.makeLeg(ok, pend, "103.170.231.10", 20000,
		&net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651})
	srv.SendBye(leg, "")
	bye := string(lastMethod(ct, "BYE"))
	if !strings.Contains(bye, "From: <sip:09649000001@provider.example.com>;tag=localtag") ||
		!strings.Contains(bye, "To: <sip:+8801300000000@provider.example.com>;tag=calleetag") {
		t.Fatalf("outbound BYE dialog URIs wrong:\n%s", bye)
	}
	// ACK for the same dialog uses the same exact URIs.
	srv.sendAck(ok, pend, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651})
	ack := string(lastMethod(ct, "ACK"))
	if !strings.Contains(ack, "From: <sip:09649000001@provider.example.com>;tag=localtag") ||
		!strings.Contains(ack, "To: <sip:+8801300000000@provider.example.com>;tag=calleetag") {
		t.Fatalf("ACK dialog URIs wrong:\n%s", ack)
	}
}

func TestHeaderURI(t *testing.T) {
	cases := map[string]string{
		`"Name" <sip:a@b.net:5060>;tag=x`:   "sip:a@b.net:5060",
		"<sip:a@b.net;transport=udp>;tag=x": "sip:a@b.net;transport=udp",
		"sip:a@b.net;tag=x":                 "sip:a@b.net",
		"":                                  "",
	}
	for in, want := range cases {
		if got := HeaderURI(in); got != want {
			t.Fatalf("HeaderURI(%q) = %q, want %q", in, got, want)
		}
	}
}
