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
	LocalIP, FromUser, FromHost, ToUser, ToHost string
	LocalPort                                   int
	CallID, Branch, ContactUser                 string
	CSeq                                        int
	Body                                        []byte
	AuthHeader, FromTag, ToTag, UserAgent       string
	Extra                                       []string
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
	toLine := fmt.Sprintf("To: <sip:%s@%s>", o.ToUser, o.ToHost)
	if o.ToTag != "" {
		toLine += ";tag=" + o.ToTag
	}
	contact := o.ContactUser
	if contact == "" {
		contact = o.FromUser
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "SipCallbackGateway/1.0"
	}
	lines := []string{
		fmt.Sprintf("%s %s SIP/2.0", method, uri),
		fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=%s;rport", hostPort(o.LocalIP, o.LocalPort), o.Branch),
		"Max-Forwards: 70",
		fmt.Sprintf("Contact: <sip:%s@%s>;+sip.instance=\"urn:uuid:%s\"", contact, hostPort(o.LocalIP, o.LocalPort), instanceUUID),
		toLine,
		fmt.Sprintf("From: <sip:%s@%s>;tag=%s", o.FromUser, o.FromHost, fromTag),
		"Call-ID: " + o.CallID,
		fmt.Sprintf("CSeq: %d %s", o.CSeq, method),
		"Allow: INVITE, ACK, CANCEL, OPTIONS, BYE, REFER, NOTIFY, MESSAGE, REGISTER, SUBSCRIBE, INFO, PUBLISH, UPDATE",
		"Supported: replaces, answermode, eventlist, park-info, outbound, path",
		"User-Agent: " + ua,
		"Allow-Events: hold, talk, conference, dialog, park-info",
	}
	if o.AuthHeader != "" {
		lines = append(lines, "Authorization: "+o.AuthHeader)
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
	family := "IP4"
	if strings.Contains(localIP, ":") {
		family = "IP6"
	}
	return []byte(fmt.Sprintf("v=0\r\n"+
		"o=- %d 1 IN "+family+" %s\r\n"+
		"s=portsip.com\r\n"+
		"c=IN "+family+" %s\r\n"+
		"t=0 0\r\n"+
		"m=audio %d RTP/AVP 0 101\r\n"+
		"a=rtpmap:0 PCMU/8000\r\n"+
		"a=rtpmap:101 telephone-event/8000\r\n"+
		"a=fmtp:101 0-16\r\n"+
		"a=sendrecv\r\n"+
		"a=nortpproxy:yes\r\n", time.Now().Unix(), localIP, localIP, rtpPort))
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
