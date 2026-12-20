package main

import (
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- inbound dedicated-trunk routing ----------
//
// When someone calls a trunk number (DID) that is dedicated to a group of
// gateway users (GwUser.AssignedTrunk), the call rings every available
// group member at once (ring group); the first to answer wins and the
// others are cancelled. Shared-pool DIDs keep the callback flow.
//
// Legs: "inbound-trunk" is the SIP provider side (incoming INVITE), each member
// side reuses Kind "gateway-user" with Inbound=true so panel active
// calls, re-register orphan cutting, watchdog silence and CDR all work;
// recordUsage deducts zero minutes for inbound legs. Cancelled member
// legs become "inbound-cancelled" tombstones for a while so a late 200 OK
// crossing our CANCEL still gets ACK+BYE.

var inboundRingTimeout = 30 * time.Second

// inboundGroup is the shared state of one ring-group call. mu guards
// done/winner/aborted/remaining and each leg's inboundDone flag.
type inboundGroup struct {
	mu        sync.Mutex
	trunkLeg  *Leg
	legs      []*Leg
	remaining int  // members still ringing
	done      bool // ringing finalized: winner, all rejected, cancel, timeout
	winner    *Leg
	aborted   bool // caller cancelled / BYE after a member answered, before bridge
}

type inboundMember struct {
	name string
	user GwUser
	addr *net.UDPAddr
}

// normalizeDID canonicalizes a dialed trunk number to local form:
// +8809649000002 / 8809649000002 / 09649000002 all become 09649000002.
func normalizeDID(n string) string {
	var b strings.Builder
	for _, c := range n {
		if (c >= '0' && c <= '9') || c == '+' {
			b.WriteRune(c)
		}
	}
	s := b.String()
	switch {
	case strings.HasPrefix(s, "+880"):
		return "0" + s[4:]
	case strings.HasPrefix(s, "880") && len(s) == 13:
		return "0" + s[3:]
	case strings.HasPrefix(s, "+"):
		return s[1:]
	default:
		return s
	}
}

// assignedUsersForDID finds every enabled gateway user whose dedicated
// trunk matches the dialed DID, sorted by username.
func assignedUsersForDID(users map[string]GwUser, did string) []inboundMember {
	want := normalizeDID(did)
	if want == "" {
		return nil
	}
	var names []string
	for name, u := range users {
		if u.Enabled && u.AssignedTrunk != "" && normalizeDID(u.AssignedTrunk) == want {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]inboundMember, 0, len(names))
	for _, name := range names {
		out = append(out, inboundMember{name: name, user: users[name]})
	}
	return out
}

// inboundMemberBusyLocked reports whether a member cannot take this call.
// Caller holds s.mu.
func (s *Server) inboundMemberBusyLocked(m inboundMember) bool {
	active := 0
	for _, l := range s.legs {
		if l.Kind == "gateway-user" && l.RemoteUser == m.name {
			active++
		}
	}
	if m.user.MaxConcurrent > 0 && active >= m.user.MaxConcurrent {
		return true
	}
	if active > 0 && s.cfg.SharedRTP {
		return true // one shared media socket carries one call
	}
	return false
}

// sharedMediaBusyLocked: with SharedRTP the single media socket can carry
// exactly one call, so an inbound ring group must not start while any
// other call is ringing or answered. Caller holds s.mu.
func (s *Server) sharedMediaBusyLocked() bool {
	if !s.cfg.SharedRTP {
		return false
	}
	for _, l := range s.legs {
		if l.Kind == "gateway-user" || l.Kind == "inbound-trunk" || l.Answered {
			return true
		}
	}
	return false
}

// handleInboundDedicated routes an incoming trunk INVITE to the group the
// DID is dedicated to. Returns false when the DID is not dedicated, so
// the caller falls through to the callback flow.
func (s *Server) handleInboundDedicated(msg *SipMessage, addr *net.UDPAddr, callerNum string) bool {
	did := UriUser(msg.URI)
	if did == "" {
		did = UriUser(msg.Get("to"))
	}
	members := assignedUsersForDID(s.LoadUsers(), did)
	if len(members) == 0 {
		return false
	}
	did = normalizeDID(did)
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.name
	}
	log.Printf("Inbound call %s -> DID %s (dedicated to group %s)", callerNum, did, strings.Join(names, ", "))

	// INVITE retransmission while ringing/answered: resend last response.
	s.mu.Lock()
	if existing := s.legs[msg.Get("call-id")]; existing != nil && existing.Kind == "inbound-trunk" {
		answered, sdp, tag := existing.Answered, existing.AnswerSDP, existing.LocalTag
		s.mu.Unlock()
		s.resendInboundTrunkResponse(msg, addr, did, answered, sdp, tag)
		return true
	}
	// Snapshot available members: registered and not busy.
	var available []inboundMember
	sharedBusy := s.sharedMediaBusyLocked()
	for _, m := range members {
		if exp, ok := s.bindingExp[m.name]; ok && exp.Before(time.Now()) {
			delete(s.bindings, m.name)
			delete(s.bindingExp, m.name)
		}
		m.addr = s.bindings[m.name]
		if m.addr == nil || s.inboundMemberBusyLocked(m) {
			continue
		}
		available = append(available, m)
	}
	s.mu.Unlock()

	s.transport.Send(BuildResponse(msg, 100, "Trying", s.SipIP(), s.cfg.LocalPort, "", nil, nil), addr)
	if sharedBusy || len(available) == 0 {
		s.transport.Send(BuildResponse(msg, 486, "Busy Here", s.SipIP(), s.cfg.LocalPort, NewTag(), nil, nil), addr)
		log.Printf("Inbound call to DID %s: no group member available (shared media busy=%v), rejected 486", did, sharedBusy)
		return true
	}

	trunkIP, trunkPort := SdpParse(msg.Body)
	trunkHost := UriHost(msg.Get("to"))
	callerHost := UriHost(msg.Get("from"))
	contactURI := ""
	if c := msg.Get("contact"); c != "" {
		if i := strings.Index(c, "sip:"); i >= 0 {
			rest := c[i:]
			if j := strings.IndexAny(rest, ">; \t"); j >= 0 {
				rest = rest[:j]
			}
			contactURI = rest
		}
	}
	if contactURI == "" {
		contactURI = fmt.Sprintf("sip:%s@%s", callerNum, callerHost)
	}
	trunkLeg := &Leg{
		CallID: msg.Get("call-id"), Dest: callerNum, Addr: addr, Kind: "inbound-trunk",
		RemoteURI: contactURI, LocalTag: NewTag(), RemoteTag: msg.Tag("from"),
		LocalUser: did, LocalHost: trunkHost,
		RemoteUser: callerNum, RemoteHost: callerHost,
		InviteMsg: msg, CSeq: msg.CSeqNum(),
		RouteSet: RouteSetForDialog(msg, true),
		LocalURI: HeaderURI(msg.Get("to")), RemoteDialogURI: HeaderURI(msg.Get("from")),
		UserRemoteIP: trunkIP, UserRemotePort: trunkPort,
	}
	group := &inboundGroup{trunkLeg: trunkLeg}
	trunkLeg.InboundGroup = group
	type ringing struct {
		member inboundMember
		leg    *Leg
		invite []byte
	}
	var candidates []ringing
	for _, m := range available {
		leg := &Leg{
			CallID: NewCallID(), Dest: callerNum, Addr: m.addr, Kind: "gateway-user",
			Inbound:   true,
			RemoteURI: fmt.Sprintf("sip:%s@%s", m.name, hostPort(m.addr.IP.String(), m.addr.Port)),
			LocalTag:  NewTag(), CSeq: s.nextCSeq(), Branch: NewPlainBranch(),
			LocalUser: callerNum, LocalHost: s.GwIPFor(m.addr),
			RemoteUser: m.name, RemoteHost: s.cfg.GatewayRealm,
			LocalURI:        fmt.Sprintf("sip:%s@%s", callerNum, s.GwIPFor(m.addr)),
			RemoteDialogURI: fmt.Sprintf("sip:%s@%s", m.name, s.cfg.GatewayRealm),
			UserRTPPort:     s.gwUserRtpLocalPort(),
			InboundGroup:    group,
		}
		candidates = append(candidates, ringing{member: m, leg: leg})
	}

	// Recheck under lock and insert atomically: a duplicate INVITE, a call
	// that started meanwhile (shared media), a member that just became
	// busy, or a full trunk channel must not produce a second ring group.
	s.mu.Lock()
	if existing := s.legs[msg.Get("call-id")]; existing != nil && existing.Kind == "inbound-trunk" {
		answered, sdp, tag := existing.Answered, existing.AnswerSDP, existing.LocalTag
		s.mu.Unlock()
		s.resendInboundTrunkResponse(msg, addr, did, answered, sdp, tag)
		return true
	}
	var trunk *Trunk
	for _, t := range s.trunks {
		if normalizeDID(t.User) == did {
			trunk = t
			break
		}
	}
	var ring []ringing
	if !s.sharedMediaBusyLocked() {
		for _, c := range candidates {
			binding := s.bindings[c.member.name]
			if binding == nil || s.inboundMemberBusyLocked(c.member) {
				continue
			}
			if binding.String() != c.leg.Addr.String() {
				c.leg.Addr = binding
				c.leg.RemoteURI = fmt.Sprintf("sip:%s@%s", c.member.name, hostPort(binding.IP.String(), binding.Port))
			}
			ring = append(ring, c)
		}
	}
	if len(ring) == 0 || (trunk != nil && (!trunk.Enabled || trunk.Active >= trunk.MaxCalls)) {
		s.mu.Unlock()
		s.transport.Send(BuildResponse(msg, 486, "Busy Here", s.SipIP(), s.cfg.LocalPort, NewTag(), nil, nil), addr)
		log.Printf("Inbound call to DID %s: group/trunk became unavailable, rejected 486", did)
		return true
	}
	if trunk != nil {
		trunk.Active++
		trunkLeg.Trunk, trunkLeg.Counted = trunk, true
		if trunkLeg.LocalHost == "" {
			trunkLeg.LocalHost = trunk.Host
		}
	}
	group.remaining = len(ring)
	for _, c := range ring {
		group.legs = append(group.legs, c.leg)
	}
	s.legs[trunkLeg.CallID] = trunkLeg
	for _, c := range ring {
		s.legs[c.leg.CallID] = c.leg
		s.pending[c.leg.CallID] = &Pend{Type: "inbound-user", CSeq: c.leg.CSeq,
			Branch: c.leg.Branch, Dest: c.member.name, FromTag: c.leg.LocalTag,
			Leg: c.leg, UserLeg: trunkLeg, InboundGroup: group}
	}
	s.mu.Unlock()

	s.transport.Send(BuildResponse(msg, 180, "Ringing", s.SipIP(), s.cfg.LocalPort, trunkLeg.LocalTag, nil, nil), addr)
	ringTimeout := inboundRingTimeout
	deadline := time.Now().Add(ringTimeout)
	for i := range ring {
		c := &ring[i]
		c.invite = Build("INVITE", c.leg.RemoteURI, BuildOpts{
			Plain:   true,
			LocalIP: s.GwIPFor(c.leg.Addr), LocalPort: s.GwPortFor(c.leg.Addr),
			FromUser: callerNum, FromHost: s.GwIPFor(c.leg.Addr),
			ToUser: c.member.name, ToHost: s.cfg.GatewayRealm,
			FromURI: c.leg.LocalURI, ToURI: c.leg.RemoteDialogURI,
			CallID: c.leg.CallID, CSeq: c.leg.CSeq, Branch: c.leg.Branch,
			ContactUser: callerNum, FromTag: c.leg.LocalTag,
			Body:      SdpOffer(s.GwIPFor(c.leg.Addr), s.GwRtpAdvertisePort(c.leg.Addr, c.leg.UserRTPPort)),
			UserAgent: s.cfg.UserAgent,
		})
		s.transport.Send(c.invite, c.leg.Addr)
		log.Printf("Inbound call ringing user %s at %s (caller %s, DID %s)", c.member.name, c.leg.Addr, callerNum, did)
		// UDP retransmission until this member responds or time runs out.
		go func(leg *Leg, invite []byte) {
			delay := time.Second
			for {
				wait := delay
				if rem := time.Until(deadline); rem < wait {
					wait = rem
				}
				if wait <= 0 {
					return
				}
				time.Sleep(wait)
				s.mu.Lock()
				_, pending := s.pending[leg.CallID]
				s.mu.Unlock()
				if !pending || !time.Now().Before(deadline) {
					return
				}
				s.transport.Send(invite, leg.Addr)
				if delay < 8*time.Second {
					delay *= 2
				}
			}
		}(c.leg, c.invite)
	}
	go func() {
		time.Sleep(ringTimeout)
		s.inboundRingTimeout(group, ringTimeout)
	}()
	return true
}

