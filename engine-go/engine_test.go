package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type captureTransport struct {
	mu   sync.Mutex
	sent []sentPkt
}
type sentPkt struct {
	data []byte
	addr *net.UDPAddr
}

func (c *captureTransport) Send(data []byte, addr *net.UDPAddr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, sentPkt{data, addr})
}
func (c *captureTransport) to(addr *net.UDPAddr) [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [][]byte
	for _, p := range c.sent {
		if p.addr.String() == addr.String() {
			out = append(out, p.data)
		}
	}
	return out
}
func (c *captureTransport) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = nil
}

var (
	userAddr = &net.UDPAddr{IP: net.ParseIP("10.0.0.5"), Port: 5060}
	provAddr = &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 15060}
)

func testServer(t *testing.T) (*Server, *captureTransport) {
	dir := t.TempDir()
	users := fmt.Sprintf(`{"realm":"sip-gateway","users":{"alice1":{"ha1":"%s","enabled":true}}}`,
		md5hex("alice1:sip-gateway:secret123"))
	usersFile := filepath.Join(dir, "users.json")
	os.WriteFile(usersFile, []byte(users), 0600)
	cfg := Config{
		SipHost: "127.0.0.1", SipPort: 15060, SipUser: "09649000002", SipPass: "trunkpass",
		LocalPort: 15061, RtpBase: 14000, UsersFile: usersFile,
		TrunksFile: filepath.Join(dir, "trunks.json"), SoundsDir: dir,
	}
	srv := NewServer(cfg)
	srv.running = true
	ct := &captureTransport{}
	srv.transport = ct
	srv.egressIP = "203.0.113.22"
	srv.egressAt = time.Now()
	srv.SetTrunks(nil)
	return srv, ct
}

func gwInvite(srv *Server, ct *captureTransport, callID, dest string) (prov, usr [][]byte) {
	sdp := SdpOffer("10.0.0.5", 40000)
	inv := ParseSip([]byte(fmt.Sprintf(
		"INVITE sip:%s@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bK%s\r\n"+
			"From: <sip:alice1@sip-gateway>;tag=t%s\r\nTo: <sip:%s@sip-gateway>\r\n"+
			"Call-ID: %s@phone\r\nCSeq: 1 INVITE\r\nContact: <sip:alice1@10.0.0.5:5060>\r\n"+
			"Content-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
		dest, callID, callID, dest, callID, len(sdp), sdp)))
	srv.handleInvite(inv, userAddr)
	chal := ParseSip(ct.sent[len(ct.sent)-1].data)
	nonce := ParseAuth(chal.Get("www-authenticate"))["nonce"]
	auth := DigestResponse("alice1", "secret123", "sip-gateway", nonce, "INVITE", "sip:"+dest+"@sip-gateway")
	inv2 := ParseSip([]byte(fmt.Sprintf(
		"INVITE sip:%s@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bK%sb\r\n"+
			"From: <sip:alice1@sip-gateway>;tag=t%s\r\nTo: <sip:%s@sip-gateway>\r\n"+
			"Call-ID: %s@phone\r\nCSeq: 2 INVITE\r\nContact: <sip:alice1@10.0.0.5:5060>\r\n"+
			"Authorization: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
		dest, callID, callID, dest, callID, auth, len(sdp), sdp)))
	ct.clear()
	srv.handleInvite(inv2, userAddr)
	return ct.to(provAddr), ct.to(userAddr)
}

