package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- config / state ----------

type Config struct {
	SipHost         string
	SipPort         int
	SipUser         string
	SipPass         string
	LocalPort       int
	RtpBase         int
	CallbackDelay   float64
	SoundsDir       string
	UserAgent       string
	GatewayRealm    string
	UsersFile       string
	TrunksFile      string
	PanelURL        string
	EngineToken     string
	PanelLocal      bool
	AdminPassword   string
	GwPublicIP      string
	GwPublicIP6     string
	GwSipPort       int // tunnel mode: external SIP port advertised to gateway users (0 = LocalPort)
	GwRtpPort       int // tunnel mode: external RTP port advertised in SDP (0 = actual local port)
	RtpMax          int
	RtpPorts        []int  // reserved-port pool (server): cycle these exact RTP ports
	TrunkProxy      string // host:port UDP relay for trunk signaling (BD egress via router)
	PanelPort       int
	SharedRTP       bool   // RTP demuxed on the SIP socket (server 3-port limit)
	PanelUnix       string // panel unix socket path
	TrunkMediaProxy string // host:port for trunk RTP relay (provider media needs a BD IP)
	Allowed         map[string]bool
}

type Trunk struct {
	ID         string
	Host       string
	Port       int
	User       string
	Pass       string
	MaxCalls   int
	Enabled    bool
	Registered bool
	Active     int
	RegCallID  string

	// RelayOffline is set only when trunk signaling goes through
	// TRUNK_PROXY (the router BD relay) and two consecutive REGISTER
	// attempts get no response. While it is set, no REGISTER is sent;
	// health is probed with OPTIONS at most once a minute.
	RelayOffline  bool
	RelayLastSeen time.Time
	ApiUser       string // provider portal API username (balance IVR)
	ApiPass       string // provider portal API password; never logged/returned
	ApiBase       string // provider portal API base, e.g. https://provider.example (GUI)
	LastRegError  string
	LastRegAt     time.Time
	LastRegCode   int

	regMisses           int
	regAuthName         string
	regPendingSince     time.Time
	nextRegisterAt      time.Time
	nextProbeAt         time.Time
	probeCallID         string
	slotTransitionUntil time.Time
}

const (
	registerRefreshInterval = 60 * time.Second
	registerResponseTimeout = 10 * time.Second
	relayProbeInterval      = 60 * time.Second
	inviteNoResponseTimeout = 20 * time.Second
	inviteTryingTimeout     = 60 * time.Second
)

type GwUser struct {
	HA1             string `json:"ha1"`
	Enabled         bool   `json:"enabled"`
	MaxMinutes      int    `json:"max_minutes,omitempty"` // 0 = unlimited
	UsedSeconds     int64  `json:"used_seconds,omitempty"`
	MaxConcurrent   int    `json:"max_concurrent,omitempty"`   // 0 = unlimited
	AssignedTrunk   string `json:"assigned_trunk,omitempty"`   // trunk SIP user; empty = shared pool
	AllowFallback   bool   `json:"allow_fallback,omitempty"`   // assigned trunk busy -> use pool
	MaxCallSeconds  int    `json:"max_call_seconds,omitempty"` // per-call cap, 0 = unlimited
	BlockedPrefixes string `json:"blocked_prefixes,omitempty"` // comma list
	AllowedPrefixes string `json:"allowed_prefixes,omitempty"` // comma list; empty = allow all
}

type Leg struct {
	tornDown        bool // guarded by Server.mu
	CallID          string
	RemoteURI       string
	Dest            string
	Addr            *net.UDPAddr
	Kind            string
	LocalTag        string
	RemoteTag       string
	LocalUser       string
	RemoteUser      string
	LocalHost       string
	RemoteHost      string
	Answered        bool
	Peer            *Leg
	Trunk           *Trunk
	Counted         bool
	RTP             *RTPSession
	Pair            *Pair
	InviteMsg       *SipMessage
	TrunkCallID     string
	UserRTPPort     int
	UserRemoteIP    string
	UserRemotePort  int
	CSeq            int
	StartedAt       time.Time
	UsageCounted    bool
	Inbound         bool                       // inbound dedicated-trunk call (user leg): no minute deduction
	Ivr             bool                       // local IVR leg: watchdog silence cut exempt
	Branch          string                     // INVITE branch (inbound user leg, for CANCEL/ACK)
	Acked           bool                       // inbound trunk leg: provider ACKed our 200 OK
	AnswerSDP       []byte                     // inbound trunk leg: SDP sent in 200 OK (retransmit)
	InboundGroup    *inboundGroup              // ring group this leg belongs to, if any
	inboundDone     bool                       // ring-group leg finalized (group.mu)
	RouteSet        []string                   // dialog route set for in-dialog requests (BYE/ACK)
	LocalURI        string                     // exact local dialog URI (original To if UAS, From if UAC)
	RemoteDialogURI string                     // exact remote dialog URI (original From if UAS, To if UAC)
	DtmfSink        func(digit, method string) // SIP INFO DTMF delivery (IVR/callback)
}

type Pair struct {
	ANum, BNum string
	ALeg, BLeg *Leg
	Bridged    bool
	Failed     string
	ACallID    string
	BCallID    string
}

type Pend struct {
	Type         string
	CSeq         int
	RTPPort      int
	Dest         string
	FromTag      string
	ToTag        string
	Branch       string
	Trunk        *Trunk
	Counted      bool
	Pair         *Pair
	UserLeg      *Leg
	Leg          *Leg
	CallbackLeg  *Leg
	Failed       string
	InboundGroup *inboundGroup
	FromURI      string // exact From URI of our INVITE (outbound dialog)
	ToURI        string // exact To URI of our INVITE (outbound dialog)
	CreatedAt    time.Time
	LastResponse time.Time
	LastStatus   int
}

type Transport interface {
	Send(data []byte, addr *net.UDPAddr)
}

type udpTransport struct{ conn *net.UDPConn }

func (t udpTransport) Send(data []byte, addr *net.UDPAddr) {
	if addr != nil {
		t.conn.WriteToUDP(data, addr)
	}
}

type Server struct {
	cfg       Config
	transport Transport
	conn      *net.UDPConn

	mu              sync.Mutex
	pending         map[string]*Pend
	legs            map[string]*Leg
	trunks          []*Trunk
	users           map[string]GwUser
	usersMtime      time.Time
	trunksMtime     time.Time
	bindings        map[string]*net.UDPAddr
	bindingExp      map[string]time.Time
	nonceNC         map[string]string
	nonces          map[string]time.Time
	authFails       map[string][]time.Time
	cseq            int
	rtpNext         int
	registered      bool
	running         bool
	prompts         map[string][][]byte
	egressIP        string
	egressAt        time.Time
	ipv6            string
	ipv6At          time.Time
	syncActive      bool
	rtpMu           sync.Mutex
	rtpSessions     []*RTPSession
	cdr             []map[string]interface{}
	balanceCodeVal  string
	providerHostVal string
	lastBindingPing time.Time
}

func NewServer(cfg Config) *Server {
	if cfg.SipPort == 0 {
		cfg.SipPort = 5060
	}
	if cfg.LocalPort == 0 {
		cfg.LocalPort = 5060
	}
	if cfg.RtpBase == 0 {
		cfg.RtpBase = 10000
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "Groundwire/6.7.1"
	}
	if cfg.GatewayRealm == "" {
		cfg.GatewayRealm = "sip-gateway"
	}
	if cfg.UsersFile == "" {
		cfg.UsersFile = "config/users.json"
	}
	if cfg.TrunksFile == "" {
		cfg.TrunksFile = "config/trunks.json"
	}
	if cfg.SoundsDir == "" {
		cfg.SoundsDir = "sounds"
	}
	s := &Server{
		cfg: cfg, pending: map[string]*Pend{}, legs: map[string]*Leg{},
		users: map[string]GwUser{}, bindings: map[string]*net.UDPAddr{}, bindingExp: map[string]time.Time{}, nonceNC: map[string]string{},
		nonces: map[string]time.Time{}, authFails: map[string][]time.Time{},
		cseq: 100, rtpNext: cfg.RtpBase, prompts: map[string][][]byte{},
	}
	s.loadCDR()
	s.loadBindings()
	s.loadSettings()
	promptNames := []string{}
	for i := 0; i < 100; i++ {
		promptNames = append(promptNames, fmt.Sprintf("n%d", i))
	}
	for i := 0; i < 20; i++ {
		promptNames = append(promptNames, fmt.Sprintf("en-n%d", i))
	}
	for i := 20; i < 100; i += 10 {
		promptNames = append(promptNames, fmt.Sprintf("en-n%d", i))
	}
	for _, name := range append(promptNames, []string{"callback-welcome", "callback-ask-number",
		"callback-dialing", "callback-failed", "callback-invalid",
		"balance-is", "balance-error", "taka", "point", "minus",
		"minutes-left", "trunk-status", "last-call", "please-wait",
		"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
		"en-balance-is", "en-balance-error", "en-taka", "en-point", "en-minus",
		"en-minutes-left", "en-trunk-status", "en-last-call", "en-please-wait",
		"en-zero", "en-one", "en-two", "en-three", "en-four", "en-five",
		"en-six", "en-seven", "en-eight", "en-nine",
		"unlimited", "en-unlimited", "menu", "en-menu",
		"hundred", "thousand", "lakh", "poisha", "second", "seconds",
		"en-hundred", "en-thousand", "en-lakh", "en-poisha", "en-second", "en-seconds"}...) {
		if frames := LoadWavUlaw(filepath.Join(cfg.SoundsDir, name+".wav")); frames != nil {
			s.prompts[name] = frames
		}
	}
	return s
}