func (s *Server) resendInboundTrunkResponse(msg *SipMessage, addr *net.UDPAddr, did string, answered bool, sdp []byte, tag string) {
	if answered && sdp != nil {
		s.transport.Send(buildResponseContact(msg, 200, "OK", s.SipIP(), s.cfg.LocalPort, tag, sdp, nil, did), addr)
	} else {
		s.transport.Send(BuildResponse(msg, 180, "Ringing", s.SipIP(), s.cfg.LocalPort, tag, nil, nil), addr)
	}
}

// tombstoneInboundLeg keeps a cancelled member leg around briefly so a
// late 200 OK crossing our CANCEL can still be ACKed and hung up.
func (s *Server) tombstoneInboundLeg(leg *Leg) {
	s.mu.Lock()
	leg.Kind = "inbound-cancelled"
	leg.Peer = nil
	s.mu.Unlock()
	time.AfterFunc(35*time.Second, func() {
		s.mu.Lock()
		if s.legs[leg.CallID] == leg && leg.Kind == "inbound-cancelled" {
			delete(s.legs, leg.CallID)
		}
		s.mu.Unlock()
	})
}

func (s *Server) cleanupInboundTrunk(trunkLeg *Leg) {
	s.mu.Lock()
	delete(s.legs, trunkLeg.CallID)
	if trunkLeg.Peer != nil {
		trunkLeg.Peer.Peer = nil
		trunkLeg.Peer = nil
	}
	s.mu.Unlock()
	s.releaseLegSlot(trunkLeg)
}