func TestRegistrar(t *testing.T) {
	srv, ct := testServer(t)
	reg := ParseSip([]byte("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKr1\r\n" +
		"From: <sip:alice1@sip-gateway>;tag=u1\r\nTo: <sip:alice1@sip-gateway>\r\n" +
		"Call-ID: reg1@phone\r\nCSeq: 1 REGISTER\r\nContact: <sip:alice1@10.0.0.5:5060>\r\nExpires: 3600\r\nContent-Length: 0\r\n\r\n"))
	srv.handleRegister(reg, userAddr)
	if !strings.Contains(string(ct.sent[len(ct.sent)-1].data), "401 Unauthorized") {
		t.Fatal("expected 401 challenge")
	}
	nonce := ParseAuth(ParseSip(ct.sent[len(ct.sent)-1].data).Get("www-authenticate"))["nonce"]
	auth := DigestResponse("alice1", "secret123", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway")
	reg2 := ParseSip([]byte("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKr2\r\n" +
		"From: <sip:alice1@sip-gateway>;tag=u1\r\nTo: <sip:alice1@sip-gateway>\r\n" +
		"Call-ID: reg1@phone\r\nCSeq: 2 REGISTER\r\nContact: <sip:alice1@10.0.0.5:5060>\r\n" +
		"Authorization: " + auth + "\r\nExpires: 3600\r\nContent-Length: 0\r\n\r\n"))
	srv.handleRegister(reg2, userAddr)
	if !strings.Contains(string(ct.sent[len(ct.sent)-1].data), "200 OK") {
		t.Fatal("expected 200 after digest")
	}
	if srv.bindings["alice1"] == nil {
		t.Fatal("binding missing")
	}
}

func TestGatewayRelayAndHangup(t *testing.T) {
	srv, ct := testServer(t)
	prov, usr := gwInvite(srv, ct, "gw1", "01300000000")
	if len(usr) != 2 || !strings.Contains(string(usr[0]), "100 Trying") ||
		!strings.Contains(string(usr[1]), "180 Ringing") {
		t.Fatalf("user should get 100+180, got %d", len(usr))
	}
	if len(prov) != 1 || ParseSip(prov[0]).Method != "INVITE" ||
		!strings.Contains(string(prov[0]), "From: <sip:09649000002@") ||
		strings.Contains(strings.Split(string(prov[0]), "\r\n\r\n")[0], "alice1") {
		t.Fatalf("trunk INVITE wrong: %s", prov)
	}
	if !strings.Contains(string(prov[0]), "User-Agent: Groundwire") {
		t.Fatal("UA not Groundwire")
	}
	trunkInv := ParseSip(prov[0])
	trunkCallID := trunkInv.Get("call-id")
	fromTag := trunkInv.Tag("from")

	// trunk 401 -> authed re-INVITE same From tag
	ct.clear()
	chal := ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=x\r\n"+
			"From: <sip:09649000002@127.0.0.1>;tag=%s\r\nTo: <sip:+8801300000000@127.0.0.1>;tag=prov1\r\n"+
			"Call-ID: %s\r\nCSeq: 1 INVITE\r\nWWW-Authenticate: Digest realm=\"semux.io\", nonce=\"tnonce\"\r\nContent-Length: 0\r\n\r\n",
		fromTag, trunkCallID)))
	srv.handleResponse(chal, provAddr)
	reinv := ParseSip(ct.sent[len(ct.sent)-1].data)
	if reinv.Method != "INVITE" || reinv.Tag("from") != fromTag {
		t.Fatalf("re-INVITE tag changed: %s vs %s", reinv.Tag("from"), fromTag)
	}

	// trunk 200 -> user 200, bridged
	ct.clear()
	provSdp := SdpOffer("127.0.0.1", 30000)
	ok200 := ParseSip(append([]byte(fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=y\r\n"+
			"From: <sip:09649000002@127.0.0.1>;tag=%s\r\nTo: <sip:+8801300000000@127.0.0.1>;tag=prov1\r\n"+
			"Call-ID: %s\r\nCSeq: 2 INVITE\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n",
		fromTag, trunkCallID, len(provSdp))), provSdp...))
	srv.handleResponse(ok200, provAddr)
	time.Sleep(200 * time.Millisecond)
	usr = ct.to(userAddr)
	if len(usr) == 0 || !strings.Contains(string(usr[len(usr)-1]), "200 OK") {
		t.Fatal("user did not get 200")
	}
	userLeg := srv.legs["gw1@phone"]
	trunkLeg := srv.legs[trunkCallID]
	if userLeg == nil || trunkLeg == nil || userLeg.Peer != trunkLeg {
		t.Fatal("legs not bridged")
	}

	// user BYE -> BYE trunk with dialog tags; BYE 401 -> resend BYE not INVITE
	ct.clear()
	bye := ParseSip([]byte(fmt.Sprintf(
		"BYE sip:01300000000@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKb1\r\n"+
			"From: <sip:alice1@sip-gateway>;tag=tgw1\r\nTo: <sip:01300000000@sip-gateway>;tag=%s\r\n"+
			"Call-ID: gw1@phone\r\nCSeq: 3 BYE\r\nContent-Length: 0\r\n\r\n", userLeg.LocalTag)))
	srv.handleBye(bye, userAddr)
	prov = ct.to(provAddr)
	if len(prov) != 1 || ParseSip(prov[0]).Method != "BYE" {
		t.Fatalf("expected BYE to trunk, got %v", prov)
	}
	byeMsg := ParseSip(prov[0])
	if byeMsg.Tag("from") != fromTag || byeMsg.Tag("to") != "prov1" {
		t.Fatalf("BYE tags wrong: %s %s", byeMsg.Tag("from"), byeMsg.Tag("to"))
	}
	ct.clear()
	bye401 := ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=z\r\n"+
			"From: <sip:09649000002@127.0.0.1>;tag=%s\r\nTo: <sip:+8801300000000@127.0.0.1>;tag=prov1\r\n"+
			"Call-ID: %s\r\nCSeq: %s BYE\r\nWWW-Authenticate: Digest realm=\"semux.io\", nonce=\"bnonce\"\r\nContent-Length: 0\r\n\r\n",
		fromTag, trunkCallID, strings.Fields(byeMsg.Get("cseq"))[0])))
	srv.handleResponse(bye401, provAddr)
	if len(ct.sent) != 1 || ParseSip(ct.sent[0].data).Method != "BYE" ||
		!strings.Contains(string(ct.sent[0].data), "Authorization: Digest") {
		t.Fatal("BYE 401 must resend BYE with auth, not INVITE")
	}
}

