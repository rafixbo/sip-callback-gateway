package main

import (
	"encoding/binary"
	"math/rand"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- G.711 u-law ----------

func pcm16ToUlaw(pcm []int16) []byte {
	out := make([]byte, len(pcm))
	for i, s := range pcm {
		v := int(s)
		sign := 0
		if v < 0 {
			sign = 0x80
			v = -v
		}
		if v > 32635 {
			v = 32635
		}
		v += 0x84
		exp := 7
		for mask := 0x4000; exp > 0 && v&mask == 0; mask >>= 1 {
			exp--
		}
		mant := (v >> (exp + 3)) & 0x0F
		out[i] = byte(^uint8(sign | (exp << 4) | mant))
	}
	return out
}

// ---------- WAV prompt loading (8kHz mono 16-bit -> u-law frames) ----------

func LoadWavUlaw(path string) [][]byte {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 44 {
		return nil
	}
	// find "data" chunk
	off := 12
	var pcm []byte
	for off+8 <= len(data) {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		if id == "data" {
			end := off + 8 + size
			if end > len(data) {
				end = len(data)
			}
			pcm = data[off+8 : end]
			break
		}
		off += 8 + size
		if size%2 == 1 {
			off++
		}
	}
	if pcm == nil {
		return nil
	}
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	ulaw := pcm16ToUlaw(samples)
	var frames [][]byte
	for i := 0; i+160 <= len(ulaw); i += 160 {
		frames = append(frames, ulaw[i:i+160])
	}
	return frames
}

// ---------- RTP session (one leg) ----------

type RTPSession struct {
	conn      *net.UDPConn
	remote    *net.UDPAddr
	ssrc      uint32
	seq       uint16
	ts        uint32
	Port      int
	running   atomic.Bool
	OnDigit   func(string)
	OnAudio   func([]byte)
	OnRaw     func([]byte) // DTMF (pt101) raw relay
	RxPackets atomic.Int64
	LastRx    atomic.Int64 // unix seconds
	TxPackets atomic.Int64
	mu        sync.Mutex
	lastEvent string
	shared    bool
	sendTo    *net.UDPAddr // media proxy override (trunk RTP via router)
	latched   bool
	srv       *Server
}

func NewRTPSession(port int, remoteIP string, remotePort int) (*RTPSession, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
	if err != nil {
		return nil, err
	}
	r := &RTPSession{
		conn:   conn,
		remote: &net.UDPAddr{IP: net.ParseIP(remoteIP), Port: remotePort},
		ssrc:   rand.Uint32(),
		seq:    uint16(rand.Intn(65000)),
		ts:     rand.Uint32(),
		Port:   port,
	}
	return r, nil
}

func (r *RTPSession) packet(payload []byte, pt byte) []byte {
	r.mu.Lock()
	r.seq++
	seq, ts := r.seq, r.ts
	r.mu.Unlock()
	hdr := make([]byte, 12)
	hdr[0] = 0x80
	hdr[1] = pt
	binary.BigEndian.PutUint16(hdr[2:], seq)
	binary.BigEndian.PutUint32(hdr[4:], ts)
	binary.BigEndian.PutUint32(hdr[8:], r.ssrc)
	return append(hdr, payload...)
}

func (r *RTPSession) SendAudioFrame(ulaw160 []byte) {
	if r.conn == nil {
		return
	}
	dest := r.remote
	if r.sendTo != nil {
		dest = r.sendTo
	}
	r.conn.WriteToUDP(r.packet(ulaw160, 0), dest)
	r.TxPackets.Add(1)
	r.mu.Lock()
	r.ts += 160
	r.mu.Unlock()
}

func (r *RTPSession) SendRaw(pkt []byte) {
	if r.conn == nil {
		return
	}
	dest := r.remote
	if r.sendTo != nil {
		dest = r.sendTo
	}
	r.TxPackets.Add(1)
	r.conn.WriteToUDP(pkt, dest)
}

func (r *RTPSession) PlayWav(frames [][]byte, stop <-chan struct{}) {
	for _, fr := range frames {
		select {
		case <-stop:
			return
		default:
		}
		if !r.running.Load() {
			return
		}
		frame := fr
		if len(frame) < 160 {
			padded := make([]byte, 160)
			for i := range padded {
				padded[i] = 0x7f
			}
			copy(padded, frame)
			frame = padded
		}
		r.SendAudioFrame(frame)
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *RTPSession) handlePacket(data []byte) {
	if len(data) < 12 {
		return
	}
	r.LastRx.Store(time.Now().Unix())
	pt := data[1] & 0x7F
	payload := data[12:]
	switch pt {
	case 101: // RFC2833 DTMF
		if r.OnRaw != nil {
			r.OnRaw(append([]byte{}, data...))
		}
		if len(payload) >= 4 {
			ev := payload[0]
			end := payload[1]&0x80 != 0
			digits := "0123456789*#"
			if int(ev) < len(digits) && end {
				key := string(digits[ev]) + string(payload[2:4])
				r.mu.Lock()
				dup := r.lastEvent == key
				r.lastEvent = key
				r.mu.Unlock()
				if !dup && r.OnDigit != nil {
					r.OnDigit(string(digits[ev]))
				}
			}
		}
	case 0:
		r.RxPackets.Add(1)
		if r.OnRaw != nil {
			// Raw relay: keeping original seq/ts lets the receiver jitter
			r.OnRaw(append([]byte{}, data...))
		} else if r.OnAudio != nil {
			r.OnAudio(payload)
		}
	}
}

func randUint32() uint32 { return rand.Uint32() }
func randUint16() uint16 { return uint16(rand.Intn(65000)) }

func (r *RTPSession) Start() {
	r.LastRx.Store(time.Now().Unix())
	r.running.Store(true)
	if r.shared && r.srv != nil {
		r.srv.rtpMu.Lock()
		r.srv.rtpSessions = append(r.srv.rtpSessions, r)
		r.srv.rtpMu.Unlock()
		return
	}
	go func() {
		buf := make([]byte, 2048)
		for r.running.Load() {
			r.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, src, err := r.conn.ReadFromUDP(buf)
			if err != nil {
				continue
			}
			if src != nil {
				r.mu.Lock()
				r.remote = src
				r.mu.Unlock()
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			r.handlePacket(pkt)
		}
	}()
}

func (r *RTPSession) Stop() {
	r.running.Store(false)
	if r.shared && r.srv != nil {
		r.srv.rtpMu.Lock()
		out := r.srv.rtpSessions[:0]
		for _, x := range r.srv.rtpSessions {
			if x != r {
				out = append(out, x)
			}
		}
		r.srv.rtpSessions = out
		r.srv.rtpMu.Unlock()
		return
	}
	if r.conn != nil {
		r.conn.Close()
	}
}
