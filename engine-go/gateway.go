package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- gateway users ----------

func (s *Server) LoadUsers() map[string]GwUser {
	st, err := os.Stat(s.cfg.UsersFile)
	if err == nil {
		s.mu.Lock()
		changed := !st.ModTime().Equal(s.usersMtime)
		if changed {
			s.usersMtime = st.ModTime()
		}
		s.mu.Unlock()
		if changed {
			if data, err := os.ReadFile(s.cfg.UsersFile); err == nil {
				var parsed struct {
					Users map[string]GwUser `json:"users"`
				}
				if json.Unmarshal(data, &parsed) == nil && parsed.Users != nil {
					s.mu.Lock()
					s.users = parsed.Users
					s.mu.Unlock()
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]GwUser, len(s.users))
	for k, v := range s.users {
		out[k] = v
	}
	return out
}

func (s *Server) authLocked(addr *net.UDPAddr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var fails []time.Time
	for _, t := range s.authFails[addr.IP.String()] {
		if now.Sub(t) < 5*time.Minute {
			fails = append(fails, t)
		}
	}
	s.authFails[addr.IP.String()] = fails
	return len(fails) >= 10
}

func (s *Server) authFailed(addr *net.UDPAddr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authFails[addr.IP.String()] = append(s.authFails[addr.IP.String()], time.Now())
}

// Nonces stay valid for two hours and old nonces are kept until
// they expire, so a phone refreshing its REGISTER with a cached
// nonce never hits a spurious auth failure. A 403 on REGISTER makes
// PortSIP show "logged out" and stop retrying, so an unknown or
// expired nonce is answered with a fresh 401 challenge carrying
// stale=true instead: the phone silently retries with the new
// nonce and stays logged in.
const nonceValidity = 2 * time.Hour

func (s *Server) challenge(msg *SipMessage, addr *net.UDPAddr) {
	s.challengeStale(msg, addr, false)
}

func (s *Server) challengeStale(msg *SipMessage, addr *net.UDPAddr, stale bool) {
	nonce := randHex(16)
	s.mu.Lock()
	now := time.Now()
	for n, exp := range s.nonces {
		if exp.Before(now) {
			delete(s.nonces, n)
			delete(s.nonceNC, n)
		}
	}
	s.nonces[nonce] = now.Add(nonceValidity)
	s.mu.Unlock()
	staleParam := ""
	if stale {
		staleParam = ", stale=true"
	}
	extra := []string{fmt.Sprintf(`WWW-Authenticate: Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"%s`,
		s.cfg.GatewayRealm, nonce, staleParam)}
	s.transport.Send(BuildResponse(msg, 401, "Unauthorized", s.GwIPFor(addr), s.GwPortFor(addr), "", nil, extra), addr)
}

type authResult int

const (
	authBad authResult = iota
	authOK
	authStale // nonce unknown/expired: re-challenge, never 403
)

func (s *Server) verifyDigest(msg *SipMessage, method string) (string, authResult) {
	auth := ParseAuth(msg.Get("authorization"))
	username := strings.ToLower(auth["username"])
	rec, ok := s.LoadUsers()[username]
	if !ok || !rec.Enabled || rec.HA1 == "" {
		return "", authBad
	}
	s.mu.Lock()
	exp, known := s.nonces[auth["nonce"]]
	s.mu.Unlock()
	if !known || exp.Before(time.Now()) {
		return "", authStale
	}
	ha2 := md5hex(method + ":" + auth["uri"])
	var expected string
	if auth["qop"] != "" {
		expected = md5hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s",
			rec.HA1, auth["nonce"], auth["nc"], auth["cnonce"], auth["qop"], ha2))
	} else {
		expected = md5hex(rec.HA1 + ":" + auth["nonce"] + ":" + ha2)
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(auth["response"])) != 1 {
		return "", authBad
	}
	if auth["nc"] != "" {
		nc, err := strconv.ParseInt(auth["nc"], 16, 64)
		s.mu.Lock()
		last, _ := strconv.ParseInt(s.nonceNC[auth["nonce"]], 16, 64)
		// REGISTER nc is fully tolerant: UDP retransmissions repeat
		// the same nc and an app restart resets it to 1 while reusing
		// the cached nonce; rejecting either logs the phone out. The
		// digest still proves the password. INVITE rejects only a
		// strictly older nc (equal is a retransmission, deduplicated
		// by Call-ID downstream).
		if err == nil && method != "REGISTER" && s.nonceNC[auth["nonce"]] != "" && nc < last {
			s.mu.Unlock()
			return "", authStale
		}
		if err == nil && nc > last {
			s.nonceNC[auth["nonce"]] = auth["nc"]
		}
		s.mu.Unlock()
	}
	return username, authOK
}

// ---------- registrar ----------

