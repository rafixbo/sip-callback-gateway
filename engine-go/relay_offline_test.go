package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func countMethod(ct *captureTransport, method string) int {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	n := 0
	for _, p := range ct.sent {
		if ParseSip(p.data).Method == method {
			n++
		}
	}
	return n
}

func lastMethod(ct *captureTransport, method string) []byte {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	for i := len(ct.sent) - 1; i >= 0; i-- {
		if ParseSip(ct.sent[i].data).Method == method {
			return ct.sent[i].data
		}
	}
	return nil
}

// Router off: two unanswered REGISTER attempts mark the relay offline,
// REGISTER stops completely, a credential-free OPTIONS probe runs at
// most once a minute, and any probe response resumes REGISTER.
func TestRelayOfflineStopsRegisterAndProbesWithoutCredentials(t *testing.T) {
	srv, ct := testServer(t)
	srv.cfg.TrunkProxy = "127.0.0.1:15060"
	trunk := srv.trunks[0]
	trunk.Registered = true
	now := time.Now()

	srv.registerTick(now)
	if got := countMethod(ct, "REGISTER"); got != 1 {
		t.Fatalf("first tick should send 1 REGISTER, got %d", got)
	}
	// No response within the timeout: one retry.
	srv.registerTick(now.Add(registerResponseTimeout + time.Second))
	if got := countMethod(ct, "REGISTER"); got != 2 {
		t.Fatalf("after first timeout should retry REGISTER once, got %d", got)
	}
	if trunk.RelayOffline {
		t.Fatal("relay must not be offline after only one miss")
	}
	// Second attempt also unanswered: offline, REGISTER stops.
	offlineAt := now.Add(2*registerResponseTimeout + 2*time.Second)
	srv.registerTick(offlineAt)
	if !trunk.RelayOffline {
		t.Fatal("relay should be offline after 2 unanswered REGISTER attempts")
	}
	if trunk.Registered {
		t.Fatal("offline trunk must not report registered")
	}
	ct.clear()
	srv.registerTick(offlineAt.Add(30 * time.Second))
	if len(ct.sent) != 0 {
		t.Fatalf("offline relay must get no traffic before probe is due, got %d packets", len(ct.sent))
	}
	if srv.Register(trunk, "") {
		t.Fatal("Register must refuse while relay is offline")
	}
	if len(ct.sent) != 0 {
		t.Fatal("Register sent traffic while relay offline")
	}

	// Probe due after 60s: plain OPTIONS, no credentials anywhere.
	srv.registerTick(offlineAt.Add(relayProbeInterval + time.Second))
	probe := lastMethod(ct, "OPTIONS")
	if probe == nil {
		t.Fatal("expected OPTIONS probe after 60s offline")
	}
	if got := countMethod(ct, "REGISTER"); got != 0 {
		t.Fatalf("probe must not be a REGISTER, saw %d REGISTER", got)
	}
	probeText := string(probe)
	for _, banned := range []string{trunk.User, trunk.Pass, "Authorization"} {
		if strings.Contains(probeText, banned) {
			t.Fatalf("probe must carry no credentials, found %q in:\n%s", banned, probeText)
		}
	}
	if !strings.Contains(probeText, "sip:probe@") {
		t.Fatalf("probe should use generic probe identity:\n%s", probeText)
	}
	// Next probe is at most once a minute.
	ct.clear()
	srv.registerTick(offlineAt.Add(relayProbeInterval + 30*time.Second))
	if len(ct.sent) != 0 {
		t.Fatal("probe sent more often than once a minute")
	}

	// Any SIP response to the probe resumes REGISTER immediately.
	probeMsg := ParseSip(probe)
	resp := ParseSip([]byte(fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=x\r\n"+
			"From: <sip:probe@127.0.0.1>;tag=p1\r\nTo: <sip:probe@127.0.0.1>;tag=p2\r\n"+
			"Call-ID: %s\r\nCSeq: %s OPTIONS\r\nContent-Length: 0\r\n\r\n",
		probeMsg.Get("call-id"), strings.Fields(probeMsg.Get("cseq"))[0])))
	srv.handleResponse(resp, provAddr)
	if trunk.RelayOffline {
		t.Fatal("probe response should clear relay offline")
	}
	if got := countMethod(ct, "REGISTER"); got != 1 {
		t.Fatalf("probe response should resume REGISTER immediately, got %d", got)
	}
}

