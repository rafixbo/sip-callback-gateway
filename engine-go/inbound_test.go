package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNormalizeDIDAndAssignedLookup(t *testing.T) {
	for in, want := range map[string]string{
		"09649000002":    "09649000002",
		"+8809649000002": "09649000002",
		"8809649000002":  "09649000002",
		"+8801700000001": "01700000001",
		"":               "",
	} {
		if got := normalizeDID(in); got != want {
			t.Errorf("normalizeDID(%q) = %q, want %q", in, got, want)
		}
	}
	users := map[string]GwUser{
		"bob": {Enabled: true, AssignedTrunk: "09649000002"},
		"user1": {Enabled: true, AssignedTrunk: "09649000002"},
		"pool":  {Enabled: true},
		"off":   {Enabled: false, AssignedTrunk: "09649000003"},
	}
	members := assignedUsersForDID(users, "+8809649000002")
	if len(members) != 2 || members[0].name != "bob" || members[1].name != "user1" {
		t.Fatalf("dedicated group lookup failed: %+v", members)
	}
	if got := assignedUsersForDID(users, "09649000003"); len(got) != 0 {
		t.Fatal("disabled user's trunk must not route inbound")
	}
	if got := assignedUsersForDID(users, "09639000000"); len(got) != 0 {
		t.Fatal("shared DID must not match an assigned group")
	}
}

// inboundServer: user1 is in the group assigned trunk 09649000002.
func inboundServer(t *testing.T, registered bool) (*Server, *captureTransport) {
	srv, ct := testServer(t)
	users := fmt.Sprintf(`{"realm":"sip-gateway","users":{"user1":{"ha1":"%s","enabled":true,"assigned_trunk":"09649000002","used_seconds":120}}}`,
		md5hex("user1:sip-gateway:secret123"))
	os.WriteFile(srv.cfg.UsersFile, []byte(users), 0600)
	srv.usersMtime = time.Time{}
	srv.cfg.CallbackDelay = 3600
	if registered {
		srv.bindings["user1"] = userAddr
	}
	return srv, ct
}

func inboundInvite(callID, did string) *SipMessage {
	sdp := SdpOffer("127.0.0.1", 30000)
	return ParseSip([]byte(fmt.Sprintf(
		"INVITE sip:%s@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15060;branch=z9hG4bK%s\r\n"+
			"From: <sip:01700000001@127.0.0.1>;tag=caller%s\r\nTo: <sip:%s@127.0.0.1>\r\n"+
			"Call-ID: %s@provider\r\nCSeq: 1 INVITE\r\nContact: <sip:01700000001@127.0.0.1:5060>\r\n"+
			"Content-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
		did, callID, callID, did, callID, len(sdp), sdp)))
}

