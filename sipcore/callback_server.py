"""Raw Python SIP callback server (B2BUA). No Asterisk.
Flow:
  1. REGISTER to SIP provider (digest auth) — keeps trunk registered.
  2. Incoming INVITE to DID -> 100 Trying, then 486 Busy Here (REJECT, no answer).
  3. Callback: INVITE the caller back via provider.
  4. Caller answers -> play Bangla prompt (RTP), collect DTMF until '#'.
  5. INVITE the dialled number -> on answer, bridge RTP leg A <-> leg B.
  6. BYE on either leg tears both down.
Run: python3 server.py  (config from config/sip.json or env SIP_*)
Logs to stdout + callback.log
"""
import hashlib, json, logging, os, random, socket, threading, time

from .rtp import RtpSession, load_wav_ulaw
from .sip_message import (SipMessage, build, build_response, digest_response,
                          new_branch, new_call_id, new_tag, parse_www_authenticate,
                          sdp_offer, sdp_parse)

log = logging.getLogger("sip-callback")

def _is_private_ip(ip):
    """100.x / 10.x / 172.16-31.x / 192.168.x / 127.x — tailnet/LAN IP, internet e jay na."""
    try:
        parts = [int(p) for p in ip.strip().split(".")]
        if len(parts) != 4:
            return True
        a, b = parts[0], parts[1]
        return (a == 10 or a == 127 or (a == 172 and 16 <= b <= 31)
                or (a == 192 and b == 168) or (a == 100 and 64 <= b <= 127))
    except Exception:
        return True

_EGRESS_CACHE = ""

def detect_egress_ip(timeout=8):
    """Asol egress public IP — ei machine theke internet e ber hole provider
    je IP dekhbe. Exit node join thakle eita router er public BD IP hobe.
    Cache kora hoy, jate protibar request na jay."""
    global _EGRESS_CACHE
    if _EGRESS_CACHE:
        return _EGRESS_CACHE
    try:
        import urllib.request
        ip = urllib.request.urlopen("https://api.ipify.org", timeout=timeout).read().decode().strip()
        if ip and not _is_private_ip(ip):
            _EGRESS_CACHE = ip
            return ip
    except Exception:
        pass
    return ""

def ip_country(ip, timeout=8):
    """ip-api.com (free, no key) -> (country, countryCode).
    Egress IP Bangladesh kina check korar jonno — amarip BD IP chara cholbe na."""
    try:
        import json as _json
        import urllib.request as _url
        d = _json.load(_url.urlopen(f"http://ip-api.com/json/{ip}?fields=country,countryCode", timeout=timeout))
        return d.get("country", "?"), d.get("countryCode", "?")
    except Exception:
        return "?", "?"

def check_bd_egress():
    """(egress_ip, country, countryCode, is_bd) — call korar age gate.
    is_bd True holei amarip cholbe. Lookup fail hole is_bd False, country '?'."""
    ip = detect_egress_ip()
    if not ip:
        return "", "?", "?", False
    country, cc = ip_country(ip)
    return ip, country, cc, cc == "BD"

def wait_for_bd_egress(timeout=300, interval=10):
    """Force Tailscale: BD egress na asha porjonto wait koro.
    (egress_ip, country, is_bd) return kore. Timeout hole is_bd False.
    PC/VPS e `tailscale up --exit-node=immortalwrt-1` cholar somoy server
    REGISTER korbe na — BD IP ashle tobei shuru korbe."""
    import time as _time
    waited = 0
    while waited <= timeout:
        ip, country, cc, is_bd = check_bd_egress()
        if is_bd:
            return ip, country, True
        if waited == 0:
            log.info("FORCE TAILSCALE: egress BD na (%s, %s) — BD IP er jonno wait korchi...", ip or "?", country)
        _time.sleep(min(interval, max(0, timeout - waited)))
        waited += interval
    ip, country, cc, is_bd = check_bd_egress()
    return ip, country, is_bd

def _tag_of(header):
    """Dialog tag from a From/To header value, or None."""
    import re as _re
    m = _re.search(r";tag=([^;\s]+)", header or "")
    return m.group(1) if m else None

def normalize_number(n):
    n = "".join(c for c in n if c.isdigit() or c == "+")
    if n.startswith("+"):
        return n
    if n.startswith("01") and len(n) == 11:
        return "+880" + n[1:]
    if n.startswith("880") and len(n) == 13:
        return "+" + n
    if len(n) == 10:
        return "+880" + n
    return "+" + n

class Config:
    def __init__(self, d):
        self.sip_host = d.get("sip_host", "")
        self.sip_port = int(d.get("sip_port", 5060))
        self.sip_user = d.get("sip_user", "")
        self.sip_pass = d.get("sip_pass", "")
        self.sip_did = d.get("sip_did", "")
        self.allowed = set(d.get("allowed_numbers", []))
        self.local_ip = d.get("local_ip", "0.0.0.0")
        self.local_port = int(d.get("local_port", 5060))
        self.rtp_base = int(d.get("rtp_base", 10000))
        self.callback_delay = float(d.get("callback_delay", 2))
        self.sounds_dir = d.get("sounds_dir", "sounds")
        # Presented client name to the provider (Groundwire softphone).
        self.user_agent = d.get("user_agent", "Groundwire")
        # SIP gateway relay: created users register here, calls go out via trunk.
        self.gateway_enabled = bool(d.get("gateway_enabled", True))
        self.gateway_realm = d.get("gateway_realm", "sip-gateway")
        self.users_file = d.get("users_file", "config/users.json")
        self.trunks_file = d.get("trunks_file", "config/trunks.json")
        self.default_max_calls = int(d.get("default_max_calls", 2))
        # env overrides (Heroku / VPS config vars win over file)
        for k, attr in (("SIP_HOST", "sip_host"), ("SIP_USER", "sip_user"),
                        ("SIP_PASS", "sip_pass"), ("SIP_DID", "sip_did"),
                        ("SIP_USER_AGENT", "user_agent")):
            if os.environ.get(k):
                setattr(self, attr, os.environ[k])

    @classmethod
    def load(cls, path="config/sip.json"):
        # Project root = parent of sipcore/ — config/sounds paths resolve from
        # here, not from cwd (Heroku gunicorn runs with --chdir panel, so a
        # cwd-relative "sounds/..." / "config/..." would miss).
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        d = {}
        for cand in (path, os.path.join(root, path)):
            if os.path.exists(cand):
                d = json.load(open(cand))
                break
        for cand in ("panel/sip_store.json", os.path.join(root, "panel/sip_store.json")):
            if os.path.exists(cand):
                try:
                    d.update({k: v for k, v in json.load(open(cand)).items() if v not in ("", [], None)})
                except Exception:
                    pass
                break
                pass
        return cls(d)

