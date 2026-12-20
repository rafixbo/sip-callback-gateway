"""Raw SIP message parse/build + digest auth. Pure stdlib."""
import hashlib, random, re, string

def _rand(n=10):
    return "".join(random.choice(string.ascii_letters + string.digits) for _ in range(n))

def new_call_id(host="sip-callback"):
    return f"{_rand(16)}@{host}"

def new_tag():
    return _rand(8)

def new_branch():
    return "z9hG4bK" + _rand(12)

class SipMessage:
    def __init__(self, raw=b""):
        self.method = None      # INVITE / REGISTER / BYE / ACK / CANCEL / INFO
        self.status_code = None # 200 / 401 / 486 ...
        self.reason = ""
        self.uri = ""
        self.headers = {}       # lower-case name -> [values]
        self.body = b""
        if raw:
            self.parse(raw)

    def parse(self, raw):
        try:
            head, _, body = raw.partition(b"\r\n\r\n")
            self.body = body
            lines = head.decode("utf-8", "ignore").split("\r\n")
            first = lines[0]
            m = re.match(r"(\w+) (\S+) SIP/2\.0", first)
            s = re.match(r"SIP/2\.0 (\d{3}) (.*)", first)
            if m:
                self.method, self.uri = m.group(1), m.group(2)
            elif s:
                self.status_code, self.reason = int(s.group(1)), s.group(2)
            cur = None
            for line in lines[1:]:
                if line.startswith((" ", "\t")) and cur:
                    self.headers[cur][-1] += line.strip()
                    continue
                if ":" in line:
                    k, v = line.split(":", 1)
                    cur = k.strip().lower()
                    self.headers.setdefault(cur, []).append(v.strip())
        except Exception:
            pass

    def get(self, name, default=""):
        v = self.headers.get(name.lower())
        return v[0] if v else default

    def get_all(self, name):
        return self.headers.get(name.lower(), [])

    def tag(self, header="to"):
        m = re.search(r";tag=([^;\s]+)", self.get(header))
        return m.group(1) if m else ""

    def __repr__(self):
        return f"<Sip {self.method or self.status_code} {self.uri or self.reason}>"

def build(method, uri, *, local_ip, local_port, from_user, from_host, to_user, to_host,
          call_id, cseq, branch, contact_user=None, body=b"", content_type="application/sdp",
          auth_header=None, extra=None, from_tag=None, to_tag=None,
          user_agent="Groundwire"):
    """Build a SIP request. Returns bytes.
    from_tag/to_tag: dialog tags — MUST stay the same for every request in a
    dialog (authed re-INVITE, ACK, BYE, CANCEL); a fresh tag each time breaks
    dialog matching at the provider (481 / nonce challenges on BYE).
    user_agent: presented client name (Groundwire softphone by default)."""
    from_tag = from_tag or new_tag()
    to_line = f"To: <sip:{to_user}@{to_host}>" + (f";tag={to_tag}" if to_tag else "")
    lines = [f"{method} {uri} SIP/2.0",
             f"Via: SIP/2.0/UDP {local_ip}:{local_port};branch={branch};rport",
             "Max-Forwards: 70",
             f"From: <sip:{from_user}@{from_host}>;tag={from_tag}",
             to_line,
             f"Call-ID: {call_id}",
             f"CSeq: {cseq} {method}",
             f"Contact: <sip:{contact_user or from_user}@{local_ip}:{local_port}>",
             f"User-Agent: {user_agent}",
             "Allow: INVITE, ACK, BYE, CANCEL, OPTIONS, INFO"]
    if auth_header:
        lines.append(f"Authorization: {auth_header}")
    if extra:
        lines.extend(extra)
    if body:
        lines.append(f"Content-Type: {content_type}")
        lines.append(f"Content-Length: {len(body)}")
    else:
        lines.append("Content-Length: 0")
    return ("\r\n".join(lines) + "\r\n\r\n").encode() + body

def build_response(req, code, reason, *, local_ip, local_port, to_tag=None, body=b"",
                   content_type="application/sdp", extra=None):
    lines = [f"SIP/2.0 {code} {reason}"]
    for v in req.get_all("via"):
        lines.append(f"Via: {v}")
    from_h = req.get("from")
    to_h = req.get("to")
    if to_tag and ";tag=" not in to_h:
        to_h = to_h + f";tag={to_tag}"
    lines.append(f"From: {from_h}")
    lines.append(f"To: {to_h}")
    lines.append(f"Call-ID: {req.get('call-id')}")
    lines.append(f"CSeq: {req.get('cseq')}")
    if body:
        lines.append(f"Contact: <sip:callback@{local_ip}:{local_port}>")
        lines.append(f"Content-Type: {content_type}")
        lines.append(f"Content-Length: {len(body)}")
    else:
        lines.append("Content-Length: 0")
    if extra:
        lines.extend(extra)
    return ("\r\n".join(lines) + "\r\n\r\n").encode() + body

def parse_www_authenticate(header):
    """Parse WWW-Authenticate: Digest realm="..", nonce="..", ..."""
    out = {}
    for k, quoted, bare in re.findall(r'(\w+)=(?:"([^"]*)"|([^\s,]+))', header or ""):
        out[k] = quoted or bare or ""
    return out

def digest_response(username, password, realm, nonce, method, uri, qop=None, nc="00000001", cnonce=None):
    ha1 = hashlib.md5(f"{username}:{realm}:{password}".encode()).hexdigest()
    ha2 = hashlib.md5(f"{method}:{uri}".encode()).hexdigest()
    if qop:
        cnonce = cnonce or _rand(8)
        resp = hashlib.md5(f"{ha1}:{nonce}:{nc}:{cnonce}:{qop}:{ha2}".encode()).hexdigest()
        return (f'Digest username="{username}", realm="{realm}", nonce="{nonce}", uri="{uri}", '
                f'response="{resp}", algorithm=MD5, cnonce="{cnonce}", qop={qop}, nc={nc}')
    resp = hashlib.md5(f"{ha1}:{nonce}:{ha2}".encode()).hexdigest()
    return (f'Digest username="{username}", realm="{realm}", nonce="{nonce}", uri="{uri}", '
            f'response="{resp}", algorithm=MD5')

def sdp_offer(local_ip, rtp_port):
    return (f"v=0\r\n"
            f"o=callback 0 0 IN IP4 {local_ip}\r\n"
            f"s=callback\r\n"
            f"c=IN IP4 {local_ip}\r\n"
            f"t=0 0\r\n"
            f"m=audio {rtp_port} RTP/AVP 0 101\r\n"
            f"a=rtpmap:0 PCMU/8000\r\n"
            f"a=rtpmap:101 telephone-event/8000\r\n"
            f"a=fmtp:101 0-16\r\n"
            f"a=sendrecv\r\n").encode()

def sdp_parse(body):
    """Return (remote_ip, rtp_port, has_telephone_event)."""
    try:
        text = body.decode("utf-8", "ignore")
        ip = re.search(r"c=IN IP4 (\S+)", text).group(1)
        m = re.search(r"m=audio (\d+) ", text)
        return ip, int(m.group(1)), ("telephone-event" in text)
    except Exception:
        return None, None, False