func (s *Server) nextCSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cseq++
	return s.cseq
}

func (s *Server) nextRtpPort() int {
	if s.cfg.SharedRTP {
		return s.cfg.LocalPort
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cfg.RtpPorts) > 0 {
		p := s.cfg.RtpPorts[s.rtpNext%len(s.cfg.RtpPorts)]
		s.rtpNext++
		return p
	}
	s.rtpNext += 2
	max := s.cfg.RtpMax
	if max == 0 {
		max = 20000
	}
	if s.rtpNext > max {
		s.rtpNext = s.cfg.RtpBase
	}
	return s.rtpNext
}

func resolveAddr(host string, port int) *net.UDPAddr {
	ip := net.ParseIP(host)
	if ip == nil {
		addrs, err := net.LookupIP(host)
		if err != nil || len(addrs) == 0 {
			return &net.UDPAddr{IP: net.IPv4zero, Port: port}
		}
		ip = addrs[0]
	}
	return &net.UDPAddr{IP: ip, Port: port}
}

// trunkAddr: trunk signaling destination. With TRUNK_PROXY set, traffic
// goes through the router relay so provider sees a BD IP; URI/From keep
// the real trunk host.
func (s *Server) trunkAddr(host string, port int) *net.UDPAddr {
	if s.cfg.TrunkProxy != "" {
		h, p, err := net.SplitHostPort(s.cfg.TrunkProxy)
		if err == nil {
			pn, _ := strconv.Atoi(p)
			return resolveAddr(h, pn)
		}
	}
	return resolveAddr(host, port)
}

func isPrivateIP(ip string) bool {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return true
	}
	a, _ := strconv.Atoi(parts[0])
	b, _ := strconv.Atoi(parts[1])
	return a == 10 || a == 127 || (a == 172 && b >= 16 && b <= 31) ||
		(a == 192 && b == 168) || (a == 100 && b >= 64 && b <= 127)
}

// SipIP: IP provider sees in Via/Contact/SDP = public egress (BD) IP.
// Detected via wget (HTTPS) to ipify — no TLS stack in the binary.
func (s *Server) SipIP() string {
	if env := os.Getenv("SIP_PUBLIC_IP"); env != "" && !isPrivateIP(env) {
		return env
	}
	s.mu.Lock()
	cached, at := s.egressIP, s.egressAt
	s.mu.Unlock()
	if cached != "" && time.Since(at) < 10*time.Minute {
		return cached
	}
	out, err := exec.Command("wget", "-qO-", "-T", "8", "https://api.ipify.org").Output()
	if err == nil {
		ip := strings.TrimSpace(string(out))
		if ip != "" && !isPrivateIP(ip) {
			s.mu.Lock()
			s.egressIP, s.egressAt = ip, time.Now()
			s.mu.Unlock()
			return ip
		}
	}
	if cached != "" {
		return cached
	}
	// fallback: local IP toward internet
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err == nil {
		defer conn.Close()
		return conn.LocalAddr().(*net.UDPAddr).IP.String()
	}
	return "127.0.0.1"
}

// GwIP: IP shown to gateway users in SDP/Contact (public IP of the relay).
func (s *Server) GwIP() string {
	if s.cfg.GwPublicIP != "" {
		return s.cfg.GwPublicIP
	}
	return s.SipIP()
}

// GwIPFor: IPv6 users see the router public IPv6 (bypasses shared IPv4).
func (s *Server) GwIPFor(addr *net.UDPAddr) string {
	if addr != nil && addr.IP != nil {
		if addr.IP.To4() == nil {
			if ip6 := s.currentIPv6(); ip6 != "" {
				return ip6
			}
		} else if addr.IP.IsPrivate() {
			// LAN user: advertise the router LAN IP or audio will not flow
			if conn, err := net.DialUDP("udp", nil, addr); err == nil {
				ip := conn.LocalAddr().(*net.UDPAddr).IP.String()
				conn.Close()
				return ip
			}
		}
	}
	return s.GwIP()
}

// GwPortFor: gateway user ke Contact/Via te j SIP port dekhabe. Tunnel mode
// (playit/SakuraFrp) e bahirer port local 5060 na, tai GW_SIP_PORT advertise
// must be used, otherwise ACK/BYE go to the wrong port. IPv6 users are direct
// ashe, tar jonno LocalPort-i thik.
func (s *Server) GwPortFor(addr *net.UDPAddr) int {
	if s.cfg.GwSipPort > 0 && (addr == nil || addr.IP == nil || addr.IP.To4() != nil) {
		return s.cfg.GwSipPort
	}
	return s.cfg.LocalPort
}

// GwRtpAdvertisePort: SDP te j RTP port dekhabe. Tunnel mode e audio
// enters via the mapped port, hence GW_RTP_PORT; local bind stays
// RtpBase e (gwUserRtpLocalPort). IPv6/direct hole asol local port.
func (s *Server) GwRtpAdvertisePort(addr *net.UDPAddr, localPort int) int {
	if s.cfg.GwRtpPort > 0 && (addr == nil || addr.IP == nil || addr.IP.To4() != nil) {
		return s.cfg.GwRtpPort
	}
	return localPort
}

// gwUserRtpLocalPort: in tunnel mode gateway-user RTP binds one fixed
// local port (RtpBase) because the tunnel forwards only that port, so
// one gateway call's audio runs at a time. Without a tunnel, the
// rotating range is used as before.
func (s *Server) gwUserRtpLocalPort() int {
	if s.cfg.SharedRTP {
		return s.cfg.LocalPort
	}
	if s.cfg.GwRtpPort > 0 {
		return s.cfg.RtpBase
	}
	return s.nextRtpPort()
}

func (s *Server) currentIPv6() string {
	s.mu.Lock()
	cached, at := s.ipv6, s.ipv6At
	s.mu.Unlock()
	if cached != "" && time.Since(at) < 60*time.Second {
		return cached
	}
	found := ""
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if ip.To4() == nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
				found = ip.String()
				break
			}
		}
		if found != "" {
			break
		}
	}
	if found == "" {
		found = s.cfg.GwPublicIP6
	}
	s.mu.Lock()
	s.ipv6, s.ipv6At = found, time.Now()
	s.mu.Unlock()
	return found
}

// newRTPSession: in shared mode the SIP socket also carries RTP (demux
// read loop); no separate port is bound.
func (s *Server) newRTPSession(port int, remoteIP string, remotePort int) (*RTPSession, error) {
	if s.cfg.SharedRTP && s.conn != nil {
		r := &RTPSession{
			conn:   s.conn,
			remote: &net.UDPAddr{IP: net.ParseIP(remoteIP), Port: remotePort},
			ssrc:   randUint32(), seq: randUint16(), ts: randUint32(),
			Port: s.cfg.LocalPort, shared: true, srv: s,
		}
		r.LastRx.Store(time.Now().Unix())
		return r, nil
	}
	return NewRTPSession(port, remoteIP, remotePort)
}

func isPrivateOrCGNAT(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsPrivate() || ip.IsLoopback() {
		return true
	}
	v4 := ip.To4()
	return v4 != nil && ((v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)))
}

