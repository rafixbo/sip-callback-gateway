package main

import (
	"log"
	"strings"
	"testing"
	"time"
)

func TestPanelLogRingCapturesRegister(t *testing.T) {
	installLogCapture("")
	log.Printf("REGISTER attempt: test@example-provider")
	lines := panelLogRing.Lines()
	found := false
	for _, l := range lines {
		if strings.Contains(l, "REGISTER attempt: test@") {
			found = true
		}
	}
	if !found {
		t.Fatal("panel log ring missing REGISTER line")
	}
}

func TestRegisterFailureSetsError(t *testing.T) {
	s := NewServer(Config{LocalPort: 5060, SipPort: 5060})
	trunk := &Trunk{ID: "t1", Host: "sip.provider.test", Port: 5060, User: "1001", Enabled: true, RegCallID: "reg1"}
	s.trunks = []*Trunk{trunk}
	msg := ParseSip([]byte("SIP/2.0 403 Forbidden\r\nVia: SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bK1\r\nFrom: <sip:1001@sip.provider.test>;tag=a\r\nTo: <sip:1001@sip.provider.test>;tag=b\r\nCall-ID: reg1\r\nCSeq: 1 REGISTER\r\nContent-Length: 0\r\n\r\n"))
	s.handleRegisterResponse(msg, trunk)
	if trunk.Registered || !strings.Contains(trunk.LastRegError, "403") || trunk.nextRegisterAt.Before(time.Now()) {
		t.Fatalf("status not recorded: %+v", trunk)
	}
}

func TestHumanBalanceError502(t *testing.T) {
	err := humanBalanceError("login", 502, "cannot reach provider API")
	if !strings.Contains(err.Error(), "API base") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("unclear error: %v", err)
	}
}