// claimInboundWinner finalizes the group for the first member to answer.
// Returns the still-ringing members to cancel, or ok=false when the group
// was already finalized (another winner, cancel, timeout, all rejected).
func (s *Server) claimInboundWinner(userLeg *Leg) (others []*Leg, ok bool) {
	group := userLeg.InboundGroup
	if group == nil {
		return nil, false
	}
	group.mu.Lock()
	defer group.mu.Unlock()
	if group.done || userLeg.inboundDone {
		return nil, false
	}
	group.done = true
	group.winner = userLeg
	group.remaining = 0
	userLeg.inboundDone = true
	s.mu.Lock()
	delete(s.pending, userLeg.CallID)
	for _, leg := range group.legs {
		if leg == userLeg || leg.inboundDone {
			continue
		}
		leg.inboundDone = true
		delete(s.pending, leg.CallID)
		others = append(others, leg)
	}
	group.trunkLeg.Peer = userLeg
	userLeg.Peer = group.trunkLeg
	s.mu.Unlock()
	return others, true
}

// claimInboundMemberGone records one member rejecting / hanging up while
// ringing. final=true means it was the last ringing member and the caller
// must now be rejected. alreadyDone=true means a winner/cancel/timeout
// finalized the group first.
func (s *Server) claimInboundMemberGone(userLeg *Leg) (final, alreadyDone bool) {
	group := userLeg.InboundGroup
	if group == nil {
		return true, false
	}
	group.mu.Lock()
	defer group.mu.Unlock()
	if userLeg.inboundDone {
		return false, true
	}
	userLeg.inboundDone = true
	s.mu.Lock()
	delete(s.pending, userLeg.CallID)
	delete(s.legs, userLeg.CallID)
	s.mu.Unlock()
	if group.done {
		return false, true
	}
	group.remaining--
	if group.remaining > 0 {
		return false, false
	}
	group.done = true
	return true, false
}