func (s *Server) routeRTP(data []byte, src *net.UDPAddr) {
	// RTCP must never latch a session: foreign/VPN phones often send
	// RTCP from RTP-port+1 first, and latching to it drops all real
	// audio that follows. RTCP packet types are 192-223 in the second
	// byte. The old check (payload type >= 64) also dropped every
	// telephone-event DTMF packet (pt 101), so IVR menu keys never
	// arrived at all.
	if len(data) < 12 || (data[1] >= 192 && data[1] <= 223) {
		return
	}
	s.rtpMu.Lock()
	sessions := append([]*RTPSession{}, s.rtpSessions...)
	s.rtpMu.Unlock()
	// 1. Exact latched source.
	for _, r := range sessions {
		r.mu.Lock()
		match := r.latched && r.remote != nil && r.remote.IP.Equal(src.IP) && r.remote.Port == src.Port
		r.mu.Unlock()
		if match {
			r.handlePacket(data)
			return
		}
	}
	// 2. Media-proxy return traffic has a loopback source and belongs
	// ONLY to the trunk session (sendTo set). Latching it to an
	// unlatched user session cross-wires the call.
	if src.IP.IsLoopback() {
		for _, r := range sessions {
			r.mu.Lock()
			match := r.sendTo != nil
			if match {
				r.latched = true
			}
			r.mu.Unlock()
			if match {
				r.handlePacket(data)
				return
			}
		}
		return
	}
	// 2b. Latched to a port that never produced audio, audio now arrives
	// from the same IP on another port: re-latch (NAT port remap).
	for _, r := range sessions {
		r.mu.Lock()
		if r.latched && !r.trunk && r.sendTo == nil && r.RxPackets.Load() == 0 &&
			r.remote != nil && r.remote.IP.Equal(src.IP) && r.remote.Port != src.Port {
			r.remote = src
			r.mu.Unlock()
			r.handlePacket(data)
			return
		}
		r.mu.Unlock()
	}
	// 3. Exact IP match (user signaling IP, or direct trunk media IP).
	// A proxied trunk session never latches to a public packet.
	for _, r := range sessions {
		r.mu.Lock()
		if !r.latched && r.sendTo == nil && r.remote != nil && r.remote.IP != nil && r.remote.IP.Equal(src.IP) {
			r.remote = src
			r.latched = true
			r.mu.Unlock()
			r.handlePacket(data)
			return
		}
		r.mu.Unlock()
	}
	// 4. User RTP source IP differs from signaling IP (VPN split exit,
	// dual NAT): latch the unlatched non-trunk session. Trunk sessions
	// are excluded so user audio can never cross-wire into the trunk leg.
	for _, r := range sessions {
		r.mu.Lock()
		if !r.latched && !r.trunk && r.sendTo == nil {
			r.remote = src
			r.latched = true
			r.mu.Unlock()
			r.handlePacket(data)
			return
		}
		r.mu.Unlock()
	}
}

// ---------- trunk pool ----------

type trunkConfig struct {
	ID       string `json:"id"`
	SipHost  string `json:"sip_host"`
	SipPort  int    `json:"sip_port"`
	SipUser  string `json:"sip_user"`
	SipPass  string `json:"sip_pass"`
	MaxCalls int    `json:"max_calls"`
	Enabled  *bool  `json:"enabled"`
	ApiUser  string `json:"api_user,omitempty"`
	ApiPass  string `json:"api_pass,omitempty"`
	ApiBase  string `json:"api_base,omitempty"`
}

func (s *Server) SetTrunks(configs []trunkConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := map[string]*Trunk{}
	for _, t := range s.trunks {
		old[t.ID] = t
	}
	var list []*Trunk
	for _, c := range configs {
		id := c.ID
		if id == "" {
			id = c.SipUser + "@" + c.SipHost
		}
		t, ok := old[id]
		if !ok {
			t = &Trunk{RegCallID: NewCallID()}
		}
		t.ID, t.Host, t.User, t.Pass = id, c.SipHost, c.SipUser, c.SipPass
		t.ApiUser, t.ApiPass, t.ApiBase = c.ApiUser, c.ApiPass, c.ApiBase
		t.Port = c.SipPort
		if t.Port == 0 {
			t.Port = s.cfg.SipPort
		}
		t.MaxCalls = c.MaxCalls
		if t.MaxCalls < 1 {
			t.MaxCalls = 2
		}
		t.Enabled = c.Enabled == nil || *c.Enabled
		list = append(list, t)
	}
	if len(list) == 0 && s.cfg.SipHost != "" && s.cfg.SipUser != "" {
		t, ok := old["main"]
		if !ok {
			t = &Trunk{RegCallID: NewCallID()}
		}
		t.ID, t.Host, t.Port, t.User, t.Pass = "main", s.cfg.SipHost, s.cfg.SipPort, s.cfg.SipUser, s.cfg.SipPass
		t.MaxCalls, t.Enabled = 2, true
		list = []*Trunk{t}
	}
	s.trunks = list
	var desc []string
	for _, t := range list {
		desc = append(desc, fmt.Sprintf("%s@%s (max %d, active %d)", t.User, t.Host, t.MaxCalls, t.Active))
	}
	log.Printf("Trunk pool: %s", strings.Join(desc, ", "))
}

func (s *Server) LoadTrunksFile() bool {
	st, err := os.Stat(s.cfg.TrunksFile)
	if err != nil {
		return false
	}
	s.mu.Lock()
	changed := !st.ModTime().Equal(s.trunksMtime)
	if changed {
		s.trunksMtime = st.ModTime()
	}
	s.mu.Unlock()
	if !changed {
		return true
	}
	data, err := os.ReadFile(s.cfg.TrunksFile)
	if err != nil {
		return false
	}
	var parsed struct {
		Trunks []trunkConfig `json:"trunks"`
	}
	if json.Unmarshal(data, &parsed) == nil {
		s.SetTrunks(parsed.Trunks)
	}
	return true
}

// dedicatedTrunksLocked returns trunk SIP users reserved for an assigned
// group of gateway users. exceptUser's own assignment is not treated as
// reserved (that group member may use it, including via fallback).
func (s *Server) dedicatedTrunksLocked(exceptUser string) map[string]bool {
	out := map[string]bool{}
	for name, u := range s.users {
		if u.AssignedTrunk != "" && name != exceptUser {
			out[u.AssignedTrunk] = true
		}
	}
	return out
}

// pickPoolTrunkLocked picks the least-loaded free trunk from the shared
// pool, skipping trunks dedicated to a group exceptUser is not in.
func (s *Server) pickPoolTrunkLocked(exceptUser string) *Trunk {
	dedicated := s.dedicatedTrunksLocked(exceptUser)
	var best *Trunk
	for _, t := range s.trunks {
		if t.Enabled && !t.RelayOffline && t.Active < t.MaxCalls && !dedicated[t.User] {
			if best == nil || t.Active < best.Active {
				best = t
			}
		}
	}
	return best
}

// PickTrunk picks from the shared pool only: trunks assigned to a group
// are reserved for its members and never used here (callback, dial-two).
func (s *Server) PickTrunk() *Trunk {
	s.LoadUsers()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pickPoolTrunkLocked("")
}

// PickTrunkForUser routes a gateway user's call. A user with an assigned
// trunk uses only that trunk; if it is busy, disabled, or missing the
// call fails (nil) unless AllowFallback is set, in which case the shared
// pool is used. Shared-pool users never get a dedicated trunk.
func (s *Server) PickTrunkForUser(username string, u GwUser) *Trunk {
	s.LoadUsers()
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.AssignedTrunk == "" {
		return s.pickPoolTrunkLocked(username)
	}
	for _, t := range s.trunks {
		if t.User == u.AssignedTrunk && t.Enabled && !t.RelayOffline && t.Active < t.MaxCalls {
			return t
		}
	}
	if u.AllowFallback {
		return s.pickPoolTrunkLocked(username)
	}
	return nil
}

// gatewayRelayOffline reports whether a failed trunk pick is because the
// router relay is offline, for an accurate log line. The user still gets
// a plain 503 Service Unavailable either way.
func (s *Server) gatewayRelayOffline(username string, u GwUser) bool {
	if s.cfg.TrunkProxy == "" {
		return false
	}
	s.LoadUsers()
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.AssignedTrunk != "" && !u.AllowFallback {
		for _, t := range s.trunks {
			if t.User == u.AssignedTrunk {
				return t.RelayOffline
			}
		}
		return false
	}
	dedicated := s.dedicatedTrunksLocked(username)
	eligible, offline := 0, 0
	for _, t := range s.trunks {
		if !t.Enabled || dedicated[t.User] {
			continue
		}
		if u.AssignedTrunk != "" && t.User == u.AssignedTrunk {
			continue // fallback pool only
		}
		eligible++
		if t.RelayOffline {
			offline++
		}
	}
	if u.AssignedTrunk != "" {
		for _, t := range s.trunks {
			if t.User == u.AssignedTrunk && t.RelayOffline {
				return eligible == 0 || offline == eligible
			}
		}
		return false
	}
	return eligible > 0 && offline == eligible
}

// matchDestPrefix reports whether dest (already normalized, e.g.
// +8801...) matches a user-entered prefix in any common form:
// +8801, 8801, 01, 096, 16, ...
func matchDestPrefix(dest, prefix string) bool {
	p := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(prefix))
	if p == "" {
		return false
	}
	candidates := []string{dest, strings.TrimPrefix(dest, "+")}
	if strings.HasPrefix(dest, "+880") {
		candidates = append(candidates, "0"+strings.TrimPrefix(dest, "+880"))
	}
	for _, c := range candidates {
		if strings.HasPrefix(c, p) || strings.HasPrefix(c, strings.TrimPrefix(p, "+")) {
			return true
		}
	}
	return false
}

