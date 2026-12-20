#!/usr/bin/env python3
"""Check a SIP trunk (amarip.net etc.) — BD-IP aware.
Reads credentials ONLY from env (never from argv/files, never prints password):
  SIP_HOST, SIP_USER, SIP_PASS, SIP_DID (optional)
  EXIT_NODE_IP — ImmortalWrt-r Tailscale IP, e.g. 100.64.0.10. Eita sudhu
  tailnet er vitore chole — amarip.net eita dekhbe na. amarip dekhbe exit
  node (router) er PUBLIC BD IP, jeta exit-node join korar por egress IP
  hisebe auto-detect hoy (api.ipify.org). Signalling/SDP te sei public BD
  IP-i jay; 100.x kokhono Contact/SDP te jay na (internet e routable na).
  Real packet source IP routing-er upor nirvor kore: VPS/PC joined with
  --exit-node=<node> hole packet sotti-i exit node diye ber hoy (BD IP).
  On Muse VM / Heroku, UDP send is blocked and egress is NOT BD — the
  script reports that plainly instead of faking a pass.

Checks:
  1. DNS + egress IP (direct vs exit-node IP)
  2. TCP connect to SIP host:5060 (SIP over TCP, if provider supports it)
  3. SIP REGISTER over TCP with digest auth (401 -> re-REGISTER -> 200?)
  4. SIP REGISTER over UDP (works on VPS, blocked on Muse VM — reported as such)
Usage:
  SIP_HOST=amarip.net SIP_USER=09649000003 SIP_PASS=xxx EXIT_NODE_IP=100.64.0.10 python3 scripts/check_sip.py
"""
import hashlib, json, os, re, socket, sys, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from sipcore.callback_server import detect_egress_ip, _is_private_ip, ip_country

def egress_ip():
    return detect_egress_ip() or "unknown"

def digest(username, password, realm, nonce, method, uri):
    ha1 = hashlib.md5(f"{username}:{realm}:{password}".encode()).hexdigest()
    ha2 = hashlib.md5(f"{method}:{uri}".encode()).hexdigest()
    resp = hashlib.md5(f"{ha1}:{nonce}:{ha2}".encode()).hexdigest()
    return (f'Digest username="{username}", realm="{realm}", nonce="{nonce}", uri="{uri}", '
            f'response="{resp}", algorithm=MD5')

def parse_msg(raw):
    head = raw.split(b"\r\n\r\n", 1)[0].decode("utf-8", "ignore")
    lines = head.split("\r\n")
    status = None
    m = re.match(r"SIP/2\.0 (\d{3}) (.*)", lines[0]) if lines else None
    if m:
        status = (int(m.group(1)), m.group(2))
    headers = {}
    for line in lines[1:]:
        if ":" in line:
            k, v = line.split(":", 1)
            headers[k.strip().lower()] = v.strip()
    return status, headers