func TestTrunkPool(t *testing.T) {
	srv, ct := testServer(t)
	one, two := 1, 1
	_ = one
	_ = two
	srv.SetTrunks([]trunkConfig{
		{ID: "t1", SipHost: "127.0.0.1", SipUser: "09641111111", SipPass: "p1", MaxCalls: 1},
		{ID: "t2", SipHost: "127.0.0.1", SipUser: "09642222222", SipPass: "p2", MaxCalls: 1},
	})
	prov, _ := gwInvite(srv, ct, "pool1", "01300000000")
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "From: <sip:09641111111@") {
		t.Fatal("call1 should use trunk1")
	}
	prov, _ = gwInvite(srv, ct, "pool2", "01300000000")
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "From: <sip:09642222222@") {
		t.Fatal("call2 should use trunk2 (trunk1 full)")
	}
	prov, usr := gwInvite(srv, ct, "pool3", "01300000000")
	if len(prov) != 0 || len(usr) == 0 || !strings.Contains(string(usr[len(usr)-1]), "503") {
		t.Fatal("call3 should get 503, all busy")
	}
	// trunk1 call fails 402 -> slot free
	var pool1CID string
	for cid, p := range srv.pending {
		if p.Type == "gateway-trunk" && p.Trunk != nil && p.Trunk.ID == "t1" {
			pool1CID = cid
		}
	}
	fail := ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 402 Payment Required\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=f\r\n"+
			"From: <sip:09641111111@127.0.0.1>;tag=x\r\nTo: <sip:+8801300000000@127.0.0.1>;tag=y\r\n"+
			"Call-ID: %s\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n", pool1CID)))
	srv.handleResponse(fail, provAddr)
	if srv.trunks[0].Active != 0 {
		t.Fatal("402 should free trunk1 slot")
	}
	prov, _ = gwInvite(srv, ct, "pool4", "01300000000")
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "From: <sip:09641111111@") {
		t.Fatal("call4 should use trunk1 again")
	}
}

