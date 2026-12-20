package main

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ---------- SIP message parse/build (raw, no library) ----------

type SipMessage struct {
	Method     string
	URI        string
	StatusCode int
	Reason     string
	Headers    map[string][]string
	Body       []byte
}

func ParseSip(data []byte) *SipMessage {
	m := &SipMessage{Headers: map[string][]string{}}
	text := string(data)
	head := text
	if i := strings.Index(text, "\r\n\r\n"); i >= 0 {
		head = text[:i]
		m.Body = data[i+4:]
	}
	lines := strings.Split(head, "\r\n")
	if len(lines) == 0 {
		return m
	}
	first := lines[0]
	if strings.HasPrefix(first, "SIP/2.0") {
		parts := strings.SplitN(first, " ", 3)
		if len(parts) >= 2 {
			m.StatusCode, _ = strconv.Atoi(parts[1])
		}
		if len(parts) == 3 {
			m.Reason = parts[2]
		}
	} else {
		parts := strings.SplitN(first, " ", 3)
		if len(parts) >= 2 {
			m.Method = parts[0]
			m.URI = parts[1]
		}
	}
	for _, line := range lines[1:] {
		if i := strings.Index(line, ":"); i > 0 {
			name := strings.ToLower(strings.TrimSpace(line[:i]))
			m.Headers[name] = append(m.Headers[name], strings.TrimSpace(line[i+1:]))
		}
	}
	return m
}

func (m *SipMessage) Get(name string) string {
	if v := m.Headers[strings.ToLower(name)]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func (m *SipMessage) GetAll(name string) []string {
	return m.Headers[strings.ToLower(name)]
}

var tagRe = regexp.MustCompile(`;tag=([^;\s]+)`)

func TagOf(header string) string {
	m := tagRe.FindStringSubmatch(header)
	if m == nil {
		return ""
	}
	return m[1]
}

func (m *SipMessage) Tag(name string) string { return TagOf(m.Get(name)) }

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func NewBranch() string { return "z9hG4bK-524287-1-" + randHex(8) }

// Plain branch for gateway-user legs: simple token, no hyphens.
func NewPlainBranch() string { return "z9hG4bK" + randHex(12) }
func NewCallID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return strings.TrimRight(base64.StdEncoding.EncodeToString(b), "=")[:22] + ".."
}

var instanceUUID = func() string {
	h := randHex(16)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}()

func NewTag() string { return randHex(6) }

type BuildOpts struct {
	LocalIP, FromUser, FromHost, ToUser, ToHost     string
	LocalPort                                       int
	CallID, Branch, ContactUser                     string
	CSeq                                            int
	Body                                            []byte
	AuthHeader, AuthName, FromTag, ToTag, UserAgent string
	FromURI, ToURI                                  string // exact dialog URIs; override user@host
	Extra                                           []string
	Route                                           []string
	Plain                                           bool // gateway-user leg: no ;rport, no +sip.instance
}

func hostPort(ip string, port int) string {
	if strings.Contains(ip, ":") {
		return fmt.Sprintf("[%s]:%d", ip, port)
	}
	return fmt.Sprintf("%s:%d", ip, port)
}

func Build(method, uri string, o BuildOpts) []byte {
	fromTag := o.FromTag
	if fromTag == "" {
		fromTag = NewTag()
	}
	toURI := o.ToURI
	if toURI == "" {
		toURI = fmt.Sprintf("sip:%s@%s", o.ToUser, o.ToHost)
	}
	fromURI := o.FromURI
	if fromURI == "" {
		fromURI = fmt.Sprintf("sip:%s@%s", o.FromUser, o.FromHost)
	}
	toLine := fmt.Sprintf("To: <%s>", toURI)
	if o.ToTag != "" {
		toLine += ";tag=" + o.ToTag
	}
	contact := o.ContactUser
	if contact == "" {
		contact = o.FromUser
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "PortSIP UC Client Android - v13.0.1"
	}
	via := fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=%s;rport", hostPort(o.LocalIP, o.LocalPort), o.Branch)
	contactLine := fmt.Sprintf("Contact: <sip:%s@%s>;+sip.instance=\"urn:uuid:%s\"", contact, hostPort(o.LocalIP, o.LocalPort), instanceUUID)
	if o.Plain {
		// Gateway-user (PortSIP) legs: valueless ;rport and the
		// +sip.instance contact parameter are trunk-fingerprint
		// dressing; strict phone stacks can reject in-dialog
		// requests carrying them. Plain RFC 3261 form instead.
		via = fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=%s", hostPort(o.LocalIP, o.LocalPort), o.Branch)
		contactLine = fmt.Sprintf("Contact: <sip:%s@%s>", contact, hostPort(o.LocalIP, o.LocalPort))
	}
	lines := []string{
		fmt.Sprintf("%s %s SIP/2.0", method, uri),
		via,
	}
	for _, r := range o.Route {
		lines = append(lines, "Route: "+r)
	}
	lines = append(lines, []string{
		"Max-Forwards: 70",
		contactLine,
		toLine,
		fmt.Sprintf("From: <%s>;tag=%s", fromURI, fromTag),
		"Call-ID: " + o.CallID,
		fmt.Sprintf("CSeq: %d %s", o.CSeq, method),
		"Allow: INVITE, ACK, CANCEL, OPTIONS, BYE, REFER, NOTIFY, MESSAGE, REGISTER, SUBSCRIBE, INFO, PUBLISH, UPDATE",
		"Supported: replaces, answermode, eventlist, park-info, outbound, path",
		"User-Agent: " + ua,
		"Allow-Events: hold, talk, conference, dialog, park-info",
	}...)
	if o.AuthHeader != "" {
		name := o.AuthName
		if name == "" {
			name = "Authorization"
		}
		lines = append(lines, name+": "+o.AuthHeader)
	}
	lines = append(lines, o.Extra...)
	if len(o.Body) > 0 {
		lines = append(lines, "Content-Type: application/sdp",
			fmt.Sprintf("Content-Length: %d", len(o.Body)))
	} else {
		lines = append(lines, "Content-Length: 0")
	}
	return append([]byte(strings.Join(lines, "\r\n")+"\r\n\r\n"), o.Body...)
}

