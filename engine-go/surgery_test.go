package main

import (
	"net"
	"sync"
	"testing"
	"time"
)

func rtpPkt() []byte {
	p := make([]byte, 172)
	p[0] = 0x80
	return p
}

func TestRouteRTPLoopbackNeverCrossWiresToUser(t *testing.T) {
	s := NewServer(Config{SharedRTP: true})
	user := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("198.51.100.22"), Port: 10000}, shared: true, srv: s}
	trunk := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("103.170.231.10"), Port: 20000},
		sendTo: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651}, trunk: true, shared: true, srv: s}
	s.rtpSessions = []*RTPSession{user, trunk} // user first: old code latched loopback here
	s.routeRTP(rtpPkt(), &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651})
	if trunk.RxPackets.Load() != 1 || user.RxPackets.Load() != 0 {
		t.Fatalf("loopback media cross-wired: trunk rx=%d user rx=%d", trunk.RxPackets.Load(), user.RxPackets.Load())
	}
	if user.latched {
		t.Fatal("user session must not latch to loopback media")
	}
}

func TestRouteRTPUserSourceIPDiffersFromSignaling(t *testing.T) {
	s := NewServer(Config{SharedRTP: true})
	user := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("198.51.100.22"), Port: 10000}, shared: true, srv: s}
	trunk := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("103.170.231.10"), Port: 20000},
		sendTo: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22651}, trunk: true, shared: true, srv: s}
	s.rtpSessions = []*RTPSession{trunk, user}
	// VPN split exit: RTP arrives from a different public IP.
	s.routeRTP(rtpPkt(), &net.UDPAddr{IP: net.ParseIP("45.9.9.9"), Port: 40000})
	if user.RxPackets.Load() != 1 || trunk.RxPackets.Load() != 0 {
		t.Fatalf("user media dropped/cross-wired: user rx=%d trunk rx=%d", user.RxPackets.Load(), trunk.RxPackets.Load())
	}
	if user.remote.Port != 40000 {
		t.Fatalf("user session did not latch to real RTP source: %v", user.remote)
	}
}

func TestRecordUsageOnceUnderConcurrentTeardown(t *testing.T) {
	s := NewServer(Config{UsersFile: t.TempDir() + "/users.json"})
	s.users = map[string]GwUser{"999": {Enabled: true}}
	leg := &Leg{Kind: "gateway-user", RemoteUser: "999", Dest: "+8801700000001",
		Answered: true, StartedAt: time.Now().Add(-30 * time.Second)}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.recordUsage(leg) }()
	}
	wg.Wait()
	if got := s.LoadUsers()["999"].UsedSeconds; got < 29 || got > 31 {
		t.Fatalf("usage double-counted: %d", got)
	}
	if len(s.cdr) != 1 {
		t.Fatalf("CDR duplicated: %d entries", len(s.cdr))
	}
}