// Tunnel mode (playit/SakuraFrp): bahirer mapped SIP/RTP port advertise
// must be used with local bind fixed at RtpBase; IPv6/direct users unchanged.
func TestTunnelAdvertisePorts(t *testing.T) {
	srv, _ := testServer(t)
	srv.cfg.GwPublicIP = "203.0.113.7"
	srv.cfg.GwSipPort = 41234
	srv.cfg.GwRtpPort = 41235
	v4 := &net.UDPAddr{IP: net.ParseIP("10.0.0.9"), Port: 5060}
	v6 := &net.UDPAddr{IP: net.ParseIP("2401:f40:107b:9d::5"), Port: 5060}
	if got := srv.GwPortFor(v4); got != 41234 {
		t.Fatalf("GwPortFor v4 = %d, want 41234", got)
	}
	if got := srv.GwPortFor(v6); got != srv.cfg.LocalPort {
		t.Fatalf("GwPortFor v6 = %d, want LocalPort %d", got, srv.cfg.LocalPort)
	}
	if got := srv.GwRtpAdvertisePort(v4, 14000); got != 41235 {
		t.Fatalf("GwRtpAdvertisePort v4 = %d, want 41235", got)
	}
	if got := srv.GwRtpAdvertisePort(v6, 14000); got != 14000 {
		t.Fatalf("GwRtpAdvertisePort v6 = %d, want 14000", got)
	}
	if got := srv.gwUserRtpLocalPort(); got != srv.cfg.RtpBase {
		t.Fatalf("gwUserRtpLocalPort = %d, want fixed RtpBase %d", got, srv.cfg.RtpBase)
	}
	// Tunnel off: ager behaviour.
	srv.cfg.GwSipPort, srv.cfg.GwRtpPort = 0, 0
	if got := srv.GwPortFor(v4); got != srv.cfg.LocalPort {
		t.Fatalf("GwPortFor no-tunnel = %d, want LocalPort", got)
	}
	if got := srv.GwRtpAdvertisePort(v4, 14002); got != 14002 {
		t.Fatalf("GwRtpAdvertisePort no-tunnel = %d, want 14002", got)
	}
}

// Free-rate numbers (provider 0 taka) must deduct zero user minutes,
// including short codes after NormalizeNumber turns them into +16...
func TestFreeDest(t *testing.T) {
	free := []string{"09639121121", "+8809639121121", "09649123456", "+8809649123456", "16247", "+16247", "100", "123", "131"}
	for _, n := range free {
		if !freeDest(NormalizeNumber(n)) {
			t.Fatalf("freeDest(%s -> %s) = false, want true", n, NormalizeNumber(n))
		}
	}
	paid := []string{"01300000000", "+8801300000000", "8801300000000"}
	for _, n := range paid {
		if freeDest(NormalizeNumber(n)) {
			t.Fatalf("freeDest(%s -> %s) = true, want false", n, NormalizeNumber(n))
		}
	}
}