// abortInboundGroup handles caller CANCEL (finalCode 487), ring timeout
// (480), and caller BYE while ringing (0 = no INVITE response). All
// ringing members are cancelled. If a member already answered but the
// bridge has not completed, the group is marked aborted so bridgeInbound
// cleans up instead of answering, and the winner is hung up.
func (s *Server) abortInboundGroup(trunkLeg *Leg, finalCode int) {
	group := trunkLeg.InboundGroup
	if group == nil {
		return
	}
	group.mu.Lock()
	if group.aborted || trunkLeg.Answered {
		group.mu.Unlock()
		return
	}
	if group.done {
		// A member answered; bridge may still be in progress.
		if group.winner == nil {
			group.mu.Unlock()
			return // all rejected already handled
		}
		group.aborted = true
		winner := group.winner
		group.mu.Unlock()
		log.Printf("Inbound call aborted by caller after user %s answered (DID %s)", winner.RemoteUser, trunkLeg.LocalUser)
		if finalCode != 0 {
			reason := "Request Terminated"
			if finalCode == 480 {
				reason = "Temporarily Unavailable"
			}
			s.transport.Send(BuildResponse(trunkLeg.InviteMsg, finalCode, reason,
				s.SipIP(), s.cfg.LocalPort, trunkLeg.LocalTag, nil, nil), trunkLeg.Addr)
		}
		winner.Answered = true
		s.SendBye(winner, "")
		return
	}
	group.done = true
	group.aborted = true
	var ringing []*Leg
	s.mu.Lock()
	for _, leg := range group.legs {
		if leg.inboundDone {
			continue
		}
		leg.inboundDone = true
		delete(s.pending, leg.CallID)
		ringing = append(ringing, leg)
	}
	group.remaining = 0
	s.mu.Unlock()
	group.mu.Unlock()

	for _, leg := range ringing {
		s.cancelInboundUser(leg)
		s.tombstoneInboundLeg(leg)
	}
	if finalCode != 0 {
		reason := "Request Terminated"
		if finalCode == 480 {
			reason = "Temporarily Unavailable"
		}
		s.transport.Send(BuildResponse(trunkLeg.InviteMsg, finalCode, reason,
			s.SipIP(), s.cfg.LocalPort, trunkLeg.LocalTag, nil, nil), trunkLeg.Addr)
	}
	s.cleanupInboundTrunk(trunkLeg)
}