func (s *Server) handleRegister(msg *SipMessage, addr *net.UDPAddr) {
	if s.authLocked(addr) {
		log.Printf("REGISTER dropped (auth lockout): %s", addr.IP)
		return
	}
	username := strings.ToLower(UriUser(msg.Get("to")))
	if username == "" {
		username = strings.ToLower(UriUser(msg.Get("from")))
	}
	users := s.LoadUsers()
	rec, ok := users[username]
	if !ok || !rec.Enabled {
		s.authFailed(addr)
		s.transport.Send(BuildResponse(msg, 403, "Forbidden", s.GwIPFor(addr), s.GwPortFor(addr), "", nil, nil), addr)
		log.Printf("REGISTER rejected (unknown/disabled user): %s", username)
		return
	}
	if msg.Get("authorization") == "" {
		s.challenge(msg, addr)
		return
	}
	if got, res := s.verifyDigest(msg, "REGISTER"); got != username {
		if res == authStale {
			// Not a failure and never a 403: re-challenge so the
			// phone retries with a fresh nonce and stays logged in.
			s.challengeStale(msg, addr, true)
			return
		}
		s.authFailed(addr)
		s.transport.Send(BuildResponse(msg, 403, "Forbidden", s.GwIPFor(addr), s.GwPortFor(addr), "", nil, nil), addr)
		log.Printf("REGISTER auth failed: %s", username)
		return
	}
	expires, err := strconv.Atoi(msg.Get("expires"))
	if err != nil {
		expires = contactExpires(msg.Get("contact"))
	}
	if expires < 0 {
		expires = 0
	}
	// Grant at least an hour: a 300s grant made phones re-register
	// constantly and any hiccup showed as a logout. NAT mappings
	// are kept warm by OPTIONS keepalives to the binding instead.
	if expires > 0 && expires < grantedBindingExpires {
		expires = grantedBindingExpires
	}
	if expires > maxBindingExpires {
		expires = maxBindingExpires
	}
	contact := msg.Get("contact")
	if contact == "" {
		contact = fmt.Sprintf("<sip:%s@%s:%d>", username, addr.IP, addr.Port)
	}
	s.mu.Lock()
	var orphaned []*Leg
	if expires <= 0 {
		delete(s.bindings, username)
		delete(s.bindingExp, username)
		log.Printf("Gateway user unregistered: %s", username)
	} else {
		old := s.bindings[username]
		s.bindings[username] = addr
		s.bindingExp[username] = time.Now().Add(time.Duration(expires) * time.Second)
		log.Printf("Gateway user registered: %s from %s (expires %ds)", username, addr, expires)
		// App restart / network switch mid-call: the old dialog is dead and
		// BYE will never arrive, so cut the call immediately.
		if old != nil && old.String() != addr.String() {
			for _, leg := range s.legs {
				if leg.Kind == "gateway-user" && leg.RemoteUser == username && leg.Answered {
					orphaned = append(orphaned, leg)
				}
			}
		}
	}
	snapshot := s.saveBindingsLocked()
	s.mu.Unlock()
	s.writeBindings(snapshot)
	for _, leg := range orphaned {
		log.Printf("Re-register mid-call (%s): cutting orphaned call now", username)
		s.SendBye(leg, "")
		s.TeardownLeg(leg)
	}
	extra := []string{"Contact: " + contactWithExpires(contact, expires), fmt.Sprintf("Expires: %d", expires)}
	s.transport.Send(BuildResponse(msg, 200, "OK", s.GwIPFor(addr), s.GwPortFor(addr), "", nil, extra), addr)
}

// ---------- gateway relay ----------