// Dedicated trunk assignment: assigned group members use only their
// trunk, shared-pool users and PickTrunk never touch a dedicated trunk,
// fallback only when allowed.
func TestDedicatedTrunkAssignment(t *testing.T) {
	srv, _ := testServer(t)
	srv.LoadUsers()
	en := true
	srv.SetTrunks([]trunkConfig{
		{ID: "a", SipHost: "127.0.0.1", SipUser: "09611111111", SipPass: "p", MaxCalls: 1, Enabled: &en},
		{ID: "b", SipHost: "127.0.0.1", SipUser: "09622222222", SipPass: "p", MaxCalls: 1, Enabled: &en},
	})
	assigned := GwUser{Enabled: true, AssignedTrunk: "09611111111"}
	srv.mu.Lock()
	srv.users["vip"] = assigned
	srv.users["vip2"] = assigned
	srv.users["alice1"] = GwUser{Enabled: true}
	srv.mu.Unlock()

	if got := srv.PickTrunkForUser("vip", assigned); got == nil || got.User != "09611111111" {
		t.Fatalf("assigned user should get dedicated trunk, got %v", got)
	}
	if got := srv.PickTrunkForUser("vip2", assigned); got == nil || got.User != "09611111111" {
		t.Fatalf("second group member should get dedicated trunk, got %v", got)
	}
	if got := srv.PickTrunkForUser("alice1", GwUser{Enabled: true}); got == nil || got.User != "09622222222" {
		t.Fatalf("shared user must not use dedicated trunk, got %v", got)
	}
	if got := srv.PickTrunk(); got == nil || got.User != "09622222222" {
		t.Fatalf("pool PickTrunk must skip dedicated trunk, got %v", got)
	}

	// Dedicated trunk busy: no fallback -> nil; fallback -> pool trunk.
	srv.mu.Lock()
	for _, tr := range srv.trunks {
		if tr.User == "09611111111" {
			tr.Active = 1
		}
	}
	srv.mu.Unlock()
	if got := srv.PickTrunkForUser("vip", assigned); got != nil {
		t.Fatalf("busy dedicated trunk without fallback should fail, got %v", got.User)
	}
	fb := assigned
	fb.AllowFallback = true
	if got := srv.PickTrunkForUser("vip", fb); got == nil || got.User != "09622222222" {
		t.Fatalf("fallback should use pool trunk, got %v", got)
	}

	// Missing assigned trunk: nil without fallback, pool with fallback.
	missing := GwUser{Enabled: true, AssignedTrunk: "09699999999"}
	srv.mu.Lock()
	srv.users["vip"] = missing
	srv.mu.Unlock()
	if got := srv.PickTrunkForUser("vip", missing); got != nil {
		t.Fatalf("missing assigned trunk without fallback should fail, got %v", got.User)
	}
	missing.AllowFallback = true
	if got := srv.PickTrunkForUser("vip", missing); got == nil {
		t.Fatal("missing assigned trunk with fallback should use pool")
	}
}

func TestDestPrefixRules(t *testing.T) {
	cases := []struct {
		user GwUser
		dest string
		want bool // blocked
	}{
		{GwUser{}, "+8801300000000", false},
		{GwUser{BlockedPrefixes: "013"}, "+8801300000000", true},
		{GwUser{BlockedPrefixes: "+88013, 017"}, "+8801300000000", true},
		{GwUser{BlockedPrefixes: "017"}, "+8801300000000", false},
		// Blocked wins even for free numbers.
		{GwUser{BlockedPrefixes: "096"}, "+8809639121121", true},
		{GwUser{AllowedPrefixes: "013,017"}, "+8801300000000", false},
		{GwUser{AllowedPrefixes: "017"}, "+8801300000000", true},
		{GwUser{AllowedPrefixes: "+88096"}, "+8809639121121", false},
		{GwUser{AllowedPrefixes: "16"}, "+16247", false},
		{GwUser{BlockedPrefixes: "16"}, "+16247", true},
	}
	for i, c := range cases {
		if got := destBlocked(c.user, c.dest); got != c.want {
			t.Fatalf("case %d: destBlocked(%+v, %s) = %v, want %v", i, c.user, c.dest, got, c.want)
		}
	}
}

func TestTrunkMembersGroup(t *testing.T) {
	users := map[string]GwUser{
		"bob": {Enabled: true, AssignedTrunk: "09649000002"},
		"999":   {Enabled: true, AssignedTrunk: "09649000002"},
		"alice1": {Enabled: true, AssignedTrunk: " 09649000002 "},
		"pool":  {Enabled: true},
	}
	got := trunkMembers(users, "09649000002")
	want := []string{"999", "alice1", "bob"}
	if len(got) != len(want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("members = %v, want %v", got, want)
		}
	}
	if got := trunkMembers(users, ""); len(got) != 0 {
		t.Fatalf("shared pool must have no members, got %v", got)
	}
	if got := trunkMembers(users, "09649000003"); len(got) != 0 {
		t.Fatalf("unassigned trunk members = %v, want empty", got)
	}
}