func splitPrefixes(list string) []string {
	var out []string
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// destBlocked applies the per-user prefix rules. Blocked prefixes win
// over everything (including free numbers). If AllowedPrefixes is set,
// the destination must match one of them.
func destBlocked(u GwUser, dest string) bool {
	for _, p := range splitPrefixes(u.BlockedPrefixes) {
		if matchDestPrefix(dest, p) {
			return true
		}
	}
	allowed := splitPrefixes(u.AllowedPrefixes)
	if len(allowed) == 0 {
		return false
	}
	for _, p := range allowed {
		if matchDestPrefix(dest, p) {
			return false
		}
	}
	return true
}

func (s *Server) releasePendSlot(p *Pend) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Counted && p.Trunk != nil {
		if p.Trunk.Active > 0 {
			p.Trunk.Active--
		}
		p.Counted = false
	}
}

func (s *Server) releaseLegSlot(l *Leg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l != nil && l.Counted && l.Trunk != nil {
		if l.Trunk.Active > 0 {
			l.Trunk.Active--
		}
		l.Counted = false
	}
}

// reconcileTrunkActive recomputes each trunk's Active from the counted
// pendings and legs that actually exist. This heals any slot leak (for
// example Active=2 with no calls after a router outage) instead of
// leaving the trunk permanently "busy".
func (s *Server) reconcileTrunkActive(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[*Trunk]int{}
	for _, p := range s.pending {
		if p.Counted && p.Trunk != nil {
			counts[p.Trunk]++
		}
	}
	for _, l := range s.legs {
		if l.Counted && l.Trunk != nil {
			counts[l.Trunk]++
		}
	}
	for _, t := range s.trunks {
		if now.Before(t.slotTransitionUntil) {
			continue
		}
		if t.Active != counts[t] {
			log.Printf("Trunk %s active slots reconciled: %d -> %d", t.User, t.Active, counts[t])
			t.Active = counts[t]
		}
	}
}

// expireStaleInvites fails outbound INVITEs that got no response at all
// (router/relay down) or only a 100 Trying with no progress. Without
// this the pending entry and its trunk slot leak forever, which is how
// Active stayed at 2 with no active calls after the 19 Dec outage.
// Gateway users get 503 Service Unavailable.
func (s *Server) expireStaleInvites(now time.Time) {
	type staleInvite struct {
		callID string
		pend   *Pend
	}
	var stale []staleInvite
	s.mu.Lock()
	for callID, p := range s.pending {
		if !p.Counted || p.CreatedAt.IsZero() {
			continue
		}
		switch p.Type {
		case "gateway-trunk", "callback", "dial", "calltwo-a", "calltwo-b":
		default:
			continue
		}
		noResponse := p.LastResponse.IsZero() && now.Sub(p.CreatedAt) >= inviteNoResponseTimeout
		stuckTrying := p.LastStatus == 100 && now.Sub(p.CreatedAt) >= inviteTryingTimeout
		if noResponse || stuckTrying {
			// Claim atomically so a racing final response cannot also
			// process this pending entry.
			delete(s.pending, callID)
			stale = append(stale, staleInvite{callID, p})
		}
	}
	s.mu.Unlock()
	for _, st := range stale {
		p := st.pend
		// Best-effort CANCEL in case the INVITE did reach the provider
		// and only the response path is broken. SendCancel looks the
		// pending entry up, so briefly restore it.
		s.mu.Lock()
		s.pending[st.callID] = p
		s.mu.Unlock()
		s.SendCancel(st.callID, "")
		s.mu.Lock()
		if s.pending[st.callID] == p {
			delete(s.pending, st.callID)
		}
		s.mu.Unlock()
		s.releasePendSlot(p)
		trunkUser := "?"
		if p.Trunk != nil {
			trunkUser = p.Trunk.User
			// A silent INVITE is a strong relay-down signal: check
			// registration health now instead of waiting for the
			// next refresh. REGISTER itself still stops after two
			// unanswered attempts.
			s.mu.Lock()
			if s.cfg.TrunkProxy != "" && !p.Trunk.RelayOffline && p.Trunk.regPendingSince.IsZero() {
				p.Trunk.nextRegisterAt = now
			}
			s.mu.Unlock()
		}
		log.Printf("INVITE (%s -> %s via trunk %s) timed out with no response — slot released, relay may be offline", p.Type, p.Dest, trunkUser)
		if p.Type == "gateway-trunk" && p.UserLeg != nil {
			userLeg := p.UserLeg
			s.mu.Lock()
			_, alive := s.legs[userLeg.CallID]
			if alive {
				delete(s.legs, userLeg.CallID)
			}
			s.mu.Unlock()
			if alive && userLeg.InviteMsg != nil {
				s.transport.Send(BuildResponse(userLeg.InviteMsg, 503, "Service Unavailable",
					s.GwIPFor(userLeg.Addr), s.GwPortFor(userLeg.Addr), userLeg.LocalTag, nil, nil), userLeg.Addr)
				log.Printf("Gateway call %s -> %s: relay offline/no response — Service Unavailable", userLeg.RemoteUser, p.Dest)
			}
		}
		if p.Pair != nil && p.Pair.Failed == "" {
			p.Pair.Failed = "503 Service Unavailable"
		}
	}
}

// ---------- REGISTER ----------