func TestInboundDedicatedBridgeAndHangup(t *testing.T) {
	srv, ct := inboundServer(t, true)
	srv.handleInvite(inboundInvite("in1", "+8809649000002"), provAddr)
	prov, usr := ct.to(provAddr), ct.to(userAddr)
	if len(prov) != 2 || !strings.Contains(string(prov[0]), "100 Trying") ||
		!strings.Contains(string(prov[1]), "180 Ringing") {
		t.Fatalf("SIP provider should get 100+180, got %d packets", len(prov))
	}
	if len(usr) != 1 || ParseSip(usr[0]).Method != "INVITE" ||
		!strings.Contains(string(usr[0]), "From: <sip:01700000001@") {
		t.Fatalf("user should get INVITE with caller ID, got %v", usr)
	}
	userInv := ParseSip(usr[0])
	userCallID := userInv.Get("call-id")
	cseq := strings.Fields(userInv.Get("cseq"))[0]

	// phone answers with a CGNAT SDP address
	ct.clear()
	userSdp := SdpOffer("100.98.41.245", 40000)
	ok200 := ParseSip(append([]byte(fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 198.51.100.20:15061;branch=x\r\n"+
			"From: <sip:01700000001@198.51.100.20>;tag=%s\r\nTo: <sip:user1@sip-gateway>;tag=phone1\r\n"+
			"Call-ID: %s\r\nCSeq: %s INVITE\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n",
		userInv.Tag("from"), userCallID, cseq, len(userSdp))), userSdp...))
	srv.handleResponse(ok200, userAddr)
	prov, usr = ct.to(provAddr), ct.to(userAddr)
	if len(usr) != 1 || ParseSip(usr[0]).Method != "ACK" {
		t.Fatal("phone should get ACK")
	}
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "200 OK") ||
		!strings.Contains(string(prov[0]), "Contact: <sip:09649000002@") {
		t.Fatalf("SIP provider should get 200 with DID contact, got %v", prov)
	}
	trunkLeg, userLeg := srv.legs["in1@provider"], srv.legs[userCallID]
	if trunkLeg == nil || userLeg == nil || trunkLeg.Peer != userLeg || !userLeg.Answered {
		t.Fatal("inbound legs not bridged")
	}
	if userLeg.UserRemoteIP != userAddr.IP.String() {
		t.Fatalf("CGNAT SDP not corrected: %s", userLeg.UserRemoteIP)
	}
	if srv.trunks[0].Active != 1 {
		t.Fatalf("trunk channel not reserved: %d", srv.trunks[0].Active)
	}

	// caller hangs up -> BYE to phone, CDR inbound, zero minutes deducted
	ct.clear()
	bye := ParseSip([]byte(fmt.Sprintf(
		"BYE sip:09649000002@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15060;branch=z9hG4bKbye1\r\n"+
			"From: <sip:01700000001@127.0.0.1>;tag=callerin1\r\nTo: <sip:09649000002@127.0.0.1>;tag=%s\r\n"+
			"Call-ID: in1@provider\r\nCSeq: 2 BYE\r\nContent-Length: 0\r\n\r\n", trunkLeg.LocalTag)))
	srv.handleBye(bye, provAddr)
	usr = ct.to(userAddr)
	if len(usr) != 1 || ParseSip(usr[0]).Method != "BYE" {
		t.Fatalf("phone should get BYE, got %v", usr)
	}
	if len(srv.cdr) != 1 || srv.cdr[0]["user"] != "user1" ||
		srv.cdr[0]["dest"] != "01700000001" || srv.cdr[0]["trunk"] != "09649000002" ||
		srv.cdr[0]["direction"] != "inbound" {
		t.Fatalf("CDR wrong: %v", srv.cdr)
	}
	if got := srv.LoadUsers()["user1"].UsedSeconds; got != 120 {
		t.Fatalf("inbound deducted minutes: used=%d want 120", got)
	}
	if srv.trunks[0].Active != 0 {
		t.Fatal("trunk channel not released")
	}
}

func TestInboundOfflineAndSharedDID(t *testing.T) {
	srv, ct := inboundServer(t, false)
	srv.handleInvite(inboundInvite("in2", "09649000002"), provAddr)
	prov := ct.to(provAddr)
	if len(prov) != 2 || !strings.Contains(string(prov[1]), "486 Busy Here") {
		t.Fatalf("offline assigned user should get 486, got %v", prov)
	}
	if len(ct.to(userAddr)) != 0 {
		t.Fatal("offline user must not be invited")
	}

	// shared DID keeps callback flow (486 reject, no user INVITE)
	ct.clear()
	srv.bindings["user1"] = userAddr
	srv.handleInvite(inboundInvite("in3", "09639000000"), provAddr)
	prov = ct.to(provAddr)
	if len(prov) != 2 || !strings.Contains(string(prov[1]), "486 Busy Here") {
		t.Fatalf("shared DID should callback-reject 486, got %v", prov)
	}
	if len(ct.to(userAddr)) != 0 {
		t.Fatal("shared DID must not ring a user")
	}
}

