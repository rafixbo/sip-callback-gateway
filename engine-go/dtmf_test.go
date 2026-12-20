package main

import (
	"math"
	"net"
	"strings"
	"testing"
)

func TestParseInfoDtmf(t *testing.T) {
	cases := map[string]string{
		"Signal=1\r\nDuration=160\r\n": "1",
		"signal=#":                     "#",
		"digit=5":                      "5",
		"DTMF=0":                       "0",
		" 7 ":                          "7",
	}
	for body, want := range cases {
		got, ok := parseInfoDtmf([]byte(body))
		if !ok || got != want {
			t.Errorf("parseInfoDtmf(%q) = %q,%v want %q", body, got, ok, want)
		}
	}
	if _, ok := parseInfoDtmf([]byte("hello")); ok {
		t.Error("non-DTMF body must not parse")
	}
}

func toneFrame(row, col float64, amp float64) []int16 {
	pcm := make([]int16, 160)
	for i := range pcm {
		t := float64(i) / 8000
		pcm[i] = int16(amp*math.Sin(2*math.Pi*row*t) + amp*math.Sin(2*math.Pi*col*t))
	}
	return pcm
}

func TestInbandDtmfDetection(t *testing.T) {
	keys := map[string][2]float64{
		"1": {697, 1209}, "2": {697, 1336}, "5": {770, 1336},
		"9": {852, 1477}, "0": {941, 1336}, "#": {941, 1477}, "*": {941, 1209},
	}
	for digit, f := range keys {
		var d inbandDtmf
		var got []string
		// 100ms tone through u-law encode/decode, then silence, then again.
		ulaw := pcm16ToUlaw(toneFrame(f[0], f[1], 6000))
		for i := 0; i < 5; i++ {
			if g := d.feed(ulawToPcm16(ulaw)); g != "" {
				got = append(got, g)
			}
		}
		d.feed(make([]int16, 160))
		for i := 0; i < 5; i++ {
			if g := d.feed(ulawToPcm16(ulaw)); g != "" {
				got = append(got, g)
			}
		}
		if len(got) != 2 || got[0] != digit || got[1] != digit {
			t.Errorf("digit %s: got %v", digit, got)
		}
	}
	// Silence and a single sine (speech-like) must not trigger.
	var d inbandDtmf
	for i := 0; i < 5; i++ {
		if g := d.feed(make([]int16, 160)); g != "" {
			t.Errorf("silence triggered %q", g)
		}
		if g := d.feed(toneFrame(440, 440, 6000)); g != "" {
			t.Errorf("single tone triggered %q", g)
		}
	}
}

func TestSdpTelephoneEventPt(t *testing.T) {
	if pt := sdpTelephoneEventPt([]byte("a=rtpmap:96 telephone-event/8000\r\n")); pt != 96 {
		t.Errorf("pt = %d want 96", pt)
	}
	if pt := sdpTelephoneEventPt([]byte("m=audio 5000 RTP/AVP 0\r\n")); pt != 101 {
		t.Errorf("default pt = %d want 101", pt)
	}
	sdp := string(SdpOfferEvent("1.2.3.4", 5060, 96))
	if !strings.Contains(sdp, "m=audio 5060 RTP/AVP 0 8 96") ||
		!strings.Contains(sdp, "a=rtpmap:96 telephone-event/8000") ||
		!strings.Contains(sdp, "a=fmtp:96 0-16") {
		t.Errorf("SDP answer missing telephone-event 96:\n%s", sdp)
	}
}

// Regression: the shared-RTP RTCP guard used to drop every payload
// type >= 64, which silently ate all telephone-event (pt 101) DTMF
// before it reached the IVR menu. RTCP (192-223) still drops.
func TestRouteRTPTelephoneEventNotDroppedAsRTCP(t *testing.T) {
	s := NewServer(Config{SharedRTP: true})
	var got []string
	user := &RTPSession{remote: &net.UDPAddr{IP: net.ParseIP("198.51.100.21"), Port: 10100},
		shared: true, srv: s, Kind: "balance-user", EventPt: 101,
		OnDigit: func(d string) { got = append(got, d) }}
	s.rtpSessions = []*RTPSession{user}
	src := &net.UDPAddr{IP: net.ParseIP("198.51.100.21"), Port: 10100}
	event := func(marker bool, ts byte, end bool) []byte {
		pkt := make([]byte, 16)
		pkt[0] = 0x80
		pkt[1] = 101
		if marker {
			pkt[1] |= 0x80
		}
		pkt[7] = ts
		pkt[12] = 1 // digit "1"
		if end {
			pkt[13] = 0x80
		}
		return pkt
	}
	s.routeRTP(event(true, 7, false), src)  // first packet, marker set
	s.routeRTP(event(false, 7, false), src) // repeat, same timestamp
	s.routeRTP(event(false, 7, true), src)  // end packet, same press
	if len(got) != 1 || got[0] != "1" {
		t.Fatalf("telephone-event digit lost or duplicated: %v", got)
	}
	rtcp := make([]byte, 28)
	rtcp[0], rtcp[1] = 0x80, 200
	s.routeRTP(rtcp, src)
	if len(got) != 1 {
		t.Fatalf("RTCP produced a digit: %v", got)
	}
}
