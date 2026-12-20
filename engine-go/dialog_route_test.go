package main

import (
	"net"
	"strings"
	"testing"
)

const rrInvite = "INVITE sip:09649000001@203.0.113.21:15060 SIP/2.0\r\n" +
	"Via: SIP/2.0/UDP 103.170.231.10:5060;branch=z9hG4bK1;rport\r\n" +
	"Record-Route: <sip:proxy2.provider.example.com;lr>, <sip:proxy1.provider.example.com;lr>\r\n" +
	"From: <sip:09638954227@provider.example.com>;tag=callertag\r\n" +
	"To: <sip:09649000001@provider.example.com>\r\n" +
	"Call-ID: inbound-call-1\r\nCSeq: 1 INVITE\r\n" +
	"Contact: <sip:09638954227@103.170.231.10:5060>\r\n" +
	"Content-Length: 0\r\n\r\n"

func TestInboundByeUsesRouteSetAndContact(t *testing.T) {
	srv, ct := testServer(t)
	msg := ParseSip([]byte(rrInvite))
	leg := &Leg{CallID: "inbound-call-1", Dest: "09638954227", Kind: "inbound-trunk",
		Addr:      &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651},
		RemoteURI: ContactURI(msg), RouteSet: RouteSetForDialog(msg, true),
		LocalTag: "localtag", RemoteTag: msg.Tag("from"),
		LocalUser: "09649000001", LocalHost: "provider.example.com",
		RemoteUser: "09638954227", RemoteHost: "provider.example.com", Answered: true}
	srv.SendBye(leg, "")
	bye := string(lastMethod(ct, "BYE"))
	if !strings.HasPrefix(bye, "BYE sip:09638954227@103.170.231.10:5060 SIP/2.0") {
		t.Fatalf("BYE Request-URI is not the remote target Contact:\n%s", bye)
	}
	i2 := strings.Index(bye, "Route: <sip:proxy2.provider.example.com;lr>")
	i1 := strings.Index(bye, "Route: <sip:proxy1.provider.example.com;lr>")
	if i2 < 0 || i1 < 0 || i2 > i1 {
		t.Fatalf("UAS route set must keep INVITE Record-Route order:\n%s", bye)
	}
	if !strings.Contains(bye, "From: <sip:09649000001@provider.example.com>;tag=localtag") ||
		!strings.Contains(bye, "To: <sip:09638954227@provider.example.com>;tag=callertag") ||
		!strings.Contains(bye, "Call-ID: inbound-call-1") {
		t.Fatalf("BYE dialog identifiers wrong:\n%s", bye)
	}
}

func TestOutboundByeReversesRecordRouteAndUsesContact(t *testing.T) {
	srv, ct := testServer(t)
	ok := ParseSip([]byte("SIP/2.0 200 OK\r\n" +
		"Via: SIP/2.0/UDP 203.0.113.10:5060;branch=z9hG4bK2;rport\r\n" +
		"Record-Route: <sip:proxy2.provider.example.com;lr>\r\n" +
		"Record-Route: <sip:proxy1.provider.example.com;lr>\r\n" +
		"From: <sip:09649000001@provider.example.com>;tag=localtag\r\n" +
		"To: <sip:+8801300000000@provider.example.com>;tag=calleetag\r\n" +
		"Call-ID: outbound-call-1\r\nCSeq: 101 INVITE\r\n" +
		"Contact: <sip:+8801300000000@103.170.231.10:5060>\r\n" +
		"Content-Length: 0\r\n\r\n"))
	trunk := &Trunk{Host: "provider.example.com", Port: 5060, User: "09649000001", MaxCalls: 2}
	pend := &Pend{Type: "gateway-trunk", Dest: "+8801300000000", FromTag: "localtag",
		ToTag: "calleetag", Trunk: trunk, RTPPort: 5060}
	leg := srv.makeLeg(ok, pend, "103.170.231.10", 20000,
		&net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651})
	srv.SendBye(leg, "")
	bye := string(lastMethod(ct, "BYE"))
	if !strings.HasPrefix(bye, "BYE sip:+8801300000000@103.170.231.10:5060 SIP/2.0") {
		t.Fatalf("outbound BYE Request-URI is not the 200 OK Contact:\n%s", bye)
	}
	i1 := strings.Index(bye, "Route: <sip:proxy1.provider.example.com;lr>")
	i2 := strings.Index(bye, "Route: <sip:proxy2.provider.example.com;lr>")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Fatalf("UAC route set must reverse 200 OK Record-Route order:\n%s", bye)
	}
}

func TestResponseCopiesRecordRoute(t *testing.T) {
	msg := ParseSip([]byte(rrInvite))
	resp := string(BuildResponse(msg, 200, "OK", "203.0.113.10", 5060, "tag1", nil, nil))
	if !strings.Contains(resp, "Record-Route: <sip:proxy2.provider.example.com;lr>, <sip:proxy1.provider.example.com;lr>") {
		t.Fatalf("200 OK must copy Record-Route:\n%s", resp)
	}
}

func TestForeignRTCPFirstDoesNotLatchUserSession(t *testing.T) {
	s := NewServer(Config{SharedRTP: true})
	user := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("167.71.161.233"), Port: 54646}, shared: true, srv: s}
	trunk := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("103.170.231.10"), Port: 20000},
		sendTo: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651}, trunk: true, shared: true, srv: s}
	s.rtpSessions = []*RTPSession{trunk, user}
	rtcp := make([]byte, 28)
	rtcp[0], rtcp[1] = 0x80, 200 // RTCP sender report
	// Foreign VPN phone: RTCP from RTP-port+1 arrives before audio.
	s.routeRTP(rtcp, &net.UDPAddr{IP: net.ParseIP("167.71.161.233"), Port: 54647})
	if user.latched {
		t.Fatal("RTCP latched the user session to the wrong port")
	}
	// Audio from a remapped NAT port (differs from SDP port) must latch.
	s.routeRTP(rtpPkt(), &net.UDPAddr{IP: net.ParseIP("167.71.161.233"), Port: 61000})
	if user.RxPackets.Load() != 1 || user.remote.Port != 61000 {
		t.Fatalf("foreign audio dropped: rx=%d remote=%v", user.RxPackets.Load(), user.remote)
	}
	s.routeRTP(rtpPkt(), &net.UDPAddr{IP: net.ParseIP("167.71.161.233"), Port: 61000})
	if user.RxPackets.Load() != 2 {
		t.Fatalf("latched foreign audio dropped: rx=%d", user.RxPackets.Load())
	}
}