func TestInboundRejectCancelTimeout(t *testing.T) {
	// user rejects 486 -> relayed to SIP provider, legs cleaned, channel freed
	srv, ct := inboundServer(t, true)
	srv.handleInvite(inboundInvite("in4", "09649000002"), provAddr)
	userInv := ParseSip(ct.to(userAddr)[0])
	ct.clear()
	rej := ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 486 Busy Here\r\nVia: SIP/2.0/UDP 198.51.100.20:15061;branch=x\r\n"+
			"From: <sip:01700000001@198.51.100.20>;tag=%s\r\nTo: <sip:user1@sip-gateway>;tag=phone1\r\n"+
			"Call-ID: %s\r\nCSeq: %s INVITE\r\nContent-Length: 0\r\n\r\n",
		userInv.Tag("from"), userInv.Get("call-id"), strings.Fields(userInv.Get("cseq"))[0])))
	srv.handleResponse(rej, userAddr)
	prov := ct.to(provAddr)
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "486 Busy Here") {
		t.Fatalf("reject should relay 486 to SIP provider, got %v", prov)
	}
	if len(srv.legs) != 0 || srv.trunks[0].Active != 0 {
		t.Fatal("legs/channel not cleaned after reject")
	}

	// caller CANCEL while ringing -> CANCEL to phone, 487 to SIP provider
	srv, ct = inboundServer(t, true)
	srv.handleInvite(inboundInvite("in5", "09649000002"), provAddr)
	ct.clear()
	cancel := ParseSip([]byte(
		"CANCEL sip:09649000002@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15060;branch=z9hG4bKin5\r\n" +
			"From: <sip:01700000001@127.0.0.1>;tag=callerin5\r\nTo: <sip:09649000002@127.0.0.1>\r\n" +
			"Call-ID: in5@provider\r\nCSeq: 1 CANCEL\r\nContent-Length: 0\r\n\r\n"))
	srv.handleCancel(cancel, provAddr)
	usr, prov := ct.to(userAddr), ct.to(provAddr)
	if len(usr) != 1 || ParseSip(usr[0]).Method != "CANCEL" {
		t.Fatalf("phone should get CANCEL, got %v", usr)
	}
	found487 := false
	for _, p := range prov {
		if strings.Contains(string(p), "487 Request Terminated") {
			found487 = true
		}
	}
	if !found487 || srv.trunks[0].Active != 0 {
		t.Fatal("cancel cleanup failed")
	}
	for _, leg := range srv.legs {
		if leg.Kind == "gateway-user" || leg.Kind == "inbound-trunk" {
			t.Fatal("cancel left an active leg behind")
		}
	}

	// no answer -> 480 to SIP provider, CANCEL to phone
	old := inboundRingTimeout
	inboundRingTimeout = 150 * time.Millisecond
	defer func() { inboundRingTimeout = old }()
	srv, ct = inboundServer(t, true)
	srv.handleInvite(inboundInvite("in6", "09649000002"), provAddr)
	for i := 0; i < 60; i++ {
		srv.mu.Lock()
		done := srv.trunks[0].Active == 0
		for _, leg := range srv.legs {
			if leg.Kind == "gateway-user" || leg.Kind == "inbound-trunk" {
				done = false
			}
		}
		srv.mu.Unlock()
		if done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	prov, usr = ct.to(provAddr), ct.to(userAddr)
	found480, foundCancel := false, false
	for _, p := range prov {
		if strings.Contains(string(p), "480 Temporarily Unavailable") {
			found480 = true
		}
	}
	for _, p := range usr {
		if ParseSip(p).Method == "CANCEL" {
			foundCancel = true
		}
	}
	srv.mu.Lock()
	legsLeft := 0
	for _, leg := range srv.legs {
		if leg.Kind == "gateway-user" || leg.Kind == "inbound-trunk" {
			legsLeft++
		}
	}
	active := srv.trunks[0].Active
	srv.mu.Unlock()
	if !found480 || !foundCancel || legsLeft != 0 || active != 0 {
		t.Fatalf("timeout handling failed: 480=%v cancel=%v legs=%d", found480, foundCancel, legsLeft)
	}
}

var user2Addr = &net.UDPAddr{IP: net.ParseIP("10.0.0.6"), Port: 5060}

// inboundGroupServer: user1 + bob share dedicated trunk 09649000002.
func inboundGroupServer(t *testing.T) (*Server, *captureTransport) {
	srv, ct := testServer(t)
	users := fmt.Sprintf(`{"realm":"sip-gateway","users":{`+
		`"user1":{"ha1":"%s","enabled":true,"assigned_trunk":"09649000002"},`+
		`"bob":{"ha1":"%s","enabled":true,"assigned_trunk":"09649000002"}}}`,
		md5hex("user1:sip-gateway:secret123"), md5hex("bob:sip-gateway:secret123"))
	os.WriteFile(srv.cfg.UsersFile, []byte(users), 0600)
	srv.usersMtime = time.Time{}
	srv.cfg.CallbackDelay = 3600
	srv.bindings["user1"] = userAddr
	srv.bindings["bob"] = user2Addr
	return srv, ct
}

func inboundAnswer(inv *SipMessage, user string) *SipMessage {
	sdp := SdpOffer("10.0.0.9", 40000)
	return ParseSip(append([]byte(fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 198.51.100.20:15061;branch=x\r\n"+
			"From: <sip:01700000001@198.51.100.20>;tag=%s\r\nTo: <sip:%s@sip-gateway>;tag=phone-%s\r\n"+
			"Call-ID: %s\r\nCSeq: %s INVITE\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n",
		inv.Tag("from"), user, user, inv.Get("call-id"),
		strings.Fields(inv.Get("cseq"))[0], len(sdp))), sdp...))
}