func (s *Server) handleGatewayInvite(msg *SipMessage, addr *net.UDPAddr, username string) {
	if s.authLocked(addr) {
		log.Printf("Gateway INVITE dropped (auth lockout): %s", addr.IP)
		return
	}
	if msg.Get("authorization") == "" {
		s.challenge(msg, addr)
		return
	}
	if got, res := s.verifyDigest(msg, "INVITE"); got != username {
		if res == authStale {
			s.challengeStale(msg, addr, true)
			return
		}
		s.authFailed(addr)
		s.transport.Send(BuildResponse(msg, 403, "Forbidden", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
		log.Printf("Gateway INVITE auth failed: %s", username)
		return
	}
	dest := NormalizeNumber(UriUser(msg.URI))
	s.mu.Lock()
	if existing := s.legs[msg.Get("call-id")]; existing != nil && existing.Kind == "gateway-user" && !existing.Inbound {
		answered, tag := existing.Answered, existing.LocalTag
		s.mu.Unlock()
		if !answered {
			s.transport.Send(BuildResponse(msg, 180, "Ringing", s.GwIPFor(addr), s.GwPortFor(addr), tag, nil, nil), addr)
		}
		return // INVITE retransmission: never start a second trunk call
	}
	s.mu.Unlock()
	gwUser, _ := s.LoadUsers()[username]
	if code := UriUser(msg.URI); isIvrCode(code, s.balanceCode()) {
		// IVR codes: local answer, no trunk call, no minutes deducted.
		s.handleIvrCall(msg, addr, username, gwUser, code)
		return
	}
	if destBlocked(gwUser, dest) {
		s.transport.Send(BuildResponse(msg, 403, "Number blocked", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
		log.Printf("Gateway call %s -> %s: blocked by prefix rules", username, dest)
		return
	}
	if u, ok := s.LoadUsers()[username]; ok {
		if u.MaxMinutes > 0 && !freeDest(dest) && u.UsedSeconds >= int64(u.MaxMinutes)*60 {
			s.transport.Send(BuildResponse(msg, 403, "Minute limit reached", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
			log.Printf("Gateway call %s: minute limit reached (%d/%d min)", username, u.UsedSeconds/60, u.MaxMinutes)
			return
		}
		if u.MaxConcurrent > 0 {
			active := 0
			s.mu.Lock()
			for _, l := range s.legs {
				if l.Kind == "gateway-user" && l.RemoteUser == username {
					active++
				}
			}
			s.mu.Unlock()
			if active >= u.MaxConcurrent {
				s.transport.Send(BuildResponse(msg, 486, "Busy Here", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
				log.Printf("Gateway call %s: concurrent limit full", username)
				return
			}
		}
	}
	if !s.syncActive {
		s.LoadTrunksFile()
	}
	trunk := s.PickTrunkForUser(username, gwUser)
	if trunk == nil {
		s.transport.Send(BuildResponse(msg, 503, "Service Unavailable", s.GwIPFor(addr), s.GwPortFor(addr), NewTag(), nil, nil), addr)
		if s.gatewayRelayOffline(username, gwUser) {
			log.Printf("Gateway call %s -> %s: relay offline — Service Unavailable", username, dest)
		} else if gwUser.AssignedTrunk != "" && !gwUser.AllowFallback {
			log.Printf("Gateway call %s -> %s: assigned trunk %s busy/unavailable, no fallback", username, dest, gwUser.AssignedTrunk)
		} else {
			log.Printf("Gateway call %s -> %s: all trunks busy (max calls reached)", username, dest)
		}
		return
	}
	log.Printf("Gateway call: %s -> %s (via trunk %s)", username, dest, trunk.User)
	s.transport.Send(BuildResponse(msg, 100, "Trying", s.GwIPFor(addr), s.GwPortFor(addr), "", nil, nil), addr)
	_, userRemotePort := SdpParse(msg.Body)
	// Symmetric RTP, always: SDP media IP is untrusted (private, CGNAT,
	// VPN fake ranges). Voice goes to the public signaling source IP
	// with the SDP media port, then latches to the real RTP source.
	userRemoteIP := addr.IP.String()
	leg := &Leg{
		CallID: msg.Get("call-id"), Dest: dest, Addr: addr, Kind: "gateway-user",
		RemoteURI: fmt.Sprintf("sip:%s@%s", username, hostPort(addr.IP.String(), addr.Port)),
		LocalTag:  NewTag(), RemoteTag: msg.Tag("from"),
		LocalUser: trunk.User, RemoteUser: username,
		InviteMsg: msg, CSeq: msg.CSeqNum(), UserRTPPort: s.gwUserRtpLocalPort(),
		UserRemoteIP: userRemoteIP, UserRemotePort: userRemotePort,
	}
	leg.RouteSet = RouteSetForDialog(msg, true)
	leg.LocalURI = HeaderURI(msg.Get("to"))
	leg.RemoteDialogURI = HeaderURI(msg.Get("from"))
	if cu := ContactURI(msg); cu != "" {
		leg.RemoteURI = cu
	}
	leg.LocalHost = UriHost(msg.Get("to"))
	if leg.LocalHost == "" {
		leg.LocalHost = s.cfg.GatewayRealm
	}
	leg.RemoteHost = UriHost(msg.Get("from"))
	if leg.RemoteHost == "" {
		leg.RemoteHost = s.cfg.GatewayRealm
	}
	s.mu.Lock()
	s.legs[leg.CallID] = leg
	s.mu.Unlock()
	s.transport.Send(BuildResponse(msg, 180, "Ringing", s.GwIPFor(addr), s.GwPortFor(addr), leg.LocalTag, nil, nil), addr)
	trunkCallID := s.Invite(dest, "gateway-trunk", trunk)
	if trunkCallID == "" {
		s.mu.Lock()
		delete(s.legs, leg.CallID)
		s.mu.Unlock()
		s.transport.Send(BuildResponse(msg, 503, "Service Unavailable", s.GwIPFor(addr), s.GwPortFor(addr), leg.LocalTag, nil, nil), addr)
		log.Printf("Gateway call %s -> %s: trunk INVITE could not start — Service Unavailable", username, dest)
		return
	}
	leg.TrunkCallID = trunkCallID
	s.mu.Lock()
	if p := s.pending[trunkCallID]; p != nil {
		p.UserLeg = leg
	}
	s.mu.Unlock()
}

func (s *Server) gatewayTrunkAnswered(msg *SipMessage, pend *Pend, remoteIP string, remotePort int, addr *net.UDPAddr) {
	trunkLeg := s.makeLeg(msg, pend, remoteIP, remotePort, addr)
	userLeg := pend.UserLeg
	userAlive := false
	if userLeg != nil {
		s.mu.Lock()
		_, userAlive = s.legs[userLeg.CallID]
		s.mu.Unlock()
	}
	if userLeg == nil || !userAlive {
		log.Printf("Gateway: user leg gone before trunk answered — BYE trunk")
		s.SendBye(trunkLeg, "")
		s.TeardownLeg(trunkLeg)
		return
	}
	userRtp, err := s.newRTPSession(userLeg.UserRTPPort, userLeg.UserRemoteIP, userLeg.UserRemotePort)
	if userRtp != nil {
		userRtp.Kind = "gateway-user"
	}
	if err != nil {
		log.Printf("User RTP bind failed: %v", err)
	}
	if userRtp != nil {
		userRtp.Start()
	}
	userLeg.RTP = userRtp
	userLeg.Answered = true
	userLeg.StartedAt = time.Now()
	userLeg.Peer, trunkLeg.Peer = trunkLeg, userLeg
	if userRtp != nil && trunkLeg.RTP != nil {
		userRtp.OnAudio = func(p []byte) { trunkLeg.RTP.SendAudioFrame(p) }
		trunkLeg.RTP.OnAudio = func(p []byte) { userRtp.SendAudioFrame(p) }
		userRtp.OnRaw = func(p []byte) { trunkLeg.RTP.SendRaw(p) }
		trunkLeg.RTP.OnRaw = func(p []byte) { userRtp.SendRaw(p) }
	}
	sdp := SdpOffer(s.GwIPFor(userLeg.Addr), s.GwRtpAdvertisePort(userLeg.Addr, userLeg.UserRTPPort))
	s.transport.Send(BuildResponse(userLeg.InviteMsg, 200, "OK", s.GwIPFor(userLeg.Addr), s.GwPortFor(userLeg.Addr), userLeg.LocalTag, sdp, nil), userLeg.Addr)
	if userRtp != nil {
		// NAT/VPN punch: send silence frames so the phone-side mapping
		// opens before real audio flows.
		go func() {
			silence := make([]byte, 160)
			for i := range silence {
				silence[i] = 0x7f
			}
			for i := 0; i < 25; i++ {
				userRtp.SendAudioFrame(silence)
				time.Sleep(40 * time.Millisecond)
			}
		}()
	}
	trunkName := "?"
	if trunkLeg.Trunk != nil {
		trunkName = trunkLeg.Trunk.User
	}
	log.Printf("BRIDGED ✓ GATEWAY %s -> %s via trunk %s (userRTP %s:%d trunkRTP %s:%d)", userLeg.RemoteUser, userLeg.Dest, trunkName, userLeg.UserRemoteIP, userLeg.UserRemotePort, remoteIP, remotePort)
}

func (s *Server) gatewayTrunkFailed(msg *SipMessage, pend *Pend) {
	userLeg := pend.UserLeg
	if userLeg == nil {
		return
	}
	s.mu.Lock()
	delete(s.legs, userLeg.CallID)
	s.mu.Unlock()
	if userLeg.InviteMsg != nil {
		s.transport.Send(BuildResponse(userLeg.InviteMsg, msg.StatusCode, msg.Reason,
			s.GwIPFor(userLeg.Addr), s.GwPortFor(userLeg.Addr), userLeg.LocalTag, nil, nil), userLeg.Addr)
	}
	log.Printf("Gateway call failed for %s: %d %s", userLeg.RemoteUser, msg.StatusCode, msg.Reason)
}

func (s *Server) handleCancel(msg *SipMessage, addr *net.UDPAddr) {
	s.mu.Lock()
	leg := s.legs[msg.Get("call-id")]
	s.mu.Unlock()
	s.transport.Send(BuildResponse(msg, 200, "OK", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
	if leg != nil && leg.Kind == "inbound-trunk" && !leg.Answered {
		s.handleInboundCancel(leg)
		return
	}
	if leg != nil && leg.Inbound && !leg.Answered && leg.InboundGroup != nil {
		s.inboundMemberGone(leg)
		return
	}
	if leg != nil && leg.Kind == "gateway-user" && !leg.Answered {
		if leg.TrunkCallID != "" {
			s.SendCancel(leg.TrunkCallID, "")
		}
		s.mu.Lock()
		delete(s.legs, leg.CallID)
		s.mu.Unlock()
		if leg.InviteMsg != nil {
			s.transport.Send(BuildResponse(leg.InviteMsg, 487, "Request Terminated",
				s.SipIP(), s.cfg.LocalPort, leg.LocalTag, nil, nil), addr)
		}
		log.Printf("Gateway call cancelled by %s", leg.RemoteUser)
	}
}

// ---------- incoming INVITE: gateway user or callback reject ----------

var callerRe = regexp.MustCompile(`sip:(\+?\d+)@`)

func (s *Server) handleInvite(msg *SipMessage, addr *net.UDPAddr) {
	callerNum := "unknown"
	if m := callerRe.FindStringSubmatch(msg.Get("from")); m != nil {
		callerNum = m[1]
	}
	gwUser := strings.ToLower(UriUser(msg.Get("from")))
	if gwUser != "" {
		if _, ok := s.LoadUsers()[gwUser]; ok {
			s.handleGatewayInvite(msg, addr, gwUser)
			return
		}
	}
	log.Printf("Incoming INVITE from %s to %s contact=%s record-route=%v from-header=%s to-header=%s", callerNum, msg.URI, msg.Get("contact"), msg.GetAll("record-route"), msg.Get("from"), msg.Get("to"))
	if s.handleInboundDedicated(msg, addr, callerNum) {
		return
	}
	s.transport.Send(BuildResponse(msg, 100, "Trying", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
	if len(s.cfg.Allowed) > 0 && !s.cfg.Allowed[callerNum] &&
		!s.cfg.Allowed[NormalizeNumber(callerNum)] {
		s.transport.Send(BuildResponse(msg, 403, "Forbidden", s.SipIP(), s.cfg.LocalPort, NewTag(), nil, nil), addr)
		log.Printf("Rejected (not in allowlist): %s", callerNum)
		return
	}
	// REJECT: 486 Busy Here — no answer, no charge. Then callback.
	s.transport.Send(BuildResponse(msg, 486, "Busy Here", s.SipIP(), s.cfg.LocalPort, NewTag(), nil, nil), addr)
	log.Printf("REJECTED 486 %s — callback in %.0fs", callerNum, s.cfg.CallbackDelay)
	delay := s.cfg.CallbackDelay
	if delay == 0 {
		delay = 2
	}
	time.AfterFunc(time.Duration(delay*float64(time.Second)), func() {
		s.Invite(callerNum, "callback", nil)
	})
}

// ---------- callback IVR + bridge ----------

func (s *Server) ivrSession(msg *SipMessage, pend *Pend, remoteIP string, remotePort int, addr *net.UDPAddr) {
	leg := s.makeLeg(msg, pend, remoteIP, remotePort, addr)
	log.Printf("Callback answered — IVR for %s", pend.Dest)
	var mu sync.Mutex
	var digits []string
	done := make(chan struct{})
	var once sync.Once
	leg.DtmfSink = func(d, method string) {
		if leg.RTP != nil {
			leg.RTP.emitDigit(d, method)
		}
	}
	if leg.RTP != nil {
		leg.RTP.DetectInband = true
		leg.RTP.OnDigit = func(d string) {
			mu.Lock()
			digits = append(digits, d)
			soFar := strings.Join(digits, "")
			mu.Unlock()
			log.Printf("DTMF: %s (so far %s)", d, soFar)
			if d == "#" {
				once.Do(func() { close(done) })
			}
		}
		for _, name := range []string{"callback-welcome", "callback-ask-number"} {
			if frames, ok := s.prompts[name]; ok {
				leg.RTP.PlayWav(frames, done)
			}
			select {
			case <-done:
				goto collected
			default:
			}
		}
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
collected:
	mu.Lock()
	dest := strings.TrimSuffix(strings.Join(digits, ""), "#")
	mu.Unlock()
	valid := len(dest) >= 10 && len(dest) <= 15
	for _, c := range dest {
		if c < '0' || c > '9' {
			valid = false
		}
	}
	if !valid {
		log.Printf("Invalid dest '%s'", dest)
		if leg.RTP != nil {
			if frames, ok := s.prompts["callback-invalid"]; ok {
				leg.RTP.PlayWav(frames, nil)
			}
			leg.RTP.Stop()
		}
		s.SendBye(leg, "")
		s.TeardownLeg(leg)
		return
	}
	norm := NormalizeNumber(dest)
	log.Printf("Dialling %s -> %s", dest, norm)
	if leg.RTP != nil {
		if frames, ok := s.prompts["callback-dialing"]; ok {
			leg.RTP.PlayWav(frames, nil)
		}
	}
	destCallID := s.Invite(norm, "dial", nil)
	s.mu.Lock()
	if p := s.pending[destCallID]; p != nil {
		p.CallbackLeg = leg
	}
	s.mu.Unlock()
	for {
		s.mu.Lock()
		_, alive := s.legs[leg.CallID]
		running := s.running
		s.mu.Unlock()
		if !alive || !running {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (s *Server) bridgeLeg(msg *SipMessage, pend *Pend, remoteIP string, remotePort int, addr *net.UDPAddr) {
	legB := s.makeLeg(msg, pend, remoteIP, remotePort, addr)
	legA := pend.CallbackLeg
	if legA == nil {
		log.Printf("No callback leg to bridge to")
		s.SendBye(legB, "")
		s.TeardownLeg(legB)
		return
	}
	legA.Peer, legB.Peer = legB, legA
	if legA.RTP != nil && legB.RTP != nil {
		legA.RTP.OnAudio = func(p []byte) { legB.RTP.SendAudioFrame(p) }
		legB.RTP.OnAudio = func(p []byte) { legA.RTP.SendAudioFrame(p) }
		legA.RTP.OnRaw = func(p []byte) { legB.RTP.SendRaw(p) }
		legB.RTP.OnRaw = func(p []byte) { legA.RTP.SendRaw(p) }
	}
	log.Printf("BRIDGED ✓ %s <-> %s — kotha cholche", legA.RemoteURI, legB.RemoteURI)
}

// ---------- call two numbers ----------

func (s *Server) DialTwo(numberA, numberB string) *Pair {
	pair := &Pair{ANum: NormalizeNumber(numberA), BNum: NormalizeNumber(numberB)}
	callID := s.Invite(pair.ANum, "calltwo-a", nil)
	pair.ACallID = callID
	s.mu.Lock()
	if p := s.pending[callID]; p != nil {
		p.Pair = pair
	}
	s.mu.Unlock()
	log.Printf("CALL-TWO started: %s then %s", pair.ANum, pair.BNum)
	return pair
}

func (s *Server) calltwoLeg(msg *SipMessage, pend *Pend, remoteIP string, remotePort int, addr *net.UDPAddr) {
	leg := s.makeLeg(msg, pend, remoteIP, remotePort, addr)
	pair := pend.Pair
	leg.Pair = pair
	if pair == nil {
		return
	}
	if pend.Type == "calltwo-a" {
		pair.ALeg = leg
		log.Printf("CALL-TWO: A answered (%s) — dialling B %s", pend.Dest, pair.BNum)
		bCallID := s.Invite(pair.BNum, "calltwo-b", nil)
		pair.BCallID = bCallID
		s.mu.Lock()
		if p := s.pending[bCallID]; p != nil {
			p.Pair = pair
		}
		s.mu.Unlock()
	} else {
		pair.BLeg = leg
		log.Printf("CALL-TWO: B answered (%s)", pend.Dest)
	}
	if pair.ALeg != nil && pair.BLeg != nil && !pair.Bridged {
		pair.Bridged = true
		legA, legB := pair.ALeg, pair.BLeg
		legA.Peer, legB.Peer = legB, legA
		if legA.RTP != nil && legB.RTP != nil {
			legA.RTP.OnAudio = func(p []byte) { legB.RTP.SendAudioFrame(p) }
			legB.RTP.OnAudio = func(p []byte) { legA.RTP.SendAudioFrame(p) }
			legA.RTP.OnRaw = func(p []byte) { legB.RTP.SendRaw(p) }
			legB.RTP.OnRaw = func(p []byte) { legA.RTP.SendRaw(p) }
		}
		log.Printf("BRIDGED ✓ CALL-TWO %s <-> %s — duijon kotha bolche", legA.RemoteURI, legB.RemoteURI)
	}
}

// ---------- panel sync (wget, no TLS in binary) ----------

type panelConfig struct {
	SipHost string            `json:"sip_host"`
	SipUser string            `json:"sip_user"`
	SipPass string            `json:"sip_pass"`
	Realm   string            `json:"realm"`
	Users   map[string]GwUser `json:"users"`
	Trunks  []trunkConfig     `json:"trunks"`
}

func (s *Server) SyncOnce() bool {
	if s.cfg.PanelURL == "" || s.cfg.EngineToken == "" {
		return false
	}
	url := strings.TrimSuffix(s.cfg.PanelURL, "/") + "/api/engine/config?token=" + s.cfg.EngineToken
	out, err := exec.Command("wget", "-qO-", "-T", "15", url).Output()
	if err != nil {
		log.Printf("Panel config fetch failed (keeping last config): %v", err)
		return false
	}
	var data panelConfig
	if json.Unmarshal(out, &data) != nil {
		log.Printf("Panel config parse failed")
		return false
	}
	if data.SipHost != "" {
		s.cfg.SipHost = data.SipHost
	}
	if data.SipUser != "" {
		s.cfg.SipUser = data.SipUser
	}
	if data.SipPass != "" {
		s.cfg.SipPass = data.SipPass
	}
	if data.Users != nil {
		payload, _ := json.Marshal(map[string]interface{}{
			"realm": s.cfg.GatewayRealm, "users": data.Users})
		os.MkdirAll(dirOf(s.cfg.UsersFile), 0755)
		tmp := s.cfg.UsersFile + ".tmp"
		if os.WriteFile(tmp, payload, 0600) == nil {
			os.Rename(tmp, s.cfg.UsersFile)
		}
		s.mu.Lock()
		s.users = data.Users
		s.usersMtime = time.Time{}
		s.mu.Unlock()
	}
	if len(data.Trunks) > 0 {
		s.SetTrunks(data.Trunks)
	} else if len(s.trunks) == 0 {
		s.SetTrunks(nil)
	}
	return true
}

func dirOf(path string) string {
	if i := strings.LastIndex(path, "/"); i > 0 {
		return path[:i]
	}
	return "."
}

func (s *Server) syncLoop() {
	for s.running {
		s.SyncOnce()
		time.Sleep(60 * time.Second)
	}
}

// ---------- main loop ----------

func (s *Server) registerLoop() {
	for s.running {
		s.registerTick(time.Now())
		s.pingBindings(time.Now())
		time.Sleep(time.Second)
	}
}

// pingBindings sends a plain OPTIONS to every live gateway binding
// every 25s. With a one-hour granted Expires the phone refreshes
// rarely, so this keeps its NAT mapping warm for inbound calls and
// proves the server is alive; the phone's 200 reply is ignored.
func (s *Server) pingBindings(now time.Time) {
	s.mu.Lock()
	if now.Sub(s.lastBindingPing) < 25*time.Second {
		s.mu.Unlock()
		return
	}
	s.lastBindingPing = now
	type target struct {
		user string
		addr *net.UDPAddr
	}
	var targets []target
	for user, addr := range s.bindings {
		if exp, ok := s.bindingExp[user]; ok && exp.After(now) && addr != nil {
			targets = append(targets, target{user, addr})
		}
	}
	s.mu.Unlock()
	for _, t := range targets {
		uri := fmt.Sprintf("sip:%s@%s:%d", t.user, t.addr.IP, t.addr.Port)
		req := Build("OPTIONS", uri, BuildOpts{
			LocalIP: s.GwIPFor(t.addr), LocalPort: s.GwPortFor(t.addr),
			FromUser: "server", FromHost: s.cfg.GatewayRealm,
			ToUser: t.user, ToHost: s.cfg.GatewayRealm,
			CallID: NewCallID(), CSeq: s.nextCSeq(), Branch: NewPlainBranch(),
			ContactUser: "server", Plain: true,
		})
		s.transport.Send(req, t.addr)
	}
}

func (s *Server) ServeForever() error {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: s.cfg.LocalPort})
	if err != nil {
		return err
	}
	s.conn = conn
	s.transport = udpTransport{conn}
	s.running = true
	if len(s.trunks) == 0 && !s.LoadTrunksFile() {
		s.SetTrunks(nil)
	}
	if s.cfg.PanelLocal {
		// Everything local: seed from the server once, then local files are the source.
		// If seeding fails, never write an empty trunks.json or later boots
		// would never seed again and trunks would vanish. Empty/null files
		// also trigger a seed retry.
		needsSeed := true
		if data, err := os.ReadFile(s.cfg.TrunksFile); err == nil {
			var parsed struct {
				Trunks []trunkConfig `json:"trunks"`
			}
			if json.Unmarshal(data, &parsed) == nil {
				for _, t := range parsed.Trunks {
					if t.SipUser != "" {
						needsSeed = false
					}
				}
			}
		}
		if needsSeed {
			for attempt := 0; attempt < 3; attempt++ {
				if s.SyncOnce() {
					configs := s.readTrunkConfigs()
					seeded := false
					for _, t := range configs {
						if t.SipUser != "" {
							seeded = true
						}
					}
					if seeded {
						s.applyTrunks(configs)
						s.saveUsersFile(s.LoadUsers())
						break
					}
				}
				if attempt < 2 {
					time.Sleep(3 * time.Second)
				}
			}
		}
		s.LoadTrunksFile()
		if s.cfg.AdminPassword != "" {
			s.startPanel(s.cfg.AdminPassword)
		}
	} else if s.cfg.PanelURL != "" && s.cfg.EngineToken != "" {
		s.syncActive = true
		s.SyncOnce()
		go s.syncLoop()
	}
	go s.registerLoop()
	go s.callWatchdog()
	go s.prefetchBalancesLoop()
	go s.routerHeartbeatLoop()
	var names []string
	for _, t := range s.trunks {
		names = append(names, t.User)
	}
	log.Printf("Raw SIP engine (Go) listening UDP :%d (trunks: %s)", s.cfg.LocalPort, strings.Join(names, ", "))
	buf := make([]byte, 65535)
	for s.running {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			if !s.running {
				return nil
			}
			continue
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		if s.cfg.SharedRTP && n >= 12 && data[0]&0xC0 == 0x80 {
			s.routeRTP(data, addr)
			continue
		}
		if !s.sipRateOK(addr) {
			continue
		}
		msg := ParseSip(data)
		go func() {
			defer func() { recover() }()
			switch msg.Method {
			case "REGISTER":
				s.handleRegister(msg, addr)
			case "INVITE":
				s.handleInvite(msg, addr)
			case "BYE":
				s.handleBye(msg, addr)
			case "CANCEL":
				s.handleCancel(msg, addr)
			case "ACK":
				s.handleAck(msg, addr)
			case "INFO":
				s.handleInfo(msg, addr)
			case "OPTIONS":
				s.transport.Send(BuildResponse(msg, 200, "OK", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
			default:
				if msg.StatusCode > 0 {
					s.handleResponse(msg, addr)
				} else if msg.Method != "" {
					log.Printf("SIP unknown method %s from %s call-id=%s", msg.Method, addr, msg.Get("call-id"))
					s.transport.Send(BuildResponse(msg, 405, "Method Not Allowed", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
				}
			}
		}()
	}
	return nil
}

func (s *Server) Stop() {
	s.running = false
	if s.conn != nil {
		s.conn.Close()
	}
}

// callWatchdog: if BYE is lost or the phone crashes, a stuck call is
// force-cut after 15s without voice, so calls never stay stuck.
func (s *Server) callWatchdog() {
	for s.running {
		time.Sleep(1 * time.Second)
		s.expireStaleInvites(time.Now())
		s.reconcileTrunkActive(time.Now())
		now := time.Now().Unix()
		s.mu.Lock()
		var stale []*Leg
		for _, leg := range s.legs {
			if leg.Answered && leg.RTP != nil && !leg.Ivr {
				last := leg.RTP.LastRx.Load()
				if last > 0 && now-last > 15 {
					// One-way silence is normal (mute/DTX/listen-only).
					// Cut only when the peer is silent too (stuck call).
					if leg.Peer == nil || leg.Peer.RTP == nil || now-leg.Peer.RTP.LastRx.Load() > 15 {
						stale = append(stale, leg)
					}
				}
			}
		}
		s.mu.Unlock()
		// cut the call when the minute limit or per-call cap is crossed
		users := s.LoadUsers()
		s.mu.Lock()
		for _, leg := range s.legs {
			if leg.Kind == "gateway-user" && leg.Answered && !leg.StartedAt.IsZero() {
				u, ok := users[leg.RemoteUser]
				if !ok {
					continue
				}
				elapsed := int64(time.Since(leg.StartedAt).Seconds())
				if u.MaxCallSeconds > 0 && elapsed >= int64(u.MaxCallSeconds) {
					stale = append(stale, leg)
					log.Printf("Watchdog: %s max call duration reached (%ds), cutting call", leg.RemoteUser, u.MaxCallSeconds)
				} else if u.MaxMinutes > 0 && !leg.Inbound && !freeDest(leg.Dest) &&
					u.UsedSeconds+elapsed >= int64(u.MaxMinutes)*60 {
					stale = append(stale, leg)
					log.Printf("Watchdog: %s minute limit reached, cutting call", leg.RemoteUser)
				}
			}
		}
		s.mu.Unlock()
		for _, leg := range stale {
			log.Printf("Watchdog: cut stale call (%s)", leg.Kind)
			if leg.Answered {
				s.SendBye(leg, "")
			}
			s.TeardownLeg(leg)
		}
	}
}

var sipRateMu sync.Mutex
var sipRate = map[string][]int64{}

// sipRateOK: per-IP SIP flood protection (RTP excluded).
func (s *Server) sipRateOK(addr *net.UDPAddr) bool {
	if addr.IP.IsLoopback() {
		return true // trunk relay traffic shares one loopback source
	}
	now := time.Now().Unix()
	ip := addr.IP.String()
	sipRateMu.Lock()
	defer sipRateMu.Unlock()
	recent := sipRate[ip][:0]
	for _, t := range sipRate[ip] {
		if now-t < 10 {
			recent = append(recent, t)
		}
	}
	if len(recent) >= 60 {
		sipRate[ip] = recent
		return false
	}
	sipRate[ip] = append(recent, now)
	if len(sipRate) > 10000 {
		sipRate = map[string][]int64{}
	}
	return true
}