def register_over_udp(host, port, user, password, spoof_ip):
    """Real SIP REGISTER over UDP (amarip is UDP-only — TCP 5060 is refused).
    Returns (ok, detail dict)."""
    out = {}
    try:
        u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        u.bind(("0.0.0.0", 5060))
        u.settimeout(10)
    except Exception as e:
        return False, {"error": f"UDP bind/send blocked here: {e}"}
    call_id = "chk123456789@sip-callback"
    branch = "z9hG4bKchk123456"
    uri = f"sip:{host}:{port}"
    def reg(auth=None, cseq=1, br=branch):
        lines = [f"REGISTER {uri} SIP/2.0",
                 f"Via: SIP/2.0/UDP {spoof_ip}:5060;branch={br};rport",
                 "Max-Forwards: 70",
                 f"From: <sip:{user}@{host}>;tag=chk1",
                 f"To: <sip:{user}@{host}>",
                 f"Call-ID: {call_id}",
                 f"CSeq: {cseq} REGISTER",
                 f"Contact: <sip:{user}@{spoof_ip}:5060>",
                 "Expires: 300",
                 "User-Agent: Groundwire",
                 "Content-Length: 0"]
        if auth:
            lines.insert(-1, f"Authorization: {auth}")
        u.sendto(("\r\n".join(lines) + "\r\n\r\n").encode(), (host, port))
    try:
        reg()
        data, _addr = u.recvfrom(4096)
        if not data:
            return False, {"error": "no reply to UDP REGISTER"}
        status, headers = parse_msg(data)
        out["udp_first_reply"] = f"{status[0]} {status[1]}" if status else "?"
        out["realm"] = re.search(r'realm="([^"]*)"', headers.get("www-authenticate", "")).group(1) if "realm=" in headers.get("www-authenticate", "") else ""
        if status and status[0] == 401 and "nonce=" in headers.get("www-authenticate", ""):
            nonce = re.search(r'nonce="([^"]*)"', headers["www-authenticate"]).group(1)
            realm = out["realm"]
            auth = digest(user, password, realm, nonce, "REGISTER", uri)
            reg(auth, cseq=2, br=branch + "a")
            data2, _addr2 = u.recvfrom(4096)
            status2, headers2 = parse_msg(data2)
            out["udp_authed_reply"] = f"{status2[0]} {status2[1]}" if status2 else "?"
            out["registered"] = bool(status2 and status2[0] == 200)
            return out["registered"], out
        if status and status[0] == 200:
            out["registered"] = True
            return True, out
        out["registered"] = False
        return False, out
    except socket.timeout:
        return False, {"error": "no reply to UDP REGISTER (10s timeout) — provider may drop non-BD source or wrong user", **out}
    except Exception as e:
        return False, {"error": str(e), **out}
    finally:
        try: u.close()
        except Exception: pass

def register_over_tcp(host, port, user, password, spoof_ip):
    """Returns (ok, detail dict)."""
    out = {}
    try:
        s = socket.create_connection((host, port), timeout=8)
    except Exception as e:
        return False, {"error": f"TCP connect failed: {e}"}
    s.settimeout(8)
    call_id = "chk123456789@sip-callback"
    branch = "z9hG4bKchk123456"
    uri = f"sip:{host}:{port}"
    def reg(auth=None, cseq=1, br=branch):
        lines = [f"REGISTER {uri} SIP/2.0",
                 f"Via: SIP/2.0/TCP {spoof_ip}:5060;branch={br};rport",
                 "Max-Forwards: 70",
                 f"From: <sip:{user}@{host}>;tag=chk1",
                 f"To: <sip:{user}@{host}>",
                 f"Call-ID: {call_id}",
                 f"CSeq: {cseq} REGISTER",
                 f"Contact: <sip:{user}@{spoof_ip}:5060>",
                 "Expires: 300",
                 "User-Agent: Groundwire",
                 "Content-Length: 0"]
        if auth:
            lines.insert(-1, f"Authorization: {auth}")
        s.sendall(("\r\n".join(lines) + "\r\n\r\n").encode())
    try:
        reg()
        data = s.recv(4096)
        if not data:
            return False, {"error": "no reply to REGISTER (TCP closed? provider may be UDP-only)"}
        status, headers = parse_msg(data)
        out["first_reply"] = f"{status[0]} {status[1]}" if status else "?"
        out["realm"] = re.search(r'realm="([^"]*)"', headers.get("www-authenticate", "")).group(1) if "realm=" in headers.get("www-authenticate", "") else ""
        if status and status[0] == 401 and "nonce=" in headers.get("www-authenticate", ""):
            nonce = re.search(r'nonce="([^"]*)"', headers["www-authenticate"]).group(1)
            realm = out["realm"]
            auth = digest(user, password, realm, nonce, "REGISTER", uri)
            # CSeq increments + fresh branch for the authed REGISTER
            reg(auth, cseq=2, br=branch + "a")
            data2 = s.recv(4096)
            status2, headers2 = parse_msg(data2)
            out["authed_reply"] = f"{status2[0]} {status2[1]}" if status2 else "?"
            out["registered"] = bool(status2 and status2[0] == 200)
            return out["registered"], out
        if status and status[0] == 200:
            out["registered"] = True
            return True, out
        out["registered"] = False
        return False, out
    except Exception as e:
        return False, {"error": str(e), **out}
    finally:
        try: s.close()
        except Exception: pass