func BuildResponse(req *SipMessage, code int, reason, localIP string, localPort int,
	toTag string, body []byte, extra []string) []byte {
	return buildResponseContact(req, code, reason, localIP, localPort, toTag, body, extra, "callback")
}

func buildResponseContact(req *SipMessage, code int, reason, localIP string, localPort int,
	toTag string, body []byte, extra []string, contactUser string) []byte {
	lines := []string{fmt.Sprintf("SIP/2.0 %d %s", code, reason)}
	for _, v := range req.GetAll("via") {
		lines = append(lines, "Via: "+v)
	}
	toH := req.Get("to")
	if toTag != "" && !strings.Contains(toH, ";tag=") {
		toH += ";tag=" + toTag
	}
	for _, rr := range req.GetAll("record-route") {
		lines = append(lines, "Record-Route: "+rr)
	}
	lines = append(lines,
		"From: "+req.Get("from"),
		"To: "+toH,
		"Call-ID: "+req.Get("call-id"),
		"CSeq: "+req.Get("cseq"))
	lines = append(lines, extra...)
	if len(body) > 0 {
		lines = append(lines,
			fmt.Sprintf("Contact: <sip:%s@%s>", contactUser, hostPort(localIP, localPort)),
			"Content-Type: application/sdp",
			fmt.Sprintf("Content-Length: %d", len(body)))
	} else {
		lines = append(lines, "Content-Length: 0")
	}
	return append([]byte(strings.Join(lines, "\r\n")+"\r\n\r\n"), body...)
}

// ---------- digest auth ----------

var authKVRe = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^\s,]+))`)

func ParseAuth(header string) map[string]string {
	out := map[string]string{}
	for _, m := range authKVRe.FindAllStringSubmatch(header, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		out[m[1]] = v
	}
	return out
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func DigestResponse(username, password, realm, nonce, method, uri string) string {
	ha1 := md5hex(username + ":" + realm + ":" + password)
	ha2 := md5hex(method + ":" + uri)
	resp := md5hex(ha1 + ":" + nonce + ":" + ha2)
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", algorithm=MD5`,
		username, realm, nonce, uri, resp)
}

// ---------- SDP ----------

func SdpOffer(localIP string, rtpPort int) []byte {
	return SdpOfferEvent(localIP, rtpPort, 101)
}

// SdpOfferEvent advertises telephone-event on the payload type the
// peer offered (some phones offer a dynamic pt other than 101 and
// only send RFC2833 on that pt).
func SdpOfferEvent(localIP string, rtpPort, eventPt int) []byte {
	family := "IP4"
	if strings.Contains(localIP, ":") {
		family = "IP6"
	}
	return []byte(fmt.Sprintf("v=0\r\n"+
		"o=- %d 1 IN "+family+" %s\r\n"+
		"s=portsip.com\r\n"+
		"c=IN "+family+" %s\r\n"+
		"t=0 0\r\n"+
		"m=audio %d RTP/AVP 0 8 %d\r\n"+
		"a=rtpmap:0 PCMU/8000\r\n"+
		"a=rtpmap:8 PCMA/8000\r\n"+
		"a=rtpmap:%d telephone-event/8000\r\n"+
		"a=fmtp:%d 0-16\r\n"+
		"a=ptime:20\r\n"+
		"a=sendrecv\r\n"+
		"a=nortpproxy:yes\r\n", time.Now().Unix(), localIP, localIP, rtpPort, eventPt, eventPt, eventPt))
}