// Direct trunks (no TRUNK_PROXY) keep the original refresh behaviour:
// no offline marking, no probing.
func TestDirectTrunkNeverMarkedRelayOffline(t *testing.T) {
	srv, ct := testServer(t)
	trunk := srv.trunks[0]
	now := time.Now()
	srv.registerTick(now)
	srv.registerTick(now.Add(3 * registerResponseTimeout))
	if trunk.RelayOffline {
		t.Fatal("direct trunk must never be marked relay offline")
	}
	if got := countMethod(ct, "OPTIONS"); got != 0 {
		t.Fatal("direct trunk must not be probed")
	}
}

// Gateway user gets 503 Service Unavailable while the relay is offline,
// and no INVITE is sent toward the trunk.
func TestGateway503WhenRelayOffline(t *testing.T) {
	srv, ct := testServer(t)
	srv.cfg.TrunkProxy = "127.0.0.1:15060"
	srv.trunks[0].RelayOffline = true
	prov, usr := gwInvite(srv, ct, "off1", "01700000001")
	if len(prov) != 0 {
		t.Fatalf("no trunk INVITE may be sent while relay offline, got %d", len(prov))
	}
	if len(usr) == 0 || !strings.Contains(string(usr[len(usr)-1]), "503 Service Unavailable") {
		t.Fatalf("user should get 503 Service Unavailable, got %q", usr)
	}
}

// The 19 Dec leak: INVITE with no response (router off) kept its trunk
// slot forever. It must time out, release the slot, and fail the user
// with 503.
func TestInviteNoResponseTimeoutReleasesSlot(t *testing.T) {
	srv, ct := testServer(t)
	prov, _ := gwInvite(srv, ct, "leak1", "01700000001")
	if len(prov) != 1 {
		t.Fatal("expected trunk INVITE")
	}
	if srv.trunks[0].Active != 1 {
		t.Fatalf("slot should be taken, Active=%d", srv.trunks[0].Active)
	}
	ct.clear()
	srv.expireStaleInvites(time.Now().Add(inviteNoResponseTimeout + time.Second))
	if srv.trunks[0].Active != 0 {
		t.Fatalf("timed-out INVITE must release slot, Active=%d", srv.trunks[0].Active)
	}
	usr := ct.to(userAddr)
	if len(usr) == 0 || !strings.Contains(string(usr[len(usr)-1]), "503 Service Unavailable") {
		t.Fatalf("user should get 503 on INVITE timeout, got %q", usr)
	}
	if len(srv.pending) != 0 {
		t.Fatalf("pending should be empty after timeout, got %d", len(srv.pending))
	}
	if _, alive := srv.legs["leak1@phone"]; alive {
		t.Fatal("gateway user leg should be removed after timeout")
	}
}

// Reconciler heals a leaked Active count and respects the pending->leg
// transition grace window.
func TestReconcileTrunkActive(t *testing.T) {
	srv, _ := testServer(t)
	trunk := srv.trunks[0]
	now := time.Now()

	trunk.Active = 2 // leaked slots, no calls exist
	srv.reconcileTrunkActive(now)
	if trunk.Active != 0 {
		t.Fatalf("leaked Active should reconcile to 0, got %d", trunk.Active)
	}

	srv.pending["p1"] = &Pend{Type: "gateway-trunk", Trunk: trunk, Counted: true, CreatedAt: now}
	srv.legs["l1"] = &Leg{CallID: "l1", Kind: "gateway-trunk", Trunk: trunk, Counted: true}
	trunk.Active = 5
	srv.reconcileTrunkActive(now)
	if trunk.Active != 2 {
		t.Fatalf("Active should equal counted pending+leg = 2, got %d", trunk.Active)
	}

	trunk.Active = 3
	trunk.slotTransitionUntil = now.Add(10 * time.Second)
	srv.reconcileTrunkActive(now)
	if trunk.Active != 3 {
		t.Fatalf("reconciler must respect transition grace, got %d", trunk.Active)
	}
}

// Panel status exposes relay_offline per trunk.
func TestPanelStatusRelayOffline(t *testing.T) {
	srv, _ := testServer(t)
	srv.trunks[0].RelayOffline = true
	p := &panelServer{srv: srv}
	rec := httptest.NewRecorder()
	p.status(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if !strings.Contains(rec.Body.String(), `"relay_offline":true`) {
		t.Fatalf("status should expose relay_offline:true, got %s", rec.Body.String())
	}
}
