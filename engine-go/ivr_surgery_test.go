package main

import (
	"net"
	"strings"
	"testing"
	"time"
)

// Gateway-user BYE must be plain RFC 3261: simple branch token, no
// valueless ;rport, no +sip.instance contact parameter. The trunk
// fingerprint form stays for trunk legs.
func TestGatewayUserByePlainHeaders(t *testing.T) {
	req := Build("BYE", "sip:test@192.168.1.151:14850", BuildOpts{
		Plain: true, LocalIP: "203.0.113.10", LocalPort: 5060,
		FromUser: "000", FromHost: "sip.example.com",
		ToUser: "test", ToHost: "sip.example.com",
		FromURI: "sip:000@sip.example.com", ToURI: "sip:test@sip.example.com",
		CallID: "abc..", CSeq: 3, Branch: NewPlainBranch(),
		FromTag: "localtag", ToTag: "remotetag",
	})
	s := string(req)
	via := ""
	for _, line := range strings.Split(s, "\r\n") {
		if strings.HasPrefix(line, "Via:") {
			via = line
		}
	}
	if !strings.HasPrefix(via, "Via: SIP/2.0/UDP 203.0.113.10:5060;branch=z9hG4bK") {
		t.Fatalf("via: %s", via)
	}
	if strings.Contains(via, "rport") || strings.Contains(via, "-524287-") {
		t.Fatalf("via must be plain: %s", via)
	}
	if strings.Contains(s, "+sip.instance") {
		t.Fatalf("contact must be plain:\n%s", s)
	}
	if !strings.Contains(s, "CSeq: 3 BYE") || !strings.Contains(s, "From: <sip:000@sip.example.com>;tag=localtag") ||
		!strings.Contains(s, "To: <sip:test@sip.example.com>;tag=remotetag") {
		t.Fatalf("dialog headers:\n%s", s)
	}
	// Trunk form unchanged (fingerprint).
	trunkReq := string(Build("BYE", "sip:x@provider.example.com", BuildOpts{
		LocalIP: "203.0.113.10", LocalPort: 5060, Branch: NewBranch(), CallID: "c", CSeq: 2,
	}))
	if !strings.Contains(trunkReq, ";rport") || !strings.Contains(trunkReq, "+sip.instance") {
		t.Fatalf("trunk fingerprint lost:\n%s", trunkReq)
	}
}

// A gateway-user/IVR BYE must never be copied to the trunk proxy:
// SIP provider Asterisk answers 400 Malformed topmost Via, which cleared
// the pending entry and stopped retransmission to the phone.
func TestSendByeGatewayUserSingleDestination(t *testing.T) {
	s := &Server{pending: map[string]*Pend{}, legs: map[string]*Leg{},
		cfg: Config{LocalPort: 5060, TrunkProxy: "127.0.0.1:22651"}}
	ct := &captureTransport{}
	s.transport = ct
	userAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.21"), Port: 14850}
	leg := &Leg{CallID: "ivr1", Kind: "gateway-user", Dest: "000", Addr: userAddr,
		RemoteURI: "sip:test@192.168.1.151:14850", LocalTag: "lt", RemoteTag: "rt",
		LocalUser: "09649000001", RemoteUser: "test", CSeq: 2,
		Trunk: &Trunk{User: "09649000001", Host: "provider.example.com", Port: 5060}}
	s.SendBye(leg, "")
	if len(ct.sent) != 1 {
		t.Fatalf("BYE sent %d copies, want 1 (user only)", len(ct.sent))
	}
}

func TestAmountWords(t *testing.T) {
	cases := []struct {
		n      int64
		prefix string
		want   string
	}{
		{0, "", "n0"},
		{125, "", "n1 hundred n25"}, // একশো পঁচিশ
		{50, "", "n50"},             // পঞ্চাশ
		{1000, "", "n1 thousand"},
		{150000, "", "n1 lakh n50 thousand"},
		{125, "en-", "en-n1 en-hundred en-n20 en-n5"}, // one hundred twenty-five
		{50, "en-", "en-n50"},
		{19, "en-", "en-n19"},
		{99, "en-", "en-n90 en-n9"},
	}
	for _, c := range cases {
		got := strings.Join(amountWords(c.n, c.prefix), " ")
		if got != c.want {
			t.Fatalf("amountWords(%d,%q) = %s, want %s", c.n, c.prefix, got, c.want)
		}
	}
}

func TestBalanceStaleCacheFallback(t *testing.T) {
	balanceCacheMu.Lock()
	balanceCache["stale-user"] = cachedBalance{balance: 42.5, at: time.Now().Add(-10 * time.Minute)}
	balanceCacheMu.Unlock()
	defer func() {
		balanceCacheMu.Lock()
		delete(balanceCache, "stale-user")
		balanceCacheMu.Unlock()
	}()
	// Unreachable base: stale value must answer immediately.
	start := time.Now()
	bal, err := fetchProviderBalance("http://127.0.0.1:1", "stale-user", "x")
	if err != nil || bal != 42.5 {
		t.Fatalf("stale fallback %v %v", bal, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("stale fallback must be instant")
	}
}