var (
	sdpConnRe  = regexp.MustCompile(`c=IN IP[46] ([0-9a-fA-F.:]+)`)
	sdpMediaRe = regexp.MustCompile(`m=audio (\d+)`)
)

func SdpParse(body []byte) (string, int) {
	ip, port := "", 0
	if m := sdpConnRe.FindSubmatch(body); m != nil {
		ip = string(m[1])
	}
	if m := sdpMediaRe.FindSubmatch(body); m != nil {
		port, _ = strconv.Atoi(string(m[1]))
	}
	return ip, port
}

// ---------- numbers / URIs ----------

func NormalizeNumber(n string) string {
	var b strings.Builder
	for _, c := range n {
		if (c >= '0' && c <= '9') || c == '+' {
			b.WriteRune(c)
		}
	}
	s := b.String()
	switch {
	case strings.HasPrefix(s, "+0"):
		return NormalizeNumber(s[1:])
	case strings.HasPrefix(s, "+"):
		return s
	case strings.HasPrefix(s, "09") && len(s) == 11:
		return "+880" + s[1:]
	case strings.HasPrefix(s, "01") && len(s) == 11:
		return "+880" + s[1:]
	case strings.HasPrefix(s, "880") && len(s) == 13:
		return "+" + s
	case len(s) == 10:
		return "+880" + s
	default:
		return "+" + s
	}
}

var (
	uriUserRe = regexp.MustCompile(`sip:([^@;>]+)@`)
	uriHostRe = regexp.MustCompile(`sip:[^@;>]+@(?:\[([^\]]+)\]|([^:;>]+))`)
)

func UriUser(uri string) string {
	m := uriUserRe.FindStringSubmatch(uri)
	if m == nil {
		return ""
	}
	return m[1]
}

func UriHost(uri string) string {
	m := uriHostRe.FindStringSubmatch(uri)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// RecordRouteSet returns the Record-Route values as a list, splitting
// comma-joined headers without splitting inside <...> or quotes.
func RecordRouteSet(m *SipMessage) []string {
	var out []string
	for _, h := range m.GetAll("record-route") {
		depth, quoted, start := 0, false, 0
		for i := 0; i < len(h); i++ {
			switch h[i] {
			case '"':
				quoted = !quoted
			case '<':
				if !quoted {
					depth++
				}
			case '>':
				if !quoted && depth > 0 {
					depth--
				}
			case ',':
				if !quoted && depth == 0 {
					if v := strings.TrimSpace(h[start:i]); v != "" {
						out = append(out, v)
					}
					start = i + 1
				}
			}
		}
		if v := strings.TrimSpace(h[start:]); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// RouteSetForDialog: UAS keeps Record-Route order from the INVITE,
// UAC reverses the order from the 200 OK (RFC 3261 12.1).
func RouteSetForDialog(m *SipMessage, uas bool) []string {
	rr := RecordRouteSet(m)
	if !uas {
		for i, j := 0, len(rr)-1; i < j; i, j = i+1, j-1 {
			rr[i], rr[j] = rr[j], rr[i]
		}
	}
	return rr
}

// ContactURI extracts the first sip: URI from a Contact header.
// HeaderURI extracts the exact URI from a From/To/Contact header value,
// without display name or header parameters (tag etc.). Dialog requests
// must reuse these URIs verbatim: a guessed user@host From/To makes some
// providers answer 200 OK to BYE without tearing the call down.
func HeaderURI(header string) string {
	if i := strings.Index(header, "<"); i >= 0 {
		if j := strings.Index(header[i:], ">"); j > 0 {
			return strings.TrimSpace(header[i+1 : i+j])
		}
	}
	rest := strings.TrimSpace(header)
	if i := strings.IndexAny(rest, "; \t"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

func ContactURI(m *SipMessage) string {
	c := m.Get("contact")
	i := strings.Index(c, "sip:")
	if i < 0 {
		return ""
	}
	rest := c[i:]
	if j := strings.IndexAny(rest, ">; \t"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// CSeqNum parses the numeric part of a CSeq header.
func (m *SipMessage) CSeqNum() int {
	f := strings.Fields(m.Get("cseq"))
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(f[0])
	return n
}

// TraceHeaders renders SIP headers for logging, Authorization excluded.
func TraceHeaders(data []byte) string {
	head := string(data)
	if i := strings.Index(head, "\r\n\r\n"); i >= 0 {
		head = head[:i]
	}
	var out []string
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "authorization:") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, " | ")
}