// Register sends one REGISTER attempt. When the router relay is marked
// offline it sends nothing at all: Rafi's order is that a powered-off
// router must not be hammered with registration attempts. Recovery is
// detected by the once-a-minute OPTIONS probe instead.
func (s *Server) Register(trunk *Trunk, authHeader string) bool {
	s.mu.Lock()
	if len(s.trunks) == 0 {
		s.mu.Unlock()
		s.SetTrunks(nil)
		s.mu.Lock()
	}
	if trunk == nil && len(s.trunks) > 0 {
		trunk = s.trunks[0]
	}
	if trunk != nil && s.cfg.TrunkProxy != "" && trunk.RelayOffline {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	if trunk == nil {
		return false
	}
	uri := fmt.Sprintf("sip:%s:%d", trunk.Host, trunk.Port)
	cseq := s.nextCSeq()
	extra := []string{"Expires: 3600"}
	req := Build("REGISTER", uri, BuildOpts{
		LocalIP: s.SipIP(), LocalPort: s.cfg.LocalPort,
		FromUser: trunk.User, FromHost: trunk.Host,
		ToUser: trunk.User, ToHost: trunk.Host,
		CallID: trunk.RegCallID, CSeq: cseq, Branch: NewBranch(),
		ContactUser: trunk.User, AuthHeader: authHeader, AuthName: trunk.regAuthName, Extra: extra,
		UserAgent: s.cfg.UserAgent,
	})
	now := time.Now()
	s.mu.Lock()
	// Re-check under the lock that owns the state: the relay may have
	// been marked offline while the request was being built.
	if s.cfg.TrunkProxy != "" && trunk.RelayOffline {
		s.mu.Unlock()
		return false
	}
	s.pending[trunk.RegCallID] = &Pend{Type: "register", CSeq: cseq, Trunk: trunk, CreatedAt: now}
	trunk.regPendingSince = now
	trunk.LastRegAt = now
	trunk.LastRegError = ""
	trunk.nextRegisterAt = now.Add(registerRefreshInterval)
	s.mu.Unlock()
	s.transport.Send(req, s.trunkAddr(trunk.Host, trunk.Port))
	log.Printf("REGISTER attempt: %s@%s via %s", trunk.User, trunk.Host, uri)
	return true
}

// trunkByUserLocked finds a trunk by SIP user. Caller holds s.mu.
func (s *Server) trunkByUserLocked(user string) *Trunk {
	for _, t := range s.trunks {
		if t.User == user {
			return t
		}
	}
	return nil
}

// noteTrunkResponse records that the relay/provider answered something
// for this trunk: the router is reachable again. Caller does not hold
// s.mu. Returns true when the trunk had been marked relay-offline.
func (s *Server) noteTrunkResponse(trunk *Trunk) bool {
	if trunk == nil {
		return false
	}
	s.mu.Lock()
	wasOffline := trunk.RelayOffline
	trunk.RelayOffline = false
	trunk.RelayLastSeen = time.Now()
	trunk.regMisses = 0
	trunk.regPendingSince = time.Time{}
	if trunk.probeCallID != "" {
		delete(s.pending, trunk.probeCallID)
		trunk.probeCallID = ""
	}
	s.mu.Unlock()
	if wasOffline {
		log.Printf("Relay back online for trunk %s — resuming REGISTER", trunk.User)
	}
	return wasOffline
}

func (s *Server) handleRegisterResponse(msg *SipMessage, trunk *Trunk) {
	if trunk == nil {
		// Late response after the pending entry timed out: identify the
		// trunk from the dialog user instead of guessing the first one.
		user := UriUser(msg.Get("to"))
		if user == "" {
			user = UriUser(msg.Get("from"))
		}
		s.mu.Lock()
		trunk = s.trunkByUserLocked(user)
		s.mu.Unlock()
	}
	if trunk == nil {
		return
	}
	// Any response proves the relay path works.
	s.noteTrunkResponse(trunk)
	s.mu.Lock()
	if p := s.pending[msg.Get("call-id")]; p != nil && p.Type == "register" {
		delete(s.pending, msg.Get("call-id"))
	}
	s.mu.Unlock()
	s.mu.Lock()
	trunk.LastRegCode = msg.StatusCode
	trunk.LastRegAt = time.Now()
	s.mu.Unlock()
	log.Printf("REGISTER response for %s@%s: %d %s", trunk.User, trunk.Host, msg.StatusCode, msg.Reason)
	switch msg.StatusCode {
	case 401, 407:
		auth := ParseAuth(msg.Get("www-authenticate"))
		if auth["nonce"] == "" {
			auth = ParseAuth(msg.Get("proxy-authenticate"))
		}
		if auth["nonce"] == "" {
			s.mu.Lock()
			trunk.Registered = false
			trunk.LastRegError = "provider sent auth challenge without nonce"
			trunk.nextRegisterAt = time.Now().Add(registerRefreshInterval)
			s.mu.Unlock()
			log.Printf("REGISTER failed for %s@%s: auth challenge without nonce", trunk.User, trunk.Host)
			return
		}
		uri := fmt.Sprintf("sip:%s:%d", trunk.Host, trunk.Port)
		hdr := DigestResponse(trunk.User, trunk.Pass, auth["realm"], auth["nonce"], "REGISTER", uri)
		trunk.regAuthName = authName(msg)
		s.Register(trunk, hdr)
	case 200:
		s.mu.Lock()
		trunk.Registered = true
		trunk.LastRegError = ""
		trunk.nextRegisterAt = time.Now().Add(registerRefreshInterval)
		s.registered = false
		for _, t := range s.trunks {
			if t.Registered {
				s.registered = true
			}
		}
		s.mu.Unlock()
		log.Printf("REGISTERED ✓ %s@%s", trunk.User, trunk.Host)
	default:
		s.mu.Lock()
		trunk.Registered = false
		trunk.LastRegError = fmt.Sprintf("provider replied %d %s", msg.StatusCode, msg.Reason)
		trunk.nextRegisterAt = time.Now().Add(registerRefreshInterval)
		s.mu.Unlock()
		log.Printf("REGISTER failed for %s@%s: %d %s (retry in %s)", trunk.User, trunk.Host, msg.StatusCode, msg.Reason, registerRefreshInterval)
	}
}

// sendRelayProbe sends a single plain unauthenticated OPTIONS through
// the router relay. It carries no credentials at all: generic probe
// From/To/Contact, no trunk username, no password, no Authorization
// header, and it is not a REGISTER. It is the only traffic sent toward
// a relay-offline trunk, at most once a minute; any SIP response to it
// resumes REGISTER immediately.
func (s *Server) sendRelayProbe(trunk *Trunk, now time.Time) {
	callID := NewCallID()
	cseq := s.nextCSeq()
	uri := fmt.Sprintf("sip:%s:%d", trunk.Host, trunk.Port)
	req := Build("OPTIONS", uri, BuildOpts{
		LocalIP: s.SipIP(), LocalPort: s.cfg.LocalPort,
		FromUser: "probe", FromHost: trunk.Host,
		ToUser: "probe", ToHost: trunk.Host,
		CallID: callID, CSeq: cseq, Branch: NewBranch(),
		ContactUser: "probe", UserAgent: s.cfg.UserAgent,
	})
	s.mu.Lock()
	if trunk.probeCallID != "" {
		delete(s.pending, trunk.probeCallID)
	}
	trunk.probeCallID = callID
	trunk.nextProbeAt = now.Add(relayProbeInterval)
	s.pending[callID] = &Pend{Type: "options", CSeq: cseq, Trunk: trunk, CreatedAt: now}
	s.mu.Unlock()
	s.transport.Send(req, s.trunkAddr(trunk.Host, trunk.Port))
	log.Printf("Relay probe OPTIONS sent for trunk %s (relay offline, no REGISTER attempts)", trunk.User)
}

func (s *Server) handleOptionsResponse(msg *SipMessage, pend *Pend) {
	// The probe is generic and credential-free, so the pending Call-ID
	// is the only way to tie a response back to a trunk.
	if pend == nil || pend.Trunk == nil {
		return
	}
	trunk := pend.Trunk
	s.noteTrunkResponse(trunk)
	s.mu.Lock()
	delete(s.pending, msg.Get("call-id"))
	trunk.nextRegisterAt = time.Time{}
	s.mu.Unlock()
	// Relay answered: register again right away.
	s.Register(trunk, "")
}

// registerTick drives REGISTER refresh, no-response detection, and the
// offline OPTIONS probe. It runs once a second from registerLoop.
func (s *Server) registerTick(now time.Time) {
	if !s.syncActive {
		s.LoadTrunksFile()
	}
	s.mu.Lock()
	trunks := append([]*Trunk{}, s.trunks...)
	s.mu.Unlock()
	if len(trunks) == 0 {
		s.SetTrunks(nil)
		s.mu.Lock()
		trunks = append([]*Trunk{}, s.trunks...)
		s.mu.Unlock()
	}
	for _, t := range trunks {
		if !t.Enabled || t.Host == "" || t.User == "" {
			continue
		}
		if s.cfg.TrunkProxy == "" {
			s.mu.Lock()
			if !t.regPendingSince.IsZero() && now.Sub(t.regPendingSince) >= registerResponseTimeout {
				t.regPendingSince = time.Time{}
				t.Registered = false
				t.LastRegError = "no response from provider; check provider host, port and network"
				t.LastRegAt = now
				t.nextRegisterAt = now.Add(registerRefreshInterval)
				s.mu.Unlock()
				log.Printf("REGISTER failed for %s@%s: no response (retry in %s)", t.User, t.Host, registerRefreshInterval)
				continue
			}
			due := !t.nextRegisterAt.After(now) && t.regPendingSince.IsZero()
			s.mu.Unlock()
			if due {
				s.Register(t, "")
			}
			continue
		}
		s.mu.Lock()
		if t.RelayOffline {
			probeDue := !t.nextProbeAt.After(now)
			s.mu.Unlock()
			if probeDue {
				s.sendRelayProbe(t, now)
			}
			continue
		}
		if !t.regPendingSince.IsZero() {
			if now.Sub(t.regPendingSince) < registerResponseTimeout {
				s.mu.Unlock()
				continue
			}
			// No response to this REGISTER attempt.
			t.regPendingSince = time.Time{}
			t.regMisses++
			misses := t.regMisses
			if p := s.pending[t.RegCallID]; p != nil && p.Type == "register" {
				delete(s.pending, t.RegCallID)
			}
			if misses >= 2 {
				t.RelayOffline = true
				t.Registered = false
				t.LastRegError = "no response from provider via relay (2 attempts); check provider host and relay"
				t.LastRegAt = now
				t.nextProbeAt = now.Add(relayProbeInterval)
			} else {
				t.LastRegError = "no response from provider via relay (attempt 1/2)"
				t.LastRegAt = now
				t.nextRegisterAt = now // one immediate retry, then stop
			}
			s.mu.Unlock()
			if misses >= 2 {
				log.Printf("Relay offline for trunk %s: 2 REGISTER attempts got no response — stopping REGISTER, probing with OPTIONS every %s; users get Service Unavailable", t.User, relayProbeInterval)
				continue
			}
			log.Printf("REGISTER for trunk %s got no response (%d/2) — retrying once", t.User, misses)
			s.Register(t, "")
			continue
		}
		due := !t.nextRegisterAt.After(now)
		s.mu.Unlock()
		if due {
			s.Register(t, "")
		}
	}
}

// ---------- outgoing INVITE ----------

func (s *Server) Invite(dest, kind string, trunk *Trunk) string {
	if trunk == nil {
		trunk = s.PickTrunk()
	}
	if trunk == nil {
		s.mu.Lock()
		none := len(s.trunks) == 0
		s.mu.Unlock()
		if none {
			s.SetTrunks(nil)
			trunk = s.PickTrunk()
		}
	}
	if trunk == nil {
		log.Printf("INVITE %s: no free trunk available", dest)
		return ""
	}
	s.mu.Lock()
	relayOffline := trunk.RelayOffline
	s.mu.Unlock()
	if relayOffline {
		log.Printf("INVITE %s: relay offline for trunk %s — Service Unavailable", dest, trunk.User)
		return ""
	}
	rtpPort := s.nextRtpPort()
	callID := NewCallID()
	cseq := s.nextCSeq()
	branch := NewBranch()
	fromTag := NewTag()
	localIP := s.SipIP()
	fromURI := fmt.Sprintf("sip:%s@%s", trunk.User, trunk.Host)
	toURI := fmt.Sprintf("sip:%s@%s", dest, trunk.Host)
	req := Build("INVITE", fmt.Sprintf("sip:%s@%s:%d", dest, trunk.Host, trunk.Port), BuildOpts{
		LocalIP: localIP, LocalPort: s.cfg.LocalPort,
		FromUser: trunk.User, FromHost: trunk.Host,
		ToUser: dest, ToHost: trunk.Host, FromURI: fromURI, ToURI: toURI,
		CallID: callID, CSeq: cseq, Branch: branch,
		ContactUser: trunk.User, Body: SdpOffer(localIP, rtpPort),
		FromTag: fromTag, UserAgent: s.cfg.UserAgent,
	})
	s.mu.Lock()
	if trunk.RelayOffline || !trunk.Enabled || trunk.Active >= trunk.MaxCalls {
		s.mu.Unlock()
		log.Printf("INVITE %s: trunk %s busy/offline (active %d/%d)", dest, trunk.User, trunk.Active, trunk.MaxCalls)
		return ""
	}
	trunk.Active++
	active := trunk.Active
	s.pending[callID] = &Pend{Type: kind, CSeq: cseq, RTPPort: rtpPort, Dest: dest,
		FromTag: fromTag, Branch: branch, Trunk: trunk, Counted: true, CreatedAt: time.Now(),
		FromURI: fromURI, ToURI: toURI}
	s.mu.Unlock()
	s.transport.Send(req, s.trunkAddr(trunk.Host, trunk.Port))
	log.Printf("INVITE (%s) -> %s via trunk %s (active %d/%d)", kind, dest, trunk.User, active, trunk.MaxCalls)
	return callID
}

// ---------- hangup: BYE / CANCEL / teardown ----------

func authName(msg *SipMessage) string {
	if msg.StatusCode == 407 || msg.Get("proxy-authenticate") != "" {
		return "Proxy-Authorization"
	}
	return "Authorization"
}

func (s *Server) SendBye(leg *Leg, authHeader string) {
	s.sendByeAuth(leg, authHeader, "")
}

func (s *Server) sendByeAuth(leg *Leg, authHeader, name string) {
	// Per-dialog CSeq: INVITE CSeq + 1. A global counter jumping far
	// ahead is RFC-legal but strict stacks may not match the dialog.
	cseq := leg.CSeq + 1
	if leg.CSeq == 0 {
		cseq = s.nextCSeq()
	}
	localIP := s.SipIP()
	localPort := s.cfg.LocalPort
	if leg.Kind == "gateway-user" || leg.Inbound {
		localIP = s.GwIPFor(leg.Addr)
		localPort = s.GwPortFor(leg.Addr)
	}
	plain := leg.Kind == "gateway-user"
	branch := NewBranch()
	if plain {
		branch = NewPlainBranch()
	}
	req := Build("BYE", leg.RemoteURI, BuildOpts{
		Plain:   plain,
		LocalIP: localIP, LocalPort: localPort,
		FromUser: leg.LocalUser, FromHost: leg.LocalHost,
		ToUser: leg.RemoteUser, ToHost: leg.RemoteHost,
		FromURI: leg.LocalURI, ToURI: leg.RemoteDialogURI,
		CallID: leg.CallID, CSeq: cseq, Branch: branch,
		FromTag: leg.LocalTag, ToTag: leg.RemoteTag,
		AuthHeader: authHeader, AuthName: name, UserAgent: s.cfg.UserAgent,
		Route: leg.RouteSet,
	})
	s.mu.Lock()
	s.pending[leg.CallID] = &Pend{Type: "bye", Leg: leg, Dest: leg.Dest, CSeq: cseq,
		FromTag: leg.LocalTag, ToTag: leg.RemoteTag, Trunk: leg.Trunk}
	s.mu.Unlock()
	addr := leg.Addr
	if addr == nil && leg.Trunk != nil {
		addr = s.trunkAddr(leg.Trunk.Host, leg.Trunk.Port)
	}
	// Dual destination for trunk legs (reference-proven on provider):
	// dialog address AND trunk server address via the relay proxy.
	// Direct-to-Contact from server would expose the Poland IP and
	// fail the BD-IP gate, so the second copy goes through the proxy.
	dests := []*net.UDPAddr{addr}
	// Only trunk-side legs get the second copy. A gateway-user/IVR
	// BYE copied to provider earns an Asterisk "400 Malformed topmost
	// Via header" which cleared the pending entry and stopped BYE
	// retransmission to the phone, so auto-cut never landed.
	if leg.Trunk != nil && leg.Kind != "gateway-user" {
		if pa := s.trunkAddr(leg.Trunk.Host, leg.Trunk.Port); pa != nil &&
			(addr == nil || pa.String() != addr.String()) {
			dests = append(dests, pa)
		}
	}
	for _, d := range dests {
		s.transport.Send(req, d)
	}
	log.Printf("BYE sent (%s -> %s) uri=%s route=%v from=<%s> to=<%s>", leg.Kind, leg.Dest, leg.RemoteURI, leg.RouteSet, leg.LocalURI, leg.RemoteDialogURI)
	log.Printf("SIP-TRACE out BYE: %s", TraceHeaders(req))
	// UDP BYE loss leaves the other side in a zombie call (foreign/VPN
	// paths especially): retransmit until its 200 OK clears the pending.
	go func() {
		for _, wait := range []time.Duration{time.Second, 1500 * time.Millisecond, 2 * time.Second, 3 * time.Second, 4 * time.Second} {
			time.Sleep(wait)
			s.mu.Lock()
			p := s.pending[leg.CallID]
			alive := p != nil && p.Type == "bye" && p.CSeq == cseq
			s.mu.Unlock()
			if !alive {
				return
			}
			for _, d := range dests {
				s.transport.Send(req, d)
			}
			log.Printf("BYE retransmit (%s -> %s)", leg.Kind, leg.Dest)
		}
	}()
}

func (s *Server) SendCancel(callID, authHeader string) {
	s.mu.Lock()
	pend := s.pending[callID]
	s.mu.Unlock()
	if pend == nil || pend.Type == "bye" || pend.Type == "register" {
		return
	}
	trunk := pend.Trunk
	if trunk == nil {
		return
	}
	req := Build("CANCEL", fmt.Sprintf("sip:%s@%s:%d", pend.Dest, trunk.Host, trunk.Port), BuildOpts{
		LocalIP: s.SipIP(), LocalPort: s.cfg.LocalPort,
		FromUser: trunk.User, FromHost: trunk.Host,
		ToUser: pend.Dest, ToHost: trunk.Host,
		FromURI: pend.FromURI, ToURI: pend.ToURI,
		CallID: callID, CSeq: pend.CSeq, Branch: pend.Branch,
		FromTag: pend.FromTag, ToTag: pend.ToTag,
		AuthHeader: authHeader, UserAgent: s.cfg.UserAgent,
	})
	s.transport.Send(req, s.trunkAddr(trunk.Host, trunk.Port))
	log.Printf("CANCEL sent (%s -> %s)", pend.Type, pend.Dest)
}

func (s *Server) recordUsage(leg *Leg) {
	s.mu.Lock()
	if leg.Kind != "gateway-user" || !leg.Answered || leg.StartedAt.IsZero() || leg.UsageCounted {
		s.mu.Unlock()
		return
	}
	leg.UsageCounted = true
	s.mu.Unlock()
	dur := int64(time.Since(leg.StartedAt).Seconds())
	usage := dur
	if leg.Inbound {
		usage = 0 // inbound call: user minutes are never deducted
	} else if freeDest(leg.Dest) {
		usage = 0 // free number: zero minutes deducted
	}
	users := s.LoadUsers()
	if u, ok := users[leg.RemoteUser]; ok {
		u.UsedSeconds += usage
		users[leg.RemoteUser] = u
		s.saveUsersFile(users)
	}
	trunkName := ""
	if leg.Peer != nil && leg.Peer.Trunk != nil {
		trunkName = leg.Peer.Trunk.User
	}
	direction := "outbound"
	if leg.Inbound {
		direction = "inbound"
	}
	s.mu.Lock()
	s.cdr = append([]map[string]interface{}{{
		"user": leg.RemoteUser, "dest": leg.Dest, "trunk": trunkName, "direction": direction,
		"started_at": leg.StartedAt.UTC().Format(time.RFC3339),
		"start":      leg.StartedAt.UTC().Format("15:04:05"), "date": leg.StartedAt.UTC().Format("2006-01-02"),
		"duration_sec": dur,
	}}, s.cdr...)
	if len(s.cdr) > 200 {
		s.cdr = s.cdr[:200]
	}
	cdrCopy := append([]map[string]interface{}{}, s.cdr...)
	s.mu.Unlock()
	s.saveCDR(cdrCopy)
	log.Printf("CDR %s -> %s %ds", leg.RemoteUser, leg.Dest, dur)
}

func (s *Server) TeardownLeg(leg *Leg) {
	s.mu.Lock()
	if leg.tornDown {
		s.mu.Unlock()
		return
	}
	leg.tornDown = true
	if leg.Peer != nil {
		leg.Peer.tornDown = true
	}
	s.mu.Unlock()
	s.recordUsage(leg)
	if leg.Peer != nil {
		s.recordUsage(leg.Peer)
	}
	if leg.RTP != nil {
		log.Printf("RTP stats leg %s rx=%d tx=%d remote=%v latched=%v", leg.Kind, leg.RTP.RxPackets.Load(), leg.RTP.TxPackets.Load(), leg.RTP.remote, leg.RTP.latched)
	}
	if leg.Peer != nil && leg.Peer.RTP != nil {
		log.Printf("RTP stats peer %s rx=%d tx=%d remote=%v latched=%v", leg.Peer.Kind, leg.Peer.RTP.RxPackets.Load(), leg.Peer.RTP.TxPackets.Load(), leg.Peer.RTP.remote, leg.Peer.RTP.latched)
	}
	peer := leg.Peer
	leg.Peer = nil
	s.releaseLegSlot(leg)
	if peer != nil {
		peer.Peer = nil
		s.releaseLegSlot(peer)
		s.mu.Lock()
		delete(s.legs, peer.CallID)
		s.mu.Unlock()
		if peer.RTP != nil {
			peer.RTP.Stop()
		}
		if peer.Answered {
			s.SendBye(peer, "")
		}
	}
	// CANCEL still-ringing INVITEs of the same pair
	pair := leg.Pair
	if pair == nil && peer != nil {
		pair = peer.Pair
	}
	if pair != nil {
		s.mu.Lock()
		var ringing []string
		for cid, p := range s.pending {
			if p.Pair == pair && (p.Type == "calltwo-a" || p.Type == "calltwo-b") {
				ringing = append(ringing, cid)
			}
		}
		s.mu.Unlock()
		for _, cid := range ringing {
			s.SendCancel(cid, "")
		}
	}
	s.mu.Lock()
	delete(s.legs, leg.CallID)
	s.mu.Unlock()
	if leg.RTP != nil {
		leg.RTP.Stop()
	}
}

func (s *Server) handleAck(msg *SipMessage, addr *net.UDPAddr) {
	log.Printf("ACK received call-id=%s from=%s cseq=%s", msg.Get("call-id"), addr, msg.Get("cseq"))
	s.mu.Lock()
	if leg := s.legs[msg.Get("call-id")]; leg != nil {
		leg.Acked = true
	}
	s.mu.Unlock()
}

func (s *Server) handleBye(msg *SipMessage, addr *net.UDPAddr) {
	s.mu.Lock()
	leg := s.legs[msg.Get("call-id")]
	delete(s.legs, msg.Get("call-id"))
	s.mu.Unlock()
	name := "unknown"
	if leg != nil {
		name = leg.RemoteURI
	}
	log.Printf("BYE received (call-id %s, leg %s)", msg.Get("call-id"), name)
	s.transport.Send(BuildResponse(msg, 200, "OK", s.SipIP(), s.cfg.LocalPort, NewTag(), nil, nil), addr)
	if leg != nil && leg.Kind == "inbound-trunk" && !leg.Answered && leg.InboundGroup != nil {
		s.abortInboundGroup(leg, 0)
		return
	}
	if leg != nil && leg.Inbound && !leg.Answered && leg.InboundGroup != nil {
		s.inboundMemberGone(leg)
		return
	}
	if leg != nil {
		s.TeardownLeg(leg)
	}
}

// ---------- outgoing responses ----------

func (s *Server) resendWithAuth(msg *SipMessage, pend *Pend, addr *net.UDPAddr, method string) {
	auth := ParseAuth(msg.Get("www-authenticate"))
	if auth["nonce"] == "" {
		auth = ParseAuth(msg.Get("proxy-authenticate"))
	}
	if auth["nonce"] == "" {
		return
	}
	trunk := pend.Trunk
	if trunk == nil && pend.Leg != nil {
		trunk = pend.Leg.Trunk
	}
	if trunk == nil {
		return
	}
	callID := msg.Get("call-id")
	if method == "BYE" && pend.Leg != nil {
		hdr := DigestResponse(trunk.User, trunk.Pass, auth["realm"], auth["nonce"], "BYE", pend.Leg.RemoteURI)
		s.sendByeAuth(pend.Leg, hdr, authName(msg))
		return
	}
	uri := fmt.Sprintf("sip:%s@%s:%d", pend.Dest, trunk.Host, trunk.Port)
	hdr := DigestResponse(trunk.User, trunk.Pass, auth["realm"], auth["nonce"], method, uri)
	if method == "CANCEL" {
		s.SendCancel(callID, hdr)
		return
	}
	localIP := s.SipIP()
	s.mu.Lock()
	pend.CSeq = s.cseq + 1
	s.cseq++
	pend.Branch = NewBranch()
	cseq, branch := pend.CSeq, pend.Branch
	s.mu.Unlock()
	req := Build("INVITE", uri, BuildOpts{
		LocalIP: localIP, LocalPort: s.cfg.LocalPort,
		FromUser: trunk.User, FromHost: trunk.Host,
		ToUser: pend.Dest, ToHost: trunk.Host,
		FromURI: pend.FromURI, ToURI: pend.ToURI,
		CallID: callID, CSeq: cseq, Branch: branch,
		ContactUser: trunk.User, Body: SdpOffer(localIP, pend.RTPPort),
		AuthHeader: hdr, AuthName: authName(msg), FromTag: pend.FromTag, UserAgent: s.cfg.UserAgent,
	})
	s.transport.Send(req, addr)
}

func (s *Server) sendAck(msg *SipMessage, pend *Pend, addr *net.UDPAddr) {
	trunk := pend.Trunk
	if trunk == nil {
		return
	}
	uri := fmt.Sprintf("sip:%s@%s:%d", pend.Dest, trunk.Host, trunk.Port)
	if msg.StatusCode >= 200 && msg.StatusCode < 300 {
		if cu := ContactURI(msg); cu != "" {
			uri = cu
		}
	}
	fromURI, toURI := pend.FromURI, pend.ToURI
	if fromURI == "" {
		fromURI = HeaderURI(msg.Get("from"))
	}
	if toURI == "" {
		toURI = HeaderURI(msg.Get("to"))
	}
	req := Build("ACK", uri, BuildOpts{
		LocalIP: s.SipIP(), LocalPort: s.cfg.LocalPort,
		FromUser: trunk.User, FromHost: trunk.Host,
		ToUser: pend.Dest, ToHost: trunk.Host, FromURI: fromURI, ToURI: toURI,
		CallID: msg.Get("call-id"), CSeq: pend.CSeq, Branch: NewBranch(),
		FromTag: pend.FromTag, ToTag: pend.ToTag, UserAgent: s.cfg.UserAgent,
		Route: RouteSetForDialog(msg, false),
	})
	s.transport.Send(req, addr)
}

// attachMediaProxy routes trunk RTP through the router relay so provider
// media sees a BD IP, and tells the forwarder the media target.
func (s *Server) attachMediaProxy(rtp *RTPSession, remoteIP string, remotePort int) {
	if s.cfg.TrunkMediaProxy == "" || s.conn == nil {
		return
	}
	h, p, err := net.SplitHostPort(s.cfg.TrunkMediaProxy)
	if err != nil {
		return
	}
	pn, _ := strconv.Atoi(p)
	proxy := resolveAddr(h, pn)
	rtp.mu.Lock()
	rtp.sendTo = proxy
	rtp.trunk = true
	rtp.mu.Unlock()
	s.conn.WriteToUDP([]byte(fmt.Sprintf("SIPMEDIA %s %d", remoteIP, remotePort)), proxy)
}

func (s *Server) makeLeg(msg *SipMessage, pend *Pend, remoteIP string, remotePort int, addr *net.UDPAddr) *Leg {
	trunk := pend.Trunk
	rtp, err := s.newRTPSession(pend.RTPPort, remoteIP, remotePort)
	if rtp != nil {
		rtp.Kind = "trunk"
	}
	if err != nil {
		log.Printf("RTP bind %d failed: %v", pend.RTPPort, err)
	}
	if rtp != nil {
		rtp.trunk = true
		s.attachMediaProxy(rtp, remoteIP, remotePort)
	}
	if rtp != nil {
		rtp.Start()
	}
	leg := &Leg{
		CallID: msg.Get("call-id"), Dest: pend.Dest, Addr: addr, Kind: pend.Type,
		LocalTag: pend.FromTag, RemoteTag: pend.ToTag,
		Answered: true, Pair: pend.Pair, CSeq: pend.CSeq,
		Trunk: trunk, Counted: pend.Counted, RTP: rtp,
	}
	leg.RouteSet = RouteSetForDialog(msg, false)
	// Exact dialog URIs: the 200 OK echoes our INVITE From/To; fall back
	// to what we sent. Guessed user@host BYE From/To can get a 200 OK
	// from the provider without the far leg ever hanging up.
	leg.LocalURI = HeaderURI(msg.Get("from"))
	if leg.LocalURI == "" {
		leg.LocalURI = pend.FromURI
	}
	leg.RemoteDialogURI = HeaderURI(msg.Get("to"))
	if leg.RemoteDialogURI == "" {
		leg.RemoteDialogURI = pend.ToURI
	}
	if trunk != nil {
		leg.RemoteURI = fmt.Sprintf("sip:%s@%s:%d", pend.Dest, trunk.Host, trunk.Port)
		if cu := ContactURI(msg); cu != "" {
			leg.RemoteURI = cu
		}
		leg.LocalUser, leg.LocalHost = trunk.User, trunk.Host
		leg.RemoteUser, leg.RemoteHost = pend.Dest, trunk.Host
	}
	if leg.RemoteTag == "" {
		leg.RemoteTag = msg.Tag("to")
	}
	s.mu.Lock()
	s.legs[leg.CallID] = leg
	s.mu.Unlock()
	return leg
}

func (s *Server) handleResponse(msg *SipMessage, addr *net.UDPAddr) {
	cseqParts := strings.Fields(msg.Get("cseq"))
	cseqMethod := ""
	if len(cseqParts) > 0 {
		cseqMethod = strings.ToUpper(cseqParts[len(cseqParts)-1])
	}
	if cseqMethod == "OPTIONS" {
		s.mu.Lock()
		pend := s.pending[msg.Get("call-id")]
		s.mu.Unlock()
		s.handleOptionsResponse(msg, pend)
		return
	}
	if cseqMethod == "REGISTER" {
		if msg.StatusCode != 401 && msg.StatusCode != 200 {
			log.Printf("REGISTER response: %d %s", msg.StatusCode, msg.Reason)
		}
		s.mu.Lock()
		pend := s.pending[msg.Get("call-id")]
		s.mu.Unlock()
		var trunk *Trunk
		if pend != nil {
			trunk = pend.Trunk
		}
		s.handleRegisterResponse(msg, trunk)
		return
	}
	s.mu.Lock()
	pend := s.pending[msg.Get("call-id")]
	s.mu.Unlock()
	if pend == nil {
		s.mu.Lock()
		leg := s.legs[msg.Get("call-id")]
		s.mu.Unlock()
		if leg != nil && leg.Inbound && msg.StatusCode == 200 && cseqMethod == "INVITE" {
			if toTag := msg.Tag("to"); toTag != "" {
				leg.RemoteTag = toTag
			}
			s.ackInboundUser(msg, leg, addr, NewBranch())
			if !leg.Answered {
				// Late answer from a ring-group member that was already
				// cancelled (another member won, caller cancelled, or the
				// ring timed out): hang it up so no phone stays in a call.
				leg.Answered = true
				s.mu.Lock()
				delete(s.legs, leg.CallID)
				s.mu.Unlock()
				s.SendBye(leg, "")
			}
			return
		}
		if leg != nil && msg.StatusCode == 200 && cseqMethod == "INVITE" {
			s.sendAck(msg, &Pend{Dest: leg.Dest, CSeq: leg.CSeq, FromTag: leg.LocalTag,
				ToTag: leg.RemoteTag, Trunk: leg.Trunk,
				FromURI: leg.LocalURI, ToURI: leg.RemoteDialogURI}, addr)
		}
		return
	}
	if pend.Type == "inbound-user" && cseqMethod == "INVITE" {
		s.handleInboundUserResponse(msg, pend, addr)
		return
	}
	s.mu.Lock()
	pend.LastResponse = time.Now()
	pend.LastStatus = msg.StatusCode
	s.mu.Unlock()
	if pend.Trunk != nil && s.noteTrunkResponse(pend.Trunk) {
		// A late trunk response proved the relay is back.
		s.Register(pend.Trunk, "")
	}
	if toTag := msg.Tag("to"); toTag != "" {
		s.mu.Lock()
		pend.ToTag = toTag
		if leg := s.legs[msg.Get("call-id")]; leg != nil && leg.RemoteTag == "" {
			leg.RemoteTag = toTag
		}
		s.mu.Unlock()
	}
	log.Printf("Response (%s %s -> %s): %d %s", cseqMethod, pend.Type, pend.Dest, msg.StatusCode, msg.Reason)
	if msg.StatusCode == 401 || msg.StatusCode == 407 {
		s.mu.Lock()
		stillPending := s.pending[msg.Get("call-id")] == pend
		s.mu.Unlock()
		if stillPending {
			s.resendWithAuth(msg, pend, addr, cseqMethod)
		}
		return
	}
	if cseqMethod == "BYE" {
		s.mu.Lock()
		if s.pending[msg.Get("call-id")] == pend {
			delete(s.pending, msg.Get("call-id"))
		}
		s.mu.Unlock()
		return
	}
	if cseqMethod == "CANCEL" {
		return
	}
	if msg.StatusCode == 200 && cseqMethod == "INVITE" {
		s.sendAck(msg, pend, addr)
		if se := msg.Get("session-expires"); se != "" {
			log.Printf("Session-Expires: %s", se)
		}
		remoteIP, remotePort := SdpParse(msg.Body)
		s.mu.Lock()
		claimed := s.pending[msg.Get("call-id")] == pend
		if claimed {
			delete(s.pending, msg.Get("call-id"))
			if pend.Trunk != nil {
				// Slot ownership moves pending -> leg in a goroutine;
				// give the reconciler a grace window so it does not
				// zero Active in between.
				pend.Trunk.slotTransitionUntil = time.Now().Add(10 * time.Second)
			}
		}
		s.mu.Unlock()
		if !claimed {
			// INVITE already timed out and its slot was released; do
			// not resurrect the call, hang the late answer up.
			log.Printf("Late 200 OK for timed-out INVITE %s — sending BYE", msg.Get("call-id"))
			if pend.Trunk != nil {
				leg := &Leg{CallID: msg.Get("call-id"), Dest: pend.Dest, Addr: addr,
					Kind: pend.Type, LocalTag: pend.FromTag, RemoteTag: msg.Tag("to"),
					Trunk: pend.Trunk, Answered: true,
					RemoteURI: fmt.Sprintf("sip:%s@%s:%d", pend.Dest, pend.Trunk.Host, pend.Trunk.Port),
					LocalUser: pend.Trunk.User, LocalHost: pend.Trunk.Host,
					RemoteUser: pend.Dest, RemoteHost: pend.Trunk.Host,
					LocalURI: pend.FromURI, RemoteDialogURI: pend.ToURI}
				s.SendBye(leg, "")
			}
			return
		}
		if remoteIP == "" {
			log.Printf("200 OK without SDP media — dropping leg")
			s.releasePendSlot(pend)
			return
		}
		switch pend.Type {
		case "callback":
			go s.ivrSession(msg, pend, remoteIP, remotePort, addr)
		case "dial":
			go s.bridgeLeg(msg, pend, remoteIP, remotePort, addr)
		case "calltwo-a", "calltwo-b":
			go s.calltwoLeg(msg, pend, remoteIP, remotePort, addr)
		case "gateway-trunk":
			go s.gatewayTrunkAnswered(msg, pend, remoteIP, remotePort, addr)
		}
		return
	}
	if msg.StatusCode >= 400 && cseqMethod == "INVITE" {
		s.sendAck(msg, pend, addr)
		s.mu.Lock()
		claimed := s.pending[msg.Get("call-id")] == pend
		if claimed {
			delete(s.pending, msg.Get("call-id"))
		}
		s.mu.Unlock()
		if !claimed {
			return
		}
		pend.Failed = fmt.Sprintf("%d %s", msg.StatusCode, msg.Reason)
		if pend.Pair != nil && pend.Pair.Failed == "" {
			pend.Pair.Failed = pend.Failed
		}
		log.Printf("Call failed (%s -> %s): %s", pend.Type, pend.Dest, pend.Failed)
		s.releasePendSlot(pend)
		if pend.Type == "gateway-trunk" {
			s.gatewayTrunkFailed(msg, pend)
		}
		return
	}
}

// freeDest: provider 0-taka prefixes; no user minutes are deducted.
// dest arrives after NormalizeNumber, so short codes appear as
// "+16..." / "+100"; both forms must be checked.
func freeDest(dest string) bool {
	for _, p := range []string{"+8809649", "+88096", "09649", "096", "+100", "+123", "+131", "+16", "100", "123", "131", "16"} {
		if strings.HasPrefix(dest, p) {
			return true
		}
	}
	return false
}

func (s *Server) cdrPath() string {
	return filepath.Join(filepath.Dir(s.cfg.UsersFile), "cdr.json")
}

func (s *Server) loadCDR() {
	data, err := os.ReadFile(s.cdrPath())
	if err != nil {
		return
	}
	var cdr []map[string]interface{}
	if json.Unmarshal(data, &cdr) == nil {
		s.cdr = cdr
	}
}

func (s *Server) saveCDR(cdr []map[string]interface{}) {
	data, _ := json.MarshalIndent(cdr, "", "  ")
	os.MkdirAll(filepath.Dir(s.cdrPath()), 0755)
	tmp := s.cdrPath() + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		os.Rename(tmp, s.cdrPath())
	}
}