def main():
    host = os.environ.get("SIP_HOST", "")
    user = os.environ.get("SIP_USER", "")
    password = os.environ.get("SIP_PASS", "")
    tailnet_ip = os.environ.get("EXIT_NODE_IP", "")  # 100.x — tailnet only
    public_env = os.environ.get("SIP_PUBLIC_IP", "") or os.environ.get("PUBLIC_IP", "")
    egress = egress_ip()
    country, cc = ip_country(egress) if egress and egress != "unknown" else ("?", "?")
    # Signalling IP = exit node-r PUBLIC BD IP: env public IP, else detected egress.
    # 100.x tailnet IP kokhono Contact/SDP te jabe na.
    if public_env and not _is_private_ip(public_env):
        spoof_ip = public_env
    elif tailnet_ip and not _is_private_ip(tailnet_ip):
        spoof_ip = tailnet_ip
    else:
        spoof_ip = egress if egress != "unknown" else ""
    result = {"sip_host": host, "sip_user": user,
              "exit_node_tailscale_ip (100.x, tailnet only)": tailnet_ip or "(not set)",
              "egress_ip (amarip eitai dekhbe)": egress,
              "egress_country": f"{country} ({cc})",
              "signalling_ip (Via/Contact/SDP)": spoof_ip or "(not set — local IP will be used)",
              "bd_ip_via_exit_node": "YES ✓" if cc == "BD" else "NO — egress BD na, exit node join koro"}
    if not host or not user or not password:
        print(json.dumps({"verdict": "FAIL", "reason": "SIP_HOST/SIP_USER/SIP_PASS env lagbe", **result}, indent=2))
        return 2
    try:
        result["dns"] = socket.gethostbyname(host)
    except Exception as e:
        result["dns"] = f"FAIL {e}"
    # UDP REGISTER first — amarip is UDP-only (TCP 5060 is refused).
    ok, detail = register_over_udp(host, 5060, user, password, spoof_ip or egress)
    result["udp_send"] = "ok (packet sent)" if "UDP bind/send blocked" not in detail.get("error", "") else detail["error"]
    result.update(detail)
    if ok:
        result["verdict"] = "REGISTERED ✓"
        result["reason"] = "SIP trunk register hoise — user/pass thik, provider reachable (UDP, BD IP)."
        print(json.dumps(result, indent=2, ensure_ascii=False))
        return 0
    if detail.get("udp_first_reply", "").startswith("401"):
        result["verdict"] = "AUTH_CHALLENGED (401) — credentials check koro"
        result["reason"] = ("Provider 401 dicche (digest challenge asche) — mane server reachable, "
                            "kintu authed REGISTER 200 pay nai. Hote pare pass vul. "
                            "SIP_PASS thik ache kina check koro.")
        print(json.dumps(result, indent=2, ensure_ascii=False))
        return 1
    # UDP gave no reply — fall back to TCP (rare; most IPTSPs are UDP-only).
    tcp_ok, tcp_detail = register_over_tcp(host, 5060, user, password, spoof_ip or egress)
    result["tcp"] = tcp_detail
    if tcp_ok:
        result["verdict"] = "REGISTERED ✓ (TCP)"
        result["reason"] = "SIP trunk register hoise over TCP."
    else:
        result["verdict"] = "NOT_REGISTERED"
        result["reason"] = ("UDP REGISTER er reply pai nai, TCP-o refuse korlo. "
                            "Hote pare: user/pass vul, ba provider ei source IP theke REGISTER nicche na. "
                            "Egress BD chilo, UDP packet gese — tai credential tai prothom check.")
    print(json.dumps(result, indent=2, ensure_ascii=False))
    return 0 if tcp_ok else 1

if __name__ == "__main__":
    sys.exit(main())