func inboundReject(inv *SipMessage, user string) *SipMessage {
	return ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 486 Busy Here\r\nVia: SIP/2.0/UDP 198.51.100.20:15061;branch=x\r\n"+
			"From: <sip:01700000001@198.51.100.20>;tag=%s\r\nTo: <sip:%s@sip-gateway>;tag=phone-%s\r\n"+
			"Call-ID: %s\r\nCSeq: %s INVITE\r\nContent-Length: 0\r\n\r\n",
		inv.Tag("from"), user, user, inv.Get("call-id"),
		strings.Fields(inv.Get("cseq"))[0])))
}

func TestInboundRingGroupFirstAnswerWins(t *testing.T) {
	srv, ct := inboundGroupServer(t)
	srv.handleInvite(inboundInvite("grp1", "09649000002"), provAddr)
	inv1, inv2 := ct.to(userAddr), ct.to(user2Addr)
	if len(inv1) != 1 || ParseSip(inv1[0]).Method != "INVITE" {
		t.Fatalf("user1 should ring, got %v", inv1)
	}
	if len(inv2) != 1 || ParseSip(inv2[0]).Method != "INVITE" {
		t.Fatalf("bob should ring simultaneously, got %v", inv2)
	}
	// bob answers first: user1 gets CANCEL, SIP provider gets 200.
	ct.clear()
	srv.handleResponse(inboundAnswer(ParseSip(inv2[0]), "bob"), user2Addr)
	loser := ct.to(userAddr)
	if len(loser) != 1 || ParseSip(loser[0]).Method != "CANCEL" {
		t.Fatalf("losing member should get CANCEL, got %v", loser)
	}
	prov := ct.to(provAddr)
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "200 OK") {
		t.Fatalf("SIP provider should get 200, got %v", prov)
	}
	trunkLeg := srv.legs["grp1@provider"]
	if trunkLeg == nil || trunkLeg.Peer == nil || trunkLeg.Peer.RemoteUser != "bob" || !trunkLeg.Answered {
		t.Fatal("winner not bridged")
	}
	if srv.trunks[0].Active != 1 {
		t.Fatalf("trunk channel should be reserved once, got %d", srv.trunks[0].Active)
	}
}

func TestInboundRingGroupRejectThenAnswerAndAllReject(t *testing.T) {
	// One member rejects: call keeps ringing, other member can answer.
	srv, ct := inboundGroupServer(t)
	srv.handleInvite(inboundInvite("grp2", "09649000002"), provAddr)
	inv1, inv2 := ParseSip(ct.to(userAddr)[0]), ParseSip(ct.to(user2Addr)[0])
	ct.clear()
	srv.handleResponse(inboundReject(inv1, "user1"), userAddr)
	if prov := ct.to(provAddr); len(prov) != 0 {
		t.Fatalf("one reject must not reject the caller, got %v", prov)
	}
	srv.handleResponse(inboundAnswer(inv2, "bob"), user2Addr)
	prov := ct.to(provAddr)
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "200 OK") {
		t.Fatalf("remaining member should answer, got %v", prov)
	}

	// All members reject: caller gets 486, channel freed.
	srv, ct = inboundGroupServer(t)
	srv.handleInvite(inboundInvite("grp3", "09649000002"), provAddr)
	inv1, inv2 = ParseSip(ct.to(userAddr)[0]), ParseSip(ct.to(user2Addr)[0])
	ct.clear()
	srv.handleResponse(inboundReject(inv1, "user1"), userAddr)
	if prov := ct.to(provAddr); len(prov) != 0 {
		t.Fatalf("caller rejected too early: %v", prov)
	}
	srv.handleResponse(inboundReject(inv2, "bob"), user2Addr)
	prov = ct.to(provAddr)
	if len(prov) != 1 || !strings.Contains(string(prov[0]), "486 Busy Here") {
		t.Fatalf("all reject should relay 486, got %v", prov)
	}
	if srv.trunks[0].Active != 0 || len(srv.legs) != 0 {
		t.Fatal("legs/channel not cleaned after all reject")
	}
}

func TestInboundRingGroupOfflineMemberSkipped(t *testing.T) {
	srv, ct := inboundGroupServer(t)
	delete(srv.bindings, "user1") // offline member skipped, bob rings
	srv.handleInvite(inboundInvite("grp4", "09649000002"), provAddr)
	if got := ct.to(userAddr); len(got) != 0 {
		t.Fatalf("offline member must not ring, got %v", got)
	}
	if got := ct.to(user2Addr); len(got) != 1 || ParseSip(got[0]).Method != "INVITE" {
		t.Fatalf("online member should ring, got %v", got)
	}
}
