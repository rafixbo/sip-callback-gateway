package main

import (
	"strings"
	"testing"
)

func TestProxyAuthorizationHeaderName(t *testing.T) {
	req := Build("INVITE", "sip:1@h", BuildOpts{LocalIP: "1.2.3.4", LocalPort: 5060,
		FromUser: "u", FromHost: "h", ToUser: "1", ToHost: "h", CallID: "c", CSeq: 2,
		Branch: NewBranch(), AuthHeader: "Digest x", AuthName: "Proxy-Authorization"})
	if !strings.Contains(string(req), "Proxy-Authorization: Digest x") {
		t.Fatal("407 resend must use Proxy-Authorization")
	}
}

func TestSdpOfferCodecs(t *testing.T) {
	sdp := string(SdpOffer("1.2.3.4", 5060))
	if !strings.Contains(sdp, "RTP/AVP 0 8 101") || !strings.Contains(sdp, "a=rtpmap:8 PCMA/8000") {
		t.Fatal("SDP offer must include PCMU, PCMA, telephone-event")
	}
}