class CallLeg:
    def __init__(self, call_id, remote_uri, rtp=None):
        self.call_id = call_id
        self.remote_uri = remote_uri
        self.rtp = rtp
        self.to_tag = None
        self.from_tag = None
        self.cseq = 1
        self.peer = None  # other CallLeg (bridged)
        self.dest = ""    # dialled number (outgoing) / caller (incoming)
        self.addr = None  # where to send in-dialog requests (provider/user)
        self.kind = ""    # callback / dial / calltwo-a / gateway-user / gateway-trunk
        self.answered = False
        self.local_tag = None   # our dialog tag
        self.remote_tag = None  # their dialog tag
        self.local_user = ""    # our From user on this dialog
        self.remote_user = ""   # their user on this dialog
        self.local_host = ""    # our From host (trunk host / gateway host)
        self.remote_host = ""   # their host
        self.pair = None        # call-two pair dict, if any
        self.bye_cseq = None
        self.trunk_call_id = None  # gateway: user leg -> trunk INVITE call-id
        self.invite_msg = None     # gateway user leg: original INVITE (for 180/200/487)
        self.trunk = None          # trunk dict this leg runs on (pool counting)
        self.counted = False       # trunk active-call slot held by this leg

class CallbackServer:
    def __init__(self, cfg):
        self.cfg = cfg
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((cfg.local_ip, cfg.local_port))
        self.sock.settimeout(0.5)
        self.running = False
        self.registered = False
        self._cseq = random.randint(1, 1000)
        self._rtp_next = cfg.rtp_base
        self._pending = {}   # call-id -> dict (outgoing INVITE state)
        self._legs = {}      # call-id -> CallLeg
        self._bindings = {}  # gateway username -> {addr, contact, expires_at}
        self._nonces = {}    # issued digest nonce -> expiry ts
        self._auth_fails = {}  # ip -> [fail timestamps] (scanner lockout)
        self.trunks = []     # SIP trunk pool (runtime dicts, see set_trunks)
        self._trunks_mtime = None
        self._users = {}     # gateway users from config/users.json
        self._users_mtime = None
        self._reg_call_id = new_call_id()
        try:
            self.public_ip = socket.gethostbyname(socket.gethostname())
        except Exception:
            self.public_ip = cfg.local_ip if cfg.local_ip != "0.0.0.0" else "127.0.0.1"
        # prompts (loaded lazily — missing file = English fallback tone, no crash)
        # sounds_dir resolves from project root when cwd-relative path misses
        # (Heroku panel runs under panel/, CLI may run from anywhere).
        sounds_dir = cfg.sounds_dir
        if not os.path.isabs(sounds_dir) and not os.path.isdir(sounds_dir):
            root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
            if os.path.isdir(os.path.join(root, sounds_dir)):
                sounds_dir = os.path.join(root, sounds_dir)
        self.prompts = {}
        for name in ("callback-welcome", "callback-ask-number", "callback-dialing",
                     "callback-failed", "callback-invalid"):
            p = os.path.join(sounds_dir, name + ".wav")
            try:
                self.prompts[name] = load_wav_ulaw(p)
            except Exception as e:
                log.warning("prompt %s missing: %s", name, e)

    # ---------- helpers ----------
    def _next_cseq(self):
        self._cseq += 1
        return self._cseq

    def _next_rtp_port(self):
        self._rtp_next += 2
        if self._rtp_next > 20000:
            self._rtp_next = self.cfg.rtp_base
        return self._rtp_next

    def _send(self, data, addr):
        self.sock.sendto(data, addr)

    def _sip_ip(self):
        """IP the provider sees in Via / Contact / SDP.
        the operator-r kotha thik: IP tailscale exit node er-i hote hobe — kintu
        100.64.0.10 (Tailscale IP) sudhu tailnet er vitore chole, internet e
        jay na. amarip.net dekhbe exit node (ImmortalWrt router) er PUBLIC BD IP.
        Tai: exit node join korar por asol egress public IP auto-detect kore
        (api.ipify.org — oitao exit node diyei jay) setai Via/Contact/SDP te
        boshano hoy. EXIT_NODE_IP jodi public IP hoy tobe setai use hobe;
        100.x/10.x/192.168.x hole seta sudhu route-er porichoy, signalling IP na.
        Via-te `rport` thakay provider reply dey asol packet source-ei."""
        env_ip = (os.environ.get("SIP_PUBLIC_IP")
                  or os.environ.get("EXIT_NODE_IP")
                  or os.environ.get("PUBLIC_IP") or "")
        if env_ip and not _is_private_ip(env_ip):
            return env_ip
        detected = detect_egress_ip()
        if detected:
            return detected
        return env_ip or self.public_ip

    def _local_ip_for(self, addr):
        return self._sip_ip()

    # ---------- SIP trunk pool ----------
    # Admin adds SIP accounts (panel -> config/trunks.json / panel sync), each
    # with max_calls. User call dile jei SIP free thakbe (active < max_calls)
    # oi SIP diyei call jabe — least-loaded free trunk first.
    def set_trunks(self, configs):
        """Reconcile trunk pool from config list (panel/file). Runtime state
        (active calls, registration) survives for trunks that stay."""
        old = {t["id"]: t for t in self.trunks}
        new = []
        for c in configs or []:
            tid = c.get("id") or f"{c.get('sip_user','')}@{c.get('sip_host','')}"
            t = old.get(tid, {"active": 0, "registered": False, "reg_call_id": new_call_id()})
            t.update({"id": tid,
                      "host": c.get("sip_host", ""),
                      "port": int(c.get("sip_port", self.cfg.sip_port)),
                      "user": c.get("sip_user", ""),
                      "pass": c.get("sip_pass", ""),
                      "max_calls": max(1, int(c.get("max_calls", self.cfg.default_max_calls))),
                      "enabled": bool(c.get("enabled", True))})
            new.append(t)
        if not new and self.cfg.sip_host and self.cfg.sip_user:
            # Backward compat: single trunk from classic config.
            t = old.get("main", {"active": 0, "registered": False, "reg_call_id": new_call_id()})
            t.update({"id": "main", "host": self.cfg.sip_host, "port": self.cfg.sip_port,
                      "user": self.cfg.sip_user, "pass": self.cfg.sip_pass,
                      "max_calls": self.cfg.default_max_calls, "enabled": True})
            new = [t]
        self.trunks = new
        if new:
            self._reg_call_id = new[0]["reg_call_id"]
        log.info("Trunk pool: %s", ", ".join(
            f"{t['user']}@{t['host']} (max {t['max_calls']}, active {t['active']}"
            f"{'' if t['enabled'] else ', disabled'})" for t in new) or "(none)")

    def _load_trunks_file(self):
        """Local config/trunks.json (router all-in-one: panel writes, engine
        reads; mtime reload so panel edits apply without restart)."""
        cfg = self.cfg
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        for cand in (cfg.trunks_file, os.path.join(root, cfg.trunks_file)):
            try:
                mtime = os.path.getmtime(cand)
            except OSError:
                continue
            if self._trunks_mtime != mtime:
                try:
                    data = json.load(open(cand))
                    self._trunks_mtime = mtime
                    self.set_trunks(data.get("trunks", []))
                except Exception as e:
                    log.warning("trunks.json load failed: %s", e)
            return True
        return False

    def pick_trunk(self):
        """Least-loaded enabled trunk with a free slot, else None."""
        free = [t for t in self.trunks if t["enabled"] and t["active"] < t["max_calls"]]
        if not free:
            return None
        return min(free, key=lambda t: t["active"])

    def _release_pend_slot(self, pend):
        if pend.get("counted") and pend.get("trunk") is not None:
            pend["trunk"]["active"] = max(0, pend["trunk"]["active"] - 1)
            pend["counted"] = False

    def _release_leg_slot(self, leg):
        if leg is not None and leg.counted and leg.trunk is not None:
            leg.trunk["active"] = max(0, leg.trunk["active"] - 1)
            leg.counted = False

    # ---------- REGISTER ----------
    def register(self, trunk=None, auth_header=None):
        cfg = self.cfg
        if not self.trunks:
            self.set_trunks([])
        trunk = trunk or (self.trunks[0] if self.trunks else None)
        if trunk is None:
            return
        uri = f"sip:{trunk['host']}:{trunk['port']}"
        cseq = self._next_cseq()
        branch = new_branch()
        extra = [f"Expires: 300"] if not auth_header else None
        req = build("REGISTER", uri, local_ip=self._local_ip_for((trunk["host"], trunk["port"])),
                    local_port=cfg.local_port, from_user=trunk["user"], from_host=trunk["host"],
                    to_user=trunk["user"], to_host=trunk["host"], call_id=trunk["reg_call_id"],
                    cseq=cseq, branch=branch, contact_user=trunk["user"],
                    auth_header=auth_header, extra=extra, user_agent=cfg.user_agent)
        self._pending[trunk["reg_call_id"]] = {"type": "register", "cseq": cseq, "trunk": trunk}
        self._send(req, (trunk["host"], trunk["port"]))
        log.info("REGISTER sent to %s (%s)", uri, trunk["user"])

    def _handle_register_response(self, msg, addr, trunk=None):
        trunk = trunk or (self.trunks[0] if self.trunks else None)
        if trunk is None:
            return
        if msg.status_code == 401:
            auth = parse_www_authenticate(msg.get("www-authenticate"))
            if not auth.get("nonce"):
                return
            uri = f"sip:{trunk['host']}:{trunk['port']}"
            hdr = digest_response(trunk["user"], trunk["pass"],
                                  auth.get("realm", ""), auth["nonce"], "REGISTER", uri)
            self.register(trunk, auth_header=hdr)
        elif msg.status_code == 200:
            trunk["registered"] = True
            self.registered = any(t.get("registered") for t in self.trunks)
            log.info("REGISTERED ✓ %s@%s", trunk["user"], trunk["host"])

    # ---------- outgoing INVITE (callback / dial) ----------
    def invite(self, dest_number, kind, caller_for_callback=None, trunk=None):
        """Outgoing INVITE via a trunk from the pool. No trunk given -> pick
        the least-loaded free one (falls back to first enabled for own calls)."""
        cfg = self.cfg
        if trunk is None:
            trunk = self.pick_trunk() or next((t for t in self.trunks if t["enabled"]), None)
        if trunk is None:
            self.set_trunks([])
            trunk = self.trunks[0] if self.trunks else None
        if trunk is None:
            log.warning("INVITE %s: no trunk configured", dest_number)
            return None
        rtp_port = self._next_rtp_port()
        call_id = new_call_id()
        cseq = self._next_cseq()
        branch = new_branch()
        from_tag = new_tag()
        local_ip = self._local_ip_for((trunk["host"], trunk["port"]))
        sdp = sdp_offer(local_ip, rtp_port)
        req = build("INVITE", f"sip:{dest_number}@{trunk['host']}:{trunk['port']}",
                    local_ip=local_ip, local_port=cfg.local_port,
                    from_user=trunk["user"], from_host=trunk["host"],
                    to_user=dest_number, to_host=trunk["host"],
                    call_id=call_id, cseq=cseq, branch=branch,
                    contact_user=trunk["user"], body=sdp,
                    from_tag=from_tag, user_agent=cfg.user_agent)
        trunk["active"] += 1
        self._pending[call_id] = {"type": kind, "cseq": cseq, "rtp_port": rtp_port,
                                  "dest": dest_number, "caller": caller_for_callback,
                                  "from_tag": from_tag, "to_tag": None, "branch": branch,
                                  "trunk": trunk, "counted": True}
        self._send(req, (trunk["host"], trunk["port"]))
        log.info("INVITE (%s) -> %s via trunk %s (active %s/%s)",
                 kind, dest_number, trunk["user"], trunk["active"], trunk["max_calls"])
        return call_id

    # ---------- incoming ----------
    def _handle_invite(self, msg, addr):
        cfg = self.cfg
        caller = msg.get("from")
        # extract caller number from From: <sip:017...@...>
        import re
        m = re.search(r"sip:(\+?\d+)@", caller)
        caller_num = m.group(1) if m else "unknown"
        # Gateway user calling out? (created user/pass, relay via trunk number)
        if cfg.gateway_enabled:
            gw_user = self._uri_user(caller).lower()
            if gw_user and gw_user in self._load_users():
                self._handle_gateway_invite(msg, addr, gw_user)
                return
        log.info("Incoming INVITE from %s to %s", caller_num, msg.uri)
        # 100 Trying first
        self._send(build_response(msg, 100, "Trying", local_ip=self._sip_ip(),
                                  local_port=cfg.local_port), addr)
        if cfg.allowed and caller_num not in cfg.allowed and ("+880" + caller_num[1:] if caller_num.startswith("01") else caller_num) not in cfg.allowed:
            self._send(build_response(msg, 403, "Forbidden", local_ip=self._sip_ip(),
                                      local_port=cfg.local_port, to_tag=new_tag()), addr)
            log.warning("Rejected (not in allowlist): %s", caller_num)
            return
        # REJECT: 486 Busy Here — no answer, no charge. Then callback.
        self._send(build_response(msg, 486, "Busy Here", local_ip=self._sip_ip(),
                                  local_port=cfg.local_port, to_tag=new_tag()), addr)
        log.info("REJECTED 486 %s — callback in %ss", caller_num, cfg.callback_delay)
        threading.Timer(cfg.callback_delay, self.invite,
                        args=(caller_num, "callback")).start()

    def _handle_bye(self, msg, addr):
        leg = self._legs.pop(msg.get("call-id"), None)
        log.info("BYE received (call-id %s, leg %s)", msg.get("call-id"),
                 leg.remote_uri if leg else "unknown")
        self._send(build_response(msg, 200, "OK", local_ip=self._sip_ip(),
                                  local_port=self.cfg.local_port, to_tag=new_tag()), addr)
        if leg:
            self._teardown_leg(leg)

    def _teardown_leg(self, leg):
        """Hang up properly: BYE the answered peer, CANCEL a still-ringing
        peer INVITE, stop RTP, drop dialog state."""
        peer = leg.peer
        leg.peer = None
        self._release_leg_slot(leg)
        if peer is not None:
            peer.peer = None
            self._release_leg_slot(peer)
            self._legs.pop(peer.call_id, None)
            if peer.rtp:
                peer.rtp.stop()
            if peer.answered:
                self._send_bye(peer)
        # Ringing (unanswered) INVITEs of the same pair must be CANCELled,
        # else the other phone keeps ringing after hangup.
        pair = leg.pair or (peer.pair if peer else None)
        if pair is not None:
            for cid, pend in list(self._pending.items()):
                if pend.get("pair") is pair and pend.get("type") in ("calltwo-a", "calltwo-b"):
                    self._send_cancel(cid)
        self._legs.pop(leg.call_id, None)
        if leg.rtp:
            leg.rtp.stop()

    def _send_bye(self, leg, auth_header=None):
        """BYE with the dialog's real tags. If the provider challenges it
        (401 + nonce), _handle_response resends THIS BYE with digest auth —
        never a fresh INVITE (that was the 'nonce niye abar hangup' bug)."""
        cfg = self.cfg
        cseq = self._next_cseq()
        leg.bye_cseq = cseq
        req = build("BYE", leg.remote_uri, local_ip=self._sip_ip(), local_port=cfg.local_port,
                    from_user=leg.local_user or cfg.sip_user,
                    from_host=leg.local_host or cfg.sip_host,
                    to_user=leg.remote_user or leg.dest,
                    to_host=leg.remote_host or cfg.sip_host,
                    call_id=leg.call_id, cseq=cseq, branch=new_branch(),
                    from_tag=leg.local_tag or leg.from_tag,
                    to_tag=leg.remote_tag or leg.to_tag,
                    auth_header=auth_header, user_agent=cfg.user_agent)
        self._pending[leg.call_id] = {"type": "bye", "leg": leg, "dest": leg.dest,
                                      "cseq": cseq, "from_tag": leg.local_tag,
                                      "to_tag": leg.remote_tag, "trunk": leg.trunk}
        self._send(req, leg.addr or (cfg.sip_host, cfg.sip_port))
        log.info("BYE sent (%s -> %s)", leg.kind or "leg", leg.dest or leg.remote_uri)

    def _send_cancel(self, call_id, auth_header=None):
        """CANCEL a ringing outgoing INVITE (same branch + CSeq as the INVITE)."""
        pend = self._pending.get(call_id)
        if not pend or pend.get("type") in ("bye", "cancel", "register"):
            return
        cfg = self.cfg
        trunk = pend.get("trunk") or {"host": cfg.sip_host, "port": cfg.sip_port, "user": cfg.sip_user}
        req = build("CANCEL", f"sip:{pend['dest']}@{trunk['host']}:{trunk['port']}",
                    local_ip=self._sip_ip(), local_port=cfg.local_port,
                    from_user=trunk["user"], from_host=trunk["host"],
                    to_user=pend["dest"], to_host=trunk["host"],
                    call_id=call_id, cseq=pend["cseq"],
                    branch=pend.get("branch") or new_branch(),
                    from_tag=pend.get("from_tag"), to_tag=pend.get("to_tag"),
                    auth_header=auth_header, user_agent=cfg.user_agent)
        self._send(req, (trunk["host"], trunk["port"]))
        log.info("CANCEL sent (%s -> %s)", pend.get("type"), pend.get("dest"))

    # ---------- outgoing responses (callback IVR + bridge) ----------
    def _resend_with_auth(self, msg, pend, addr, method):
        """401/407 nonce challenge: resend the SAME method with digest auth.
        (Bug fixed: a challenged BYE used to resend an INVITE — the call
        came back after hangup. Method now comes from the CSeq.)"""
        auth = parse_www_authenticate(msg.get("www-authenticate") or msg.get("proxy-authenticate"))
        if not auth.get("nonce"):
            return
        cfg = self.cfg
        call_id = msg.get("call-id")
        trunk = pend.get("trunk") or (pend["leg"].trunk if pend.get("leg") is not None else None) \
            or {"host": cfg.sip_host, "port": cfg.sip_port, "user": cfg.sip_user, "pass": cfg.sip_pass}
        if method == "BYE" and pend.get("leg") is not None:
            leg = pend["leg"]
            hdr = digest_response(trunk["user"], trunk["pass"], auth.get("realm", ""),
                                  auth["nonce"], "BYE", leg.remote_uri)
            self._send_bye(leg, auth_header=hdr)
            return
        uri = f"sip:{pend['dest']}@{trunk['host']}:{trunk['port']}"
        hdr = digest_response(trunk["user"], trunk["pass"], auth.get("realm", ""),
                              auth["nonce"], method, uri)
        if method == "CANCEL":
            self._send_cancel(call_id, auth_header=hdr)
            return
        # INVITE (default): new CSeq + branch, SAME From tag (same dialog).
        local_ip = self._local_ip_for(addr)
        sdp = sdp_offer(local_ip, pend["rtp_port"])
        pend["cseq"] = self._next_cseq()
        pend["branch"] = new_branch()
        req = build("INVITE", uri, local_ip=local_ip, local_port=cfg.local_port,
                    from_user=trunk["user"], from_host=trunk["host"],
                    to_user=pend["dest"], to_host=trunk["host"],
                    call_id=call_id, cseq=pend["cseq"], branch=pend["branch"],
                    contact_user=trunk["user"], body=sdp, auth_header=hdr,
                    from_tag=pend.get("from_tag"), user_agent=cfg.user_agent)
        self._send(req, addr)

    def _send_ack(self, msg, pend, addr):
        cfg = self.cfg
        trunk = pend.get("trunk") or {"host": cfg.sip_host, "port": cfg.sip_port, "user": cfg.sip_user}
        req = build("ACK", f"sip:{pend['dest']}@{trunk['host']}:{trunk['port']}",
                    local_ip=self._sip_ip(), local_port=cfg.local_port,
                    from_user=trunk["user"], from_host=trunk["host"],
                    to_user=pend["dest"], to_host=trunk["host"],
                    call_id=msg.get("call-id"), cseq=pend["cseq"],
                    branch=new_branch(), from_tag=pend.get("from_tag"),
                    to_tag=pend.get("to_tag"), user_agent=cfg.user_agent)
        self._send(req, addr)

    def _make_leg(self, msg, pend, remote_ip, remote_port, addr):
        """Established outgoing dialog leg with full session state."""
        call_id = msg.get("call-id")
        rtp = self._make_rtp(pend, remote_ip, remote_port)
        trunk = pend.get("trunk") or {"host": self.cfg.sip_host, "port": self.cfg.sip_port,
                                      "user": self.cfg.sip_user}
        leg = CallLeg(call_id, f"sip:{pend['dest']}@{trunk['host']}:{trunk['port']}", rtp=rtp)
        leg.trunk = pend.get("trunk")
        leg.counted = bool(pend.get("counted"))
        leg.dest = pend["dest"]
        leg.addr = addr
        leg.kind = pend["type"]
        leg.local_tag = pend.get("from_tag")
        leg.from_tag = leg.local_tag
        leg.remote_tag = pend.get("to_tag") or _tag_of(msg.get("to"))
        leg.to_tag = leg.remote_tag
        leg.local_user = trunk["user"]
        leg.local_host = trunk["host"]
        leg.remote_user = pend["dest"]
        leg.remote_host = trunk["host"]
        leg.answered = True
        leg.pair = pend.get("pair")
        leg.cseq = pend["cseq"]
        self._legs[call_id] = leg
        return leg

    def _handle_response(self, msg, addr):
        cseq_method = msg.get("cseq", "").split()[-1].upper() if msg.get("cseq") else ""
        if cseq_method == "REGISTER":
            if msg.status_code not in (401, 200):
                log.warning("REGISTER response: %s %s", msg.status_code, msg.reason or "")
            pend = self._pending.get(msg.get("call-id")) or {}
            self._handle_register_response(msg, addr, pend.get("trunk"))
            return
        pend = self._pending.get(msg.get("call-id"))
        if not pend:
            # Retransmitted 200 OK for an established leg: re-ACK it.
            leg = self._legs.get(msg.get("call-id"))
            if leg is not None and msg.status_code == 200 and cseq_method == "INVITE":
                self._send_ack(msg, {"dest": leg.dest, "cseq": leg.cseq,
                                     "from_tag": leg.local_tag,
                                     "to_tag": leg.remote_tag,
                                     "trunk": leg.trunk}, addr)
                return
            log.warning("Response %s %s (%s) for unknown Call-ID %s — ignore",
                        msg.status_code, msg.reason or "", cseq_method, msg.get("call-id"))
            return
        to_tag = _tag_of(msg.get("to"))
        if to_tag:
            pend["to_tag"] = to_tag
            leg = self._legs.get(msg.get("call-id"))
            if leg is not None and not leg.remote_tag:
                leg.remote_tag = to_tag
                leg.to_tag = to_tag
        log.info("Response (%s %s -> %s): %s %s", cseq_method, pend["type"],
                 pend.get("dest", ""), msg.status_code, msg.reason or "")
        if msg.status_code in (401, 407):
            self._resend_with_auth(msg, pend, addr, cseq_method)
            return
        if cseq_method == "BYE":
            self._pending.pop(msg.get("call-id"), None)
            return
        if cseq_method == "CANCEL":
            return  # 200 to CANCEL; the INVITE itself then gets 487
        if msg.status_code == 200 and cseq_method == "INVITE":
            self._send_ack(msg, pend, addr)
            if msg.get("session-expires"):
                log.info("Session-Expires: %s (refresher=%s)",
                         msg.get("session-expires"), msg.get("session-refresher") or "?")
            remote_ip, remote_port, _ = sdp_parse(msg.body)
            if not remote_ip:
                log.warning("200 OK without SDP media — dropping leg")
                self._pending.pop(msg.get("call-id"), None)
                return
            kind = pend["type"]
            self._pending.pop(msg.get("call-id"), None)
            if kind == "callback":
                threading.Thread(target=self._ivr_session, args=(msg, pend, remote_ip, remote_port, addr), daemon=True).start()
            elif kind == "dial":
                threading.Thread(target=self._bridge_leg, args=(msg, pend, remote_ip, remote_port, addr), daemon=True).start()
            elif kind in ("calltwo-a", "calltwo-b"):
                threading.Thread(target=self._calltwo_leg, args=(msg, pend, remote_ip, remote_port, addr), daemon=True).start()
            elif kind == "gateway-trunk":
                threading.Thread(target=self._gateway_trunk_answered, args=(msg, pend, remote_ip, remote_port, addr), daemon=True).start()
            return
        if msg.status_code >= 400 and cseq_method == "INVITE":
            # Final error (402 Payment Required, 403, 404, 486 Busy, 603...).
            # ACK it (SIP requires ACK for final INVITE responses) and mark the
            # leg/pair failed so callers stop waiting instead of timing out.
            self._send_ack(msg, pend, addr)
            pend["failed"] = f"{msg.status_code} {msg.reason or ''}".strip()
            pair = pend.get("pair")
            if pair is not None and not pair.get("failed"):
                pair["failed"] = pend["failed"]
                pair["failed_leg"] = pend["type"]
            log.warning("Call failed (%s -> %s): %s", pend["type"], pend["dest"], pend["failed"])
            self._release_pend_slot(pend)
            self._pending.pop(msg.get("call-id"), None)
            if pend["type"] == "gateway-trunk":
                self._gateway_trunk_failed(msg, pend)
            return

    def _make_rtp(self, pend, remote_ip, remote_port):
        # RTP socket binds 0.0.0.0 (all interfaces, incl. Tailscale); SDP
        # advertises the spoofed BD IP (EXIT_NODE_IP) via sdp_offer(local_ip).
        rtp = RtpSession("0.0.0.0", pend["rtp_port"], remote_ip, remote_port)
        rtp.start()
        return rtp

    def _ivr_session(self, msg, pend, remote_ip, remote_port, addr):
        """Callback leg answered: play prompt, collect DTMF until '#', dial dest."""
        call_id = msg.get("call-id")
        leg = self._make_leg(msg, pend, remote_ip, remote_port, addr)
        rtp = leg.rtp
        log.info("Callback answered — IVR for %s", pend["dest"])
        digits = []
        done = threading.Event()

        def on_digit(d):
            digits.append(d)
            log.info("DTMF: %s (so far %s)", d, "".join(digits))
            if d == "#":
                done.set()

        rtp.on_digit = on_digit
        for name in ("callback-welcome", "callback-ask-number"):
            if name in self.prompts:
                rtp.play_wav(self.prompts[name], stop_event=done)
                if done.is_set():
                    break
        done.wait(timeout=30)
        dest = "".join(digits).rstrip("#")
        if not dest or not (10 <= len(dest) <= 15) or not dest.isdigit():
            log.warning("Invalid dest '%s'", dest)
            if "callback-invalid" in self.prompts:
                rtp.play_wav(self.prompts["callback-invalid"])
            rtp.stop()
            self._send_bye(leg)
            return
        norm = normalize_number(dest)
        log.info("Dialling %s -> %s", dest, norm)
        if "callback-dialing" in self.prompts:
            rtp.play_wav(self.prompts["callback-dialing"])
        # dial dest; bridge swaps on_audio when dest answers
        dest_call_id = self.invite(norm, "dial")
        self._pending[dest_call_id]["callback_leg"] = leg
        # keep IVR RTP alive until bridge (bridge swaps on_audio); wait for hangup
        while leg.call_id in self._legs and self.running:
            time.sleep(0.5)

    def _bridge_leg(self, msg, pend, remote_ip, remote_port, addr):
        leg_b = self._make_leg(msg, pend, remote_ip, remote_port, addr)
        rtp_b = leg_b.rtp
        leg_a = pend.get("callback_leg")
        if not leg_a:
            log.warning("No callback leg to bridge to")
            rtp_b.stop()
            self._send_bye(leg_b)
            return
        leg_a.peer, leg_b.peer = leg_b, leg_a
        # bridge: forward ulaw audio both ways
        leg_a.rtp.on_audio = lambda payload: rtp_b.send_audio_frame(payload)
        rtp_b.on_audio = lambda payload: leg_a.rtp.send_audio_frame(payload)
        log.info("BRIDGED ✓ %s <-> %s — kotha cholche", leg_a.remote_uri, leg_b.remote_uri)

    # ---------- call two numbers and bridge them together ----------
    def dial_two(self, number_a, number_b):
        """Call A, when A answers call B, when B answers bridge A <-> B.
        Returns the shared pair dict: {"a_num","b_num","a_leg","b_leg","bridged"}.
        Numbers are normalized to +880... first."""
        pair = {"a_num": normalize_number(number_a), "b_num": normalize_number(number_b),
                "a_leg": None, "b_leg": None, "bridged": False, "failed": None,
                "a_call_id": None, "b_call_id": None}
        call_id = self.invite(pair["a_num"], "calltwo-a")
        pair["a_call_id"] = call_id
        self._pending[call_id]["pair"] = pair
        log.info("CALL-TWO started: %s then %s", pair["a_num"], pair["b_num"])
        return pair

    def _calltwo_leg(self, msg, pend, remote_ip, remote_port, addr):
        leg = self._make_leg(msg, pend, remote_ip, remote_port, addr)
        pair = pend.get("pair", {})
        leg.pair = pair
        if pend["type"] == "calltwo-a":
            pair["a_leg"] = leg
            log.info("CALL-TWO: A answered (%s) — dialling B %s", pend["dest"], pair.get("b_num"))
            b_call_id = self.invite(pair["b_num"], "calltwo-b")
            pair["b_call_id"] = b_call_id
            self._pending[b_call_id]["pair"] = pair
        else:
            pair["b_leg"] = leg
            log.info("CALL-TWO: B answered (%s)", pend["dest"])
        if pair.get("a_leg") and pair.get("b_leg") and not pair.get("bridged"):
            pair["bridged"] = True
            leg_a, leg_b = pair["a_leg"], pair["b_leg"]
            leg_a.peer, leg_b.peer = leg_b, leg_a
            leg_a.rtp.on_audio = lambda payload: leg_b.rtp.send_audio_frame(payload)
            leg_b.rtp.on_audio = lambda payload: leg_a.rtp.send_audio_frame(payload)
            log.info("BRIDGED ✓ CALL-TWO %s <-> %s — duijon kotha bolche", leg_a.remote_uri, leg_b.remote_uri)

    # ---------- SIP gateway relay (created users -> trunk number) ----------
    # Admin creates user/pass in the panel (config/users.json, HA1 hashes).
    # Users register here (digest auth) and call out: the call leaves via the
    # amarip trunk, so the other side sees the TRUNK number (09649000002),
    # never the created username. Like a relay.
    def _load_users(self):
        """users.json with mtime cache — panel edits apply without restart."""
        cfg = self.cfg
        root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
        for cand in (cfg.users_file, os.path.join(root, cfg.users_file)):
            try:
                mtime = os.path.getmtime(cand)
            except OSError:
                continue
            if getattr(self, "_users_mtime", None) != mtime:
                try:
                    data = json.load(open(cand))
                    self._users = data.get("users", {})
                    self._users_mtime = mtime
                    log.info("Gateway users loaded: %s", ", ".join(sorted(self._users)) or "(none)")
                except Exception as e:
                    log.warning("users.json load failed: %s", e)
            return self._users
        return getattr(self, "_users", {})

    def _new_nonce(self):
        import secrets as _secrets
        nonce = _secrets.token_hex(16)
        now = time.time()
        self._nonces = {n: exp for n, exp in self._nonces.items() if exp > now}
        self._nonces[nonce] = now + 300
        return nonce

    def _auth_locked(self, addr):
        """Scanner lockout: 10 failed auths in 5 min -> ignore IP for 5 min."""
        now = time.time()
        fails = [t for t in self._auth_fails.get(addr[0], []) if now - t < 300]
        self._auth_fails[addr[0]] = fails
        return len(fails) >= 10

    def _auth_failed(self, addr):
        self._auth_fails.setdefault(addr[0], []).append(time.time())

    def _challenge(self, msg, addr):
        realm = self.cfg.gateway_realm
        extra = [f'WWW-Authenticate: Digest realm="{realm}", nonce="{self._new_nonce()}", '
                 f'algorithm=MD5, qop="auth"']
        self._send(build_response(msg, 401, "Unauthorized", local_ip=self._sip_ip(),
                                  local_port=self.cfg.local_port, extra=extra), addr)

    def _verify_digest(self, msg, method):
        """Returns username if Authorization digest is valid for a gateway
        user, else None. HA1 comes from users.json (no plaintext passwords)."""
        import hmac as _hmac
        auth = parse_www_authenticate(msg.get("authorization"))
        username = (auth.get("username") or "").lower()
        users = self._load_users()
        rec = users.get(username)
        if not rec or not rec.get("enabled", True) or not rec.get("ha1"):
            return None
        nonce = auth.get("nonce", "")
        if self._nonces.get(nonce, 0) < time.time():
            return None
        uri = auth.get("uri", "")
        ha2 = hashlib.md5(f"{method}:{uri}".encode()).hexdigest()
        if auth.get("qop"):
            expected = hashlib.md5(
                f"{rec['ha1']}:{nonce}:{auth.get('nc','')}:{auth.get('cnonce','')}"
                f":{auth['qop']}:{ha2}".encode()).hexdigest()
        else:
            expected = hashlib.md5(f"{rec['ha1']}:{nonce}:{ha2}".encode()).hexdigest()
        if _hmac.compare_digest(expected, auth.get("response", "")):
            return username
        return None

    @staticmethod
    def _uri_user(uri):
        import re as _re
        m = _re.search(r"sip:([^@;>]+)@", uri or "")
        return m.group(1) if m else ""

    @staticmethod
    def _uri_host(uri):
        import re as _re
        m = _re.search(r"sip:[^@;>]+@([^:;>]+)", uri or "")
        return m.group(1) if m else ""

    def _handle_register(self, msg, addr):
        """Gateway registrar: digest auth, then bind user -> contact addr."""
        if self._auth_locked(addr):
            log.warning("REGISTER dropped (auth lockout): %s", addr[0])
            return
        username = self._uri_user(msg.get("to")).lower() or self._uri_user(msg.get("from")).lower()
        users = self._load_users()
        if username not in users or not users[username].get("enabled", True):
            self._auth_failed(addr)
            self._send(build_response(msg, 403, "Forbidden", local_ip=self._sip_ip(),
                                      local_port=self.cfg.local_port), addr)
            log.warning("REGISTER rejected (unknown/disabled user): %s", username)
            return
        if not msg.get("authorization"):
            self._challenge(msg, addr)
            return
        if self._verify_digest(msg, "REGISTER") != username:
            self._auth_failed(addr)
            self._send(build_response(msg, 403, "Forbidden", local_ip=self._sip_ip(),
                                      local_port=self.cfg.local_port), addr)
            log.warning("REGISTER auth failed: %s", username)
            return
        try:
            expires = int(msg.get("expires") or 3600)
        except ValueError:
            expires = 3600
        contact = msg.get("contact") or f"<sip:{username}@{addr[0]}:{addr[1]}>"
        if expires <= 0:
            self._bindings.pop(username, None)
            log.info("Gateway user unregistered: %s", username)
        else:
            self._bindings[username] = {"addr": addr, "contact": contact,
                                        "expires_at": time.time() + expires}
            log.info("Gateway user registered: %s from %s:%s (expires %ss)",
                     username, addr[0], addr[1], expires)
        extra = [f"Contact: {contact}", f"Expires: {expires}"]
        self._send(build_response(msg, 200, "OK", local_ip=self._sip_ip(),
                                  local_port=self.cfg.local_port, extra=extra), addr)

    def _handle_gateway_invite(self, msg, addr, username):
        """Authenticated gateway user calling out -> relay via trunk number."""
        cfg = self.cfg
        if self._auth_locked(addr):
            log.warning("Gateway INVITE dropped (auth lockout): %s", addr[0])
            return
        if not msg.get("authorization"):
            self._challenge(msg, addr)
            return
        if self._verify_digest(msg, "INVITE") != username:
            self._auth_failed(addr)
            self._send(build_response(msg, 403, "Forbidden", local_ip=self._sip_ip(),
                                      local_port=cfg.local_port, to_tag=new_tag()), addr)
            log.warning("Gateway INVITE auth failed: %s", username)
            return
        dialled = self._uri_user(msg.uri)
        dest = normalize_number(dialled)
        # Jei SIP free ache oi SIP diyei call jabe (per-SIP max call limit).
        if not getattr(self, "_config_sync", None):
            self._load_trunks_file()   # panel e notun SIP add hole sathe sathe nao
        trunk = self.pick_trunk()
        if trunk is None:
            self._send(build_response(msg, 503, "Service Unavailable",
                                      local_ip=self._sip_ip(), local_port=cfg.local_port,
                                      to_tag=new_tag()), addr)
            log.warning("Gateway call %s -> %s: sob SIP busy (max call full)",
                        username, dest)
            return
        log.info("Gateway call: %s -> %s (via trunk %s)", username, dest, trunk["user"])
        self._send(build_response(msg, 100, "Trying", local_ip=self._sip_ip(),
                                  local_port=cfg.local_port), addr)
        user_rtp_port = self._next_rtp_port()
        user_remote_ip, user_remote_port, _ = sdp_parse(msg.body)
        leg = CallLeg(msg.get("call-id"),
                      f"sip:{username}@{addr[0]}:{addr[1]}")
        leg.dest = dest
        leg.addr = addr
        leg.kind = "gateway-user"
        leg.local_tag = new_tag()
        leg.from_tag = leg.local_tag
        leg.remote_tag = _tag_of(msg.get("from"))
        leg.to_tag = leg.remote_tag
        leg.local_user = trunk["user"]        # other side sees trunk number
        leg.remote_user = username
        leg.local_host = self._uri_host(msg.get("to")) or cfg.gateway_realm
        leg.remote_host = self._uri_host(msg.get("from")) or cfg.gateway_realm
        leg.invite_msg = msg
        leg.user_rtp_port = user_rtp_port
        leg.user_remote = (user_remote_ip, user_remote_port)
        self._legs[leg.call_id] = leg
        # Ringing to the user while the trunk leg rings.
        self._send(build_response(msg, 180, "Ringing", local_ip=self._sip_ip(),
                                  local_port=cfg.local_port, to_tag=leg.local_tag), addr)
        trunk_call_id = self.invite(dest, "gateway-trunk", trunk=trunk)
        leg.trunk_call_id = trunk_call_id
        self._pending[trunk_call_id]["user_leg"] = leg

    def _gateway_trunk_answered(self, msg, pend, remote_ip, remote_port, addr):
        trunk_leg = self._make_leg(msg, pend, remote_ip, remote_port, addr)
        user_leg = pend.get("user_leg")
        if user_leg is None or user_leg.call_id not in self._legs:
            log.warning("Gateway: user leg gone before trunk answered — BYE trunk")
            self._send_bye(trunk_leg)
            self._teardown_leg(trunk_leg)
            return
        # User-side RTP + 200 OK with our SDP, then bridge both ways.
        user_rtp = RtpSession("0.0.0.0", user_leg.user_rtp_port,
                              user_leg.user_remote[0], user_leg.user_remote[1])
        user_rtp.start()
        user_leg.rtp = user_rtp
        user_leg.answered = True
        user_leg.peer, trunk_leg.peer = trunk_leg, user_leg
        sdp = sdp_offer(self._sip_ip(), user_leg.user_rtp_port)
        self._send(build_response(user_leg.invite_msg, 200, "OK",
                                  local_ip=self._sip_ip(), local_port=self.cfg.local_port,
                                  to_tag=user_leg.local_tag, body=sdp), user_leg.addr)
        user_rtp.on_audio = lambda payload: trunk_leg.rtp.send_audio_frame(payload)
        trunk_leg.rtp.on_audio = lambda payload: user_rtp.send_audio_frame(payload)
        log.info("BRIDGED ✓ GATEWAY %s -> %s via trunk %s",
                 user_leg.remote_user, user_leg.dest,
                 trunk_leg.trunk["user"] if trunk_leg.trunk else "?")

    def _gateway_trunk_failed(self, msg, pend):
        """Trunk rejected the call (402/486/404...) — relay the error to user."""
        user_leg = pend.get("user_leg")
        if user_leg is None:
            return
        self._legs.pop(user_leg.call_id, None)
        if user_leg.invite_msg is not None:
            self._send(build_response(user_leg.invite_msg, msg.status_code,
                                      msg.reason or "Error", local_ip=self._sip_ip(),
                                      local_port=self.cfg.local_port,
                                      to_tag=user_leg.local_tag), user_leg.addr)
        log.warning("Gateway call failed for %s: %s %s",
                    user_leg.remote_user, msg.status_code, msg.reason or "")

    def _handle_cancel(self, msg, addr):
        """CANCEL from a gateway user while the trunk leg is still ringing."""
        leg = self._legs.get(msg.get("call-id"))
        self._send(build_response(msg, 200, "OK", local_ip=self._sip_ip(),
                                  local_port=self.cfg.local_port), addr)
        if leg is not None and leg.kind == "gateway-user" and not leg.answered:
            if leg.trunk_call_id:
                self._send_cancel(leg.trunk_call_id)
            self._legs.pop(leg.call_id, None)
            if leg.invite_msg is not None:
                self._send(build_response(leg.invite_msg, 487, "Request Terminated",
                                          local_ip=self._sip_ip(),
                                          local_port=self.cfg.local_port,
                                          to_tag=leg.local_tag), addr)
            log.info("Gateway call cancelled by %s", leg.remote_user)

    # ---------- main loop ----------
    def serve_forever(self):
        self.running = True
        if not self.trunks:
            if not self._load_trunks_file():
                self.set_trunks([])
        log.info("Raw SIP server listening UDP %s:%s (trunks: %s)",
                 self.cfg.local_ip, self.cfg.local_port,
                 ", ".join(t["user"] for t in self.trunks) or "none")
        # Panel sync: trunk + gateway users pulled from the Heroku panel.
        panel_url = os.environ.get("PANEL_URL", "")
        engine_token = os.environ.get("ENGINE_TOKEN", "")
        if panel_url and engine_token and not getattr(self, "_config_sync", None):
            from .config_sync import ConfigSync
            self._config_sync = ConfigSync(self, panel_url, engine_token)
            self._config_sync.poll_once()
            self._config_sync.start()
        threading.Thread(target=self._register_loop, daemon=True).start()
        while self.running:
            try:
                data, addr = self.sock.recvfrom(65535)
            except socket.timeout:
                continue
            except OSError:
                break
            if not data:
                continue
            msg = SipMessage(data)
            try:
                if msg.method == "REGISTER":
                    self._handle_register(msg, addr)
                elif msg.method == "INVITE":
                    self._handle_invite(msg, addr)
                elif msg.method == "BYE":
                    self._handle_bye(msg, addr)
                elif msg.method == "CANCEL":
                    self._handle_cancel(msg, addr)
                elif msg.method == "ACK":
                    pass
                elif msg.method == "OPTIONS":
                    self._send(build_response(msg, 200, "OK", local_ip=self._sip_ip(),
                                              local_port=self.cfg.local_port), addr)
                elif msg.status_code:
                    self._handle_response(msg, addr)
            except Exception:
                log.exception("handle %s failed", msg)

    def _register_loop(self):
        # FORCE_BD_EGRESS=1: Tailscale force — BD egress na asha porjonto
        # REGISTER korbo na. Exit node join howar sathe sathei register shuru.
        if os.environ.get("FORCE_BD_EGRESS", "") == "1":
            ip, country, is_bd = wait_for_bd_egress(timeout=600, interval=10)
            if not is_bd:
                log.warning("FORCE TAILSCALE: 10 min wait koreo BD egress ashe nai (%s, %s) — tobu register try korchi", ip or "?", country)
            else:
                log.info("FORCE TAILSCALE ✓ egress BD (%s, %s) — REGISTER shuru", ip, country)
        while self.running:
            try:
                if not getattr(self, "_config_sync", None):
                    self._load_trunks_file()
                if not self.trunks:
                    self.set_trunks([])
                for trunk in list(self.trunks):
                    if trunk["enabled"] and trunk["host"] and trunk["user"]:
                        self.register(trunk)
            except Exception:
                log.exception("register failed")
            for _ in range(240):
                if not self.running:
                    return
                time.sleep(1)

    def stop(self):
        self.running = False
        try:
            self.sock.close()
        except OSError:
            pass