// inboundMemberGone: a ringing member hung up / cancelled its leg.
func (s *Server) inboundMemberGone(userLeg *Leg) {
	final, alreadyDone := s.claimInboundMemberGone(userLeg)
	if alreadyDone || !final {
		if !alreadyDone {
			log.Printf("Inbound ring group: user %s gone, others still ringing", userLeg.RemoteUser)
		}
		return
	}
	trunkLeg := userLeg.InboundGroup.trunkLeg
	s.transport.Send(BuildResponse(trunkLeg.InviteMsg, 486, "Busy Here",
		s.SipIP(), s.cfg.LocalPort, trunkLeg.LocalTag, nil, nil), trunkLeg.Addr)
	log.Printf("Inbound call: all group members gone, rejected 486 (DID %s)", trunkLeg.LocalUser)
	s.cleanupInboundTrunk(trunkLeg)
}

func (s *Server) cancelInboundUser(userLeg *Leg) {
	req := Build("CANCEL", userLeg.RemoteURI, BuildOpts{
		Plain:   true,
		LocalIP: s.GwIPFor(userLeg.Addr), LocalPort: s.GwPortFor(userLeg.Addr),
		FromUser: userLeg.LocalUser, FromHost: userLeg.LocalHost,
		ToUser: userLeg.RemoteUser, ToHost: userLeg.RemoteHost,
		FromURI: userLeg.LocalURI, ToURI: userLeg.RemoteDialogURI,
		CallID: userLeg.CallID, CSeq: userLeg.CSeq, Branch: userLeg.Branch,
		FromTag: userLeg.LocalTag, ToTag: userLeg.RemoteTag,
		UserAgent: s.cfg.UserAgent,
	})
	s.transport.Send(req, userLeg.Addr)
	log.Printf("CANCEL sent (inbound-user -> %s)", userLeg.RemoteUser)
}

func (s *Server) inboundRingTimeout(group *inboundGroup, ringTimeout time.Duration) {
	group.mu.Lock()
	done := group.done
	group.mu.Unlock()
	if done {
		return
	}
	log.Printf("Inbound ring group: no answer in %s, cancelling (DID %s)", ringTimeout, group.trunkLeg.LocalUser)
	s.abortInboundGroup(group.trunkLeg, 480)
}

