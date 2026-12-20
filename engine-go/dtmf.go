package main

import (
	"log"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// ---------- SIP INFO DTMF (application/dtmf-relay) ----------

var (
	infoSignalRe = regexp.MustCompile(`(?i)(?:signal|digit|dtmf)\s*=\s*([0-9*#A-Da-d])`)
	infoBareRe   = regexp.MustCompile(`^\s*([0-9*#])\s*$`)
)

// parseInfoDtmf extracts a digit from a SIP INFO body. Handles
// application/dtmf-relay ("Signal=1\r\nDuration=160"), dtmf bodies
// ("digit=1") and a bare digit body.
func parseInfoDtmf(body []byte) (string, bool) {
	text := string(body)
	if m := infoSignalRe.FindStringSubmatch(text); m != nil {
		return strings.ToUpper(m[1]), true
	}
	if m := infoBareRe.FindStringSubmatch(text); m != nil {
		return m[1], true
	}
	return "", false
}

// handleInfo answers SIP INFO with 200 and delivers any DTMF digit to
// the leg (IVR menu / callback collector). PortSIP may use INFO
// instead of RFC2833 telephone-event depending on its DTMF setting.
func (s *Server) handleInfo(msg *SipMessage, addr *net.UDPAddr) {
	digit, ok := parseInfoDtmf(msg.Body)
	log.Printf("SIP INFO from %s call-id=%s content-type=%s digit=%q parsed=%v",
		addr, msg.Get("call-id"), msg.Get("content-type"), digit, ok)
	s.mu.Lock()
	leg := s.legs[msg.Get("call-id")]
	s.mu.Unlock()
	if ok {
		if leg != nil && leg.DtmfSink != nil {
			leg.DtmfSink(digit, "sip-info")
		} else if leg != nil && leg.RTP != nil {
			leg.RTP.emitDigit(digit, "sip-info")
		} else {
			logDtmf(digit, "sip-info", "no-leg")
		}
	}
	s.transport.Send(BuildResponse(msg, 200, "OK", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
}

func logDtmf(digit, method, kind string) {
	log.Printf("DTMF digit=%s method=%s kind=%s", digit, method, kind)
}

// ---------- Inband DTMF detection (Goertzel) ----------

var (
	dtmfRows = []float64{697, 770, 852, 941}
	dtmfCols = []float64{1209, 1336, 1477, 1633}
	dtmfKeys = [4][4]string{
		{"1", "2", "3", "A"},
		{"4", "5", "6", "B"},
		{"7", "8", "9", "C"},
		{"*", "0", "#", "D"},
	}
)

// inbandDtmf detects DTMF tones in 8kHz PCM frames. A digit must be
// seen in 2 consecutive frames and is emitted once until a gap.
type inbandDtmf struct {
	candidate string
	count     int
	latched   string
}

func goertzelPower(samples []float64, freq float64) float64 {
	n := float64(len(samples))
	k := math.Round(n * freq / 8000)
	w := 2 * math.Pi * k / n
	coeff := 2 * math.Cos(w)
	var s0, s1, s2 float64
	for _, x := range samples {
		s0 = x + coeff*s1 - s2
		s2, s1 = s1, s0
	}
	return s1*s1 + s2*s2 - coeff*s1*s2
}

// detectFrame returns the digit in one PCM frame, or "".
func detectFrame(pcm []int16) string {
	if len(pcm) < 80 {
		return ""
	}
	samples := make([]float64, len(pcm))
	var energy float64
	for i, v := range pcm {
		samples[i] = float64(v)
		energy += float64(v) * float64(v)
	}
	energy /= float64(len(pcm))
	if energy < 200*200 { // too quiet for a keypad tone
		return ""
	}
	best := func(freqs []float64) (int, float64, float64) {
		bi, bp, second := -1, 0.0, 0.0
		for i, f := range freqs {
			p := goertzelPower(samples, f)
			if p > bp {
				second, bp, bi = bp, p, i
			} else if p > second {
				second = p
			}
		}
		return bi, bp, second
	}
	ri, rp, rSecond := best(dtmfRows)
	ci, cp, cSecond := best(dtmfCols)
	if ri < 0 || ci < 0 {
		return ""
	}
	// Each tone must dominate its group and carry a real share of the
	// frame energy (rejects speech formants).
	n := float64(len(pcm))
	if rp < 4*rSecond || cp < 4*cSecond {
		return ""
	}
	if rp < 0.15*energy*n*n/4 || cp < 0.15*energy*n*n/4 {
		return ""
	}
	// Twist: row/column levels within ~8 dB.
	ratio := rp / cp
	if ratio < 0.15 || ratio > 6.5 {
		return ""
	}
	return dtmfKeys[ri][ci]
}

// feed consumes one PCM frame; returns a digit once per key press.
func (d *inbandDtmf) feed(pcm []int16) string {
	digit := detectFrame(pcm)
	if digit == "" {
		d.candidate, d.count, d.latched = "", 0, ""
		return ""
	}
	if digit == d.latched {
		return ""
	}
	if digit == d.candidate {
		d.count++
	} else {
		d.candidate, d.count = digit, 1
	}
	if d.count >= 2 {
		d.latched = digit
		d.candidate, d.count = "", 0
		return digit
	}
	return ""
}

// ---------- G.711 decode ----------

func ulawToPcm16(data []byte) []int16 {
	out := make([]int16, len(data))
	for i, b := range data {
		v := int(^b)
		sign := v & 0x80
		exp := (v >> 4) & 0x07
		mant := v & 0x0F
		sample := ((mant << 3) + 0x84) << exp
		sample -= 0x84
		if sign != 0 {
			sample = -sample
		}
		out[i] = int16(sample)
	}
	return out
}

func alawToPcm16(data []byte) []int16 {
	out := make([]int16, len(data))
	for i, b := range data {
		v := int(b ^ 0x55)
		t := (v & 0x0F) << 4
		switch seg := (v & 0x70) >> 4; seg {
		case 0:
			t += 8
		case 1:
			t += 0x108
		default:
			t = (t + 0x108) << (seg - 1)
		}
		if v&0x80 == 0 {
			t = -t
		}
		out[i] = int16(t)
	}
	return out
}

// sdpTelephoneEventPt returns the payload type the peer offered for
// telephone-event, defaulting to 101.
func sdpTelephoneEventPt(body []byte) int {
	re := regexp.MustCompile(`(?m)^a=rtpmap:(\d+)\s+telephone-event/`)
	if m := re.FindSubmatch(body); m != nil {
		if pt, err := strconv.Atoi(string(m[1])); err == nil && pt >= 96 && pt <= 127 {
			return pt
		}
	}
	return 101
}