// handleInboundUserResponse handles responses to our INVITEs to the
// assigned group members.
func (s *Server) handleInboundUserResponse(msg *SipMessage, pend *Pend, addr *net.UDPAddr) {
	userLeg, trunkLeg := pend.Leg, pend.UserLeg
	if userLeg == nil || trunkLeg == nil {
		return
	}
	if toTag := msg.Tag("to"); toTag != "" {
		userLeg.RemoteTag = toTag
		pend.ToTag = toTag
	}
	log.Printf("Response (INVITE inbound-user -> %s): %d %s", userLeg.RemoteUser, msg.StatusCode, msg.Reason)
	switch {
	case msg.StatusCode < 200:
		// 100/180/183 from a phone; SIP provider already has 180 Ringing.
		return
	case msg.StatusCode == 200:
		userLeg.RouteSet = RouteSetForDialog(msg, false)
		if cu := ContactURI(msg); cu != "" {
			userLeg.RemoteURI = cu
		}
		others, ok := s.claimInboundWinner(userLeg)
		s.ackInboundUser(msg, userLeg, addr, NewBranch())
		if !ok {
			// Another member won, or caller cancelled / timed out first.
			userLeg.Answered = true
			s.mu.Lock()
			delete(s.legs, userLeg.CallID)
			s.mu.Unlock()
			s.SendBye(userLeg, "")
			return
		}
		for _, leg := range others {
			s.cancelInboundUser(leg)
			s.tombstoneInboundLeg(leg)
		}
		s.bridgeInbound(msg, trunkLeg, userLeg, addr)
	default: // reject / busy / error from one member
		final, alreadyDone := s.claimInboundMemberGone(userLeg)
		s.ackInboundUser(msg, userLeg, addr, userLeg.Branch)
		if alreadyDone {
			return
		}
		if !final {
			log.Printf("Inbound ring group: user %s rejected %d, others still ringing", userLeg.RemoteUser, msg.StatusCode)
			return
		}
		// Every member rejected: relay 486 to the caller.
		s.transport.Send(BuildResponse(trunkLeg.InviteMsg, 486, "Busy Here",
			s.SipIP(), s.cfg.LocalPort, trunkLeg.LocalTag, nil, nil), trunkLeg.Addr)
		log.Printf("Inbound call: all group members rejected, relayed 486 (DID %s)", trunkLeg.LocalUser)
		s.cleanupInboundTrunk(trunkLeg)
	}
}

func (s *Server) ackInboundUser(msg *SipMessage, userLeg *Leg, addr *net.UDPAddr, branch string) {
	req := Build("ACK", userLeg.RemoteURI, BuildOpts{
		Plain:   true,
		LocalIP: s.GwIPFor(userLeg.Addr), LocalPort: s.GwPortFor(userLeg.Addr),
		FromUser: userLeg.LocalUser, FromHost: userLeg.LocalHost,
		ToUser: userLeg.RemoteUser, ToHost: userLeg.RemoteHost,
		FromURI: userLeg.LocalURI, ToURI: userLeg.RemoteDialogURI,
		CallID: userLeg.CallID, CSeq: userLeg.CSeq, Branch: branch,
		FromTag: userLeg.LocalTag, ToTag: userLeg.RemoteTag,
		UserAgent: s.cfg.UserAgent, Route: userLeg.RouteSet,
	})
	s.transport.Send(req, addr)
}

// bridgeInbound: the winning member answered; answer SIP provider and bridge RTP.
func (s *Server) bridgeInbound(msg *SipMessage, trunkLeg, userLeg *Leg, addr *net.UDPAddr) {
	_, userPort := SdpParse(msg.Body)
	// Symmetric RTP, always: ignore SDP media IP, use the actual
	// signaling source of the 200 OK (binding addr may be stale NAT).
	userIP := userLeg.Addr.IP.String()
	if addr != nil && addr.IP != nil {
		userIP = addr.IP.String()
		userLeg.Addr = addr
	}
	userLeg.UserRemoteIP, userLeg.UserRemotePort = userIP, userPort

	trunkRtpPort := s.cfg.LocalPort
	if !s.cfg.SharedRTP {
		trunkRtpPort = s.nextRtpPort()
	}
	trunkRtp, err := s.newRTPSession(trunkRtpPort, trunkLeg.UserRemoteIP, trunkLeg.UserRemotePort)
	if trunkRtp != nil {
		trunkRtp.Kind = "inbound-trunk"
	}
	if err != nil {
		log.Printf("Inbound trunk RTP bind failed: %v", err)
	}
	if trunkRtp != nil {
		trunkRtp.trunk = true
		s.attachMediaProxy(trunkRtp, trunkLeg.UserRemoteIP, trunkLeg.UserRemotePort)
		trunkRtp.Start()
	}
	userRtp, err := s.newRTPSession(userLeg.UserRTPPort, userIP, userPort)
	if userRtp != nil {
		userRtp.Kind = "inbound-user"
	}
	if err != nil {
		log.Printf("Inbound user RTP bind failed: %v", err)
	}
	if userRtp != nil {
		userRtp.Start()
	}
	trunkLeg.RTP, userLeg.RTP = trunkRtp, userRtp
	if userRtp != nil && trunkRtp != nil {
		userRtp.OnAudio = func(p []byte) { trunkRtp.SendAudioFrame(p) }
		trunkRtp.OnAudio = func(p []byte) { userRtp.SendAudioFrame(p) }
		userRtp.OnRaw = func(p []byte) { trunkRtp.SendRaw(p) }
		trunkRtp.OnRaw = func(p []byte) { userRtp.SendRaw(p) }
	}
	sdp := SdpOffer(s.SipIP(), trunkRtpPort)

	// Caller may have cancelled while RTP was being set up.
	group := userLeg.InboundGroup
	if group != nil {
		group.mu.Lock()
		if group.aborted {
			group.mu.Unlock()
			if trunkRtp != nil {
				trunkRtp.Stop()
			}
			if userRtp != nil {
				userRtp.Stop()
			}
			s.mu.Lock()
			delete(s.legs, userLeg.CallID)
			s.mu.Unlock()
			s.cleanupInboundTrunk(trunkLeg)
			log.Printf("Inbound bridge aborted before answering SIP provider (DID %s)", trunkLeg.LocalUser)
			return
		}
		now := time.Now()
		trunkLeg.Answered, userLeg.Answered = true, true
		trunkLeg.StartedAt, userLeg.StartedAt = now, now
		trunkLeg.AnswerSDP = sdp
		group.mu.Unlock()
	} else {
		now := time.Now()
		trunkLeg.Answered, userLeg.Answered = true, true
		trunkLeg.StartedAt, userLeg.StartedAt = now, now
		trunkLeg.AnswerSDP = sdp
	}
	if userRtp != nil {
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
	answer := buildResponseContact(trunkLeg.InviteMsg, 200, "OK", s.SipIP(), s.cfg.LocalPort,
		trunkLeg.LocalTag, sdp, nil, trunkLeg.LocalUser)
	log.Printf("SIP-TRACE out 200: %s", TraceHeaders(answer))
	s.transport.Send(answer, trunkLeg.Addr)
	// Retransmit the 200 OK until SIP provider ACKs (UDP).
	go func() {
		for i := 0; i < 5; i++ {
			time.Sleep(2 * time.Second)
			s.mu.Lock()
			leg := s.legs[trunkLeg.CallID]
			s.mu.Unlock()
			if leg == nil || leg.Acked {
				return
			}
			s.transport.Send(answer, trunkLeg.Addr)
		}
	}()
	log.Printf("BRIDGED ✓ INBOUND %s -> user %s via DID %s (userRTP %s:%d trunkRTP %s:%d)",
		trunkLeg.Dest, userLeg.RemoteUser, trunkLeg.LocalUser,
		userIP, userPort, trunkLeg.UserRemoteIP, trunkLeg.UserRemotePort)
}

// handleInboundCancel: SIP provider caller hung up while members were ringing.
func (s *Server) handleInboundCancel(trunkLeg *Leg) {
	if trunkLeg.Answered {
		return
	}
	log.Printf("Inbound call cancelled by caller %s (DID %s)", trunkLeg.Dest, trunkLeg.LocalUser)
	s.abortInboundGroup(trunkLeg, 487)
}
