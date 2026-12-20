#!/usr/bin/env python3
"""Tests for SIP gateway relay + session/hangup fixes (mocked transport).
Covers: Groundwire User-Agent, registrar digest auth + binding, gateway
INVITE relay (From = trunk number), trunk 401 re-INVITE keeps From tag,
bridge on answer, BYE both ways, BYE 401 nonce resends BYE (not INVITE),
CANCEL of a ringing leg when the peer hangs up, trunk 402 relayed to user.
Run: python3 scripts/test_gateway.py
"""
import hashlib, json, os, sys, tempfile, time
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from sipcore.sip_message import SipMessage, digest_response, parse_www_authenticate, sdp_offer
from sipcore.callback_server import Config, CallbackServer

passed = failed = 0
def check(name, cond, extra=""):
    global passed, failed
    if cond:
        passed += 1; print(f"  PASS {name}")
    else:
        failed += 1; print(f"  FAIL {name} {extra}")

# users.json: user1 / secret123 (HA1 only, like the panel writes)
users = {"realm": "sip-gateway", "users": {
    "user1": {"ha1": hashlib.md5(b"user1:sip-gateway:secret123").hexdigest(),
              "enabled": True, "created": "2026-12-14T00:00:00"}}}
tmp = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False)
json.dump(users, tmp); tmp.close()

cfg = Config({"sip_host": "127.0.0.1", "sip_port": 15060, "sip_user": "09649000002",
              "sip_pass": "trunkpass", "sip_did": "09649000002", "allowed_numbers": [],
              "local_ip": "127.0.0.1", "local_port": 15061, "rtp_base": 12000,
              "callback_delay": 0.05, "sounds_dir": "sounds", "users_file": tmp.name})
srv = CallbackServer(cfg)
srv.running = True
sent = []
srv._send = lambda data, addr: sent.append((data, addr))
USER_ADDR = ("10.0.0.5", 5060)
PROV_ADDR = ("127.0.0.1", 15060)

def last_to(addr):
    return [d for d, a in sent if a == addr]

print("== Groundwire User-Agent ==")
srv.register()
check("REGISTER UA is Groundwire", b"User-Agent: Groundwire" in sent[-1][0], sent[-1][0][:200])
sent.clear()

print("== Registrar ==")
reg = SipMessage(b"REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKr1\r\n"
                 b"From: <sip:user1@sip-gateway>;tag=u1\r\nTo: <sip:user1@sip-gateway>\r\n"
                 b"Call-ID: reg1@phone\r\nCSeq: 1 REGISTER\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                 b"Expires: 3600\r\nContent-Length: 0\r\n\r\n")
srv._handle_register(reg, USER_ADDR)
check("REGISTER no auth -> 401 challenge", b"401 Unauthorized" in sent[-1][0] and b'nonce="' in sent[-1][0])
nonce = parse_www_authenticate(SipMessage(sent[-1][0]).get("www-authenticate"))["nonce"]
auth = digest_response("user1", "secret123", "sip-gateway", nonce, "REGISTER",
                       "sip:sip-gateway", qop="auth")
reg2 = SipMessage(("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKr2\r\n"
                   "From: <sip:user1@sip-gateway>;tag=u1\r\nTo: <sip:user1@sip-gateway>\r\n"
                   "Call-ID: reg1@phone\r\nCSeq: 2 REGISTER\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                   f"Authorization: {auth}\r\nExpires: 3600\r\nContent-Length: 0\r\n\r\n").encode())
srv._handle_register(reg2, USER_ADDR)
check("REGISTER digest ok -> 200 + binding", b"200 OK" in sent[-1][0] and "user1" in srv._bindings)
bad = digest_response("user1", "wrongpass", "sip-gateway", nonce, "REGISTER", "sip:sip-gateway", qop="auth")
reg3 = SipMessage(reg2.raw.replace(auth.encode(), bad.encode()) if hasattr(reg2, "raw") else
                  ("REGISTER sip:sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKr3\r\n"
                   "From: <sip:user1@sip-gateway>;tag=u1\r\nTo: <sip:user1@sip-gateway>\r\n"
                   "Call-ID: reg1@phone\r\nCSeq: 3 REGISTER\r\n"
                   f"Authorization: {bad}\r\nContent-Length: 0\r\n\r\n").encode())
srv._handle_register(reg3, USER_ADDR)
check("REGISTER wrong pass -> 403", b"403 Forbidden" in sent[-1][0])
sent.clear()

print("== Gateway INVITE relay ==")
sdp = sdp_offer("10.0.0.5", 40000)
inv = SipMessage(b"INVITE sip:01700000001@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKi1\r\n"
                 b"From: <sip:user1@sip-gateway>;tag=uinv1\r\nTo: <sip:01700000001@sip-gateway>\r\n"
                 b"Call-ID: gw1@phone\r\nCSeq: 1 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                 b"Content-Type: application/sdp\r\nContent-Length: " + str(len(sdp)).encode() + b"\r\n\r\n" + sdp)
srv._handle_invite(inv, USER_ADDR)
check("gateway INVITE no auth -> 401", b"401 Unauthorized" in sent[-1][0])
nonce = parse_www_authenticate(SipMessage(sent[-1][0]).get("www-authenticate"))["nonce"]
auth = digest_response("user1", "secret123", "sip-gateway", nonce, "INVITE",
                       "sip:01700000001@sip-gateway")
inv2 = SipMessage(b"INVITE sip:01700000001@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKi2\r\n"
                  b"From: <sip:user1@sip-gateway>;tag=uinv1\r\nTo: <sip:01700000001@sip-gateway>\r\n"
                  b"Call-ID: gw1@phone\r\nCSeq: 2 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                  b"Authorization: " + auth.encode() + b"\r\n"
                  b"Content-Type: application/sdp\r\nContent-Length: " + str(len(sdp)).encode() + b"\r\n\r\n" + sdp)
sent.clear()
srv._handle_invite(inv2, USER_ADDR)
to_user = last_to(USER_ADDR)
to_prov = last_to(PROV_ADDR)
check("user gets 100 + 180", len(to_user) == 2 and b"100 Trying" in to_user[0] and b"180 Ringing" in to_user[1])
check("trunk INVITE sent, From = trunk number",
      len(to_prov) == 1 and SipMessage(to_prov[0]).method == "INVITE"
      and b"From: <sip:09649000002@" in to_prov[0] and b"user1" not in to_prov[0].split(b"\r\n\r\n")[0],
      to_prov[0][:300] if to_prov else "none")
check("trunk INVITE UA Groundwire", b"User-Agent: Groundwire" in to_prov[0])
trunk_inv = SipMessage(to_prov[0])
trunk_call_id = trunk_inv.get("call-id")
from_tag_1 = trunk_inv.tag("from")
# provider challenges trunk INVITE -> authed re-INVITE, SAME From tag
sent.clear()
chal = SipMessage(("SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=x\r\n"
                   f"From: <sip:09649000002@127.0.0.1>;tag={from_tag_1}\r\n"
                   "To: <sip:+8801700000001@127.0.0.1>;tag=prov1\r\n"
                   f"Call-ID: {trunk_call_id}\r\nCSeq: 1 INVITE\r\n"
                   "WWW-Authenticate: Digest realm=\"semux.io\", nonce=\"tnonce\"\r\n"
                   "Content-Length: 0\r\n\r\n").encode())
srv._handle_response(chal, PROV_ADDR)
reinv = SipMessage(sent[-1][0])
check("trunk 401 -> authed re-INVITE same From tag",
      reinv.method == "INVITE" and b"Authorization: Digest" in sent[-1][0]
      and reinv.tag("from") == from_tag_1, f"{reinv.method} tag={reinv.tag('from')} vs {from_tag_1}")
# provider answers 200 with SDP -> user gets 200, bridged
sent.clear()
prov_sdp = sdp_offer("127.0.0.1", 30000)
ok200 = SipMessage(("SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=y\r\n"
                    f"From: <sip:09649000002@127.0.0.1>;tag={from_tag_1}\r\n"
                    "To: <sip:+8801700000001@127.0.0.1>;tag=prov1\r\n"
                    f"Call-ID: {trunk_call_id}\r\nCSeq: 2 INVITE\r\n"
                    "Content-Type: application/sdp\r\n"
                    f"Content-Length: {len(prov_sdp)}\r\n\r\n").encode() + prov_sdp)
srv._handle_response(ok200, PROV_ADDR)
time.sleep(0.3)
to_user = last_to(USER_ADDR)
check("trunk 200 -> ACK to provider", any(SipMessage(d).method == "ACK" for d in last_to(PROV_ADDR)))
check("user gets 200 OK with SDP", len(to_user) >= 1 and b"200 OK" in to_user[-1] and b"m=audio" in to_user[-1])
user_leg = srv._legs.get("gw1@phone")
trunk_leg = srv._legs.get(trunk_call_id)
check("legs bridged as peers", bool(user_leg and trunk_leg and user_leg.peer is trunk_leg and trunk_leg.peer is user_leg))

print("== Hangup: user BYE -> BYE trunk; BYE 401 nonce -> resend BYE ==")
sent.clear()
bye = SipMessage(b"BYE sip:01700000001@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKb1\r\n"
                 b"From: <sip:user1@sip-gateway>;tag=uinv1\r\nTo: <sip:01700000001@sip-gateway>;tag=" + user_leg.local_tag.encode() + b"\r\n"
                 b"Call-ID: gw1@phone\r\nCSeq: 3 BYE\r\nContent-Length: 0\r\n\r\n")
srv._handle_bye(bye, USER_ADDR)
to_prov = last_to(PROV_ADDR)
check("user BYE -> 200 to user + BYE to trunk",
      b"200 OK" in last_to(USER_ADDR)[-1] and len(to_prov) == 1 and SipMessage(to_prov[0]).method == "BYE")
bye_msg = SipMessage(to_prov[0])
check("BYE carries dialog tags", bye_msg.tag("from") == from_tag_1 and bye_msg.tag("to") == "prov1",
      f"from={bye_msg.tag('from')} to={bye_msg.tag('to')}")
sent.clear()
bye401 = SipMessage(("SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=z\r\n"
                     f"From: <sip:09649000002@127.0.0.1>;tag={from_tag_1}\r\n"
                     "To: <sip:+8801700000001@127.0.0.1>;tag=prov1\r\n"
                     f"Call-ID: {trunk_call_id}\r\nCSeq: {bye_msg.get('cseq').split()[0]} BYE\r\n"
                     "WWW-Authenticate: Digest realm=\"semux.io\", nonce=\"bnonce\"\r\n"
                     "Content-Length: 0\r\n\r\n").encode())
srv._handle_response(bye401, PROV_ADDR)
check("BYE 401 nonce -> resend BYE with auth (NOT INVITE)",
      len(sent) == 1 and SipMessage(sent[0][0]).method == "BYE" and b"Authorization: Digest" in sent[0][0],
      str([SipMessage(d).method for d, _ in sent]))

print("== CANCEL ringing leg on peer hangup (call-two) ==")
sent.clear()
pair = srv.dial_two("01700000001", "01700000002")
a_inv = SipMessage(last_to(PROV_ADDR)[-1])
a_cid = a_inv.get("call-id")
a_sdp = sdp_offer("127.0.0.1", 31000)
a200 = SipMessage(("SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=a\r\n"
                   f"From: <sip:09649000002@127.0.0.1>;tag={a_inv.tag('from')}\r\n"
                   "To: <sip:+8801700000001@127.0.0.1>;tag=pa\r\n"
                   f"Call-ID: {a_cid}\r\nCSeq: 1 INVITE\r\nContent-Type: application/sdp\r\n"
                   f"Content-Length: {len(a_sdp)}\r\n\r\n").encode() + a_sdp)
srv._handle_response(a200, PROV_ADDR)
time.sleep(0.3)
check("A answered -> B dialled", pair.get("b_call_id") is not None)
sent.clear()
a_bye = SipMessage(("BYE sip:09649000002@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15060;branch=ab\r\n"
                    "From: <sip:+8801700000001@127.0.0.1>;tag=pa\r\n"
                    f"To: <sip:09649000002@127.0.0.1>;tag={a_inv.tag('from')}\r\n"
                    f"Call-ID: {a_cid}\r\nCSeq: 2 BYE\r\nContent-Length: 0\r\n\r\n").encode())
srv._handle_bye(a_bye, PROV_ADDR)
methods = [SipMessage(d).method for d, _ in sent]
check("A hangs up while B ringing -> CANCEL B", "CANCEL" in methods, str(methods))

print("== Trunk 402 relayed to gateway user ==")
sent.clear()
inv3 = SipMessage(b"INVITE sip:01700000002@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKi3\r\n"
                  b"From: <sip:user1@sip-gateway>;tag=uinv3\r\nTo: <sip:01700000002@sip-gateway>\r\n"
                  b"Call-ID: gw2@phone\r\nCSeq: 1 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                  b"Content-Type: application/sdp\r\nContent-Length: " + str(len(sdp)).encode() + b"\r\n\r\n" + sdp)
srv._handle_invite(inv3, USER_ADDR)
nonce = parse_www_authenticate(SipMessage(sent[-1][0]).get("www-authenticate"))["nonce"]
auth = digest_response("user1", "secret123", "sip-gateway", nonce, "INVITE", "sip:01700000002@sip-gateway")
inv4 = SipMessage(b"INVITE sip:01700000002@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bKi4\r\n"
                  b"From: <sip:user1@sip-gateway>;tag=uinv3\r\nTo: <sip:01700000002@sip-gateway>\r\n"
                  b"Call-ID: gw2@phone\r\nCSeq: 2 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                  b"Authorization: " + auth.encode() + b"\r\n"
                  b"Content-Type: application/sdp\r\nContent-Length: " + str(len(sdp)).encode() + b"\r\n\r\n" + sdp)
sent.clear()
srv._handle_invite(inv4, USER_ADDR)
t_inv = SipMessage(last_to(PROV_ADDR)[-1])
t_cid = t_inv.get("call-id")
sent.clear()
pay402 = SipMessage(("SIP/2.0 402 Payment Required\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=p\r\n"
                     f"From: <sip:09649000002@127.0.0.1>;tag={t_inv.tag('from')}\r\n"
                     "To: <sip:+8801700000002@127.0.0.1>;tag=pp\r\n"
                     f"Call-ID: {t_cid}\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n").encode())
srv._handle_response(pay402, PROV_ADDR)
check("trunk 402 -> 402 relayed to user", any(b"402 Payment Required" in d for d in last_to(USER_ADDR)),
      str([d[:40] for d in last_to(USER_ADDR)]))

srv.stop()
os.unlink(tmp.name)

print("== Panel config sync + auth lockout ==")
from sipcore.config_sync import ConfigSync
srv2 = CallbackServer(cfg)
srv2.running = True
sent2 = []
srv2._send = lambda data, addr: sent2.append((data, addr))
sync = ConfigSync(srv2, "https://panel.example", "tok")
sync.apply({"sip_host": "amarip.net", "sip_user": "09649000002", "sip_pass": "x",
            "realm": "sip-gateway",
            "users": {"user1": {"ha1": users["users"]["user1"]["ha1"], "enabled": True}}})
check("sync applies trunk + users", cfg.sip_user == "09649000002" and "user1" in srv2._load_users())
for _ in range(10):
    srv2._auth_failed(("9.9.9.9", 5060))
check("auth lockout after 10 fails", srv2._auth_locked(("9.9.9.9", 5060)))
check("other IP not locked", not srv2._auth_locked(("8.8.8.8", 5060)))
srv2.stop()

print("== Trunk pool: free SIP diye call, per-SIP max limit ==")
srv3 = CallbackServer(cfg)
srv3.running = True
sent3 = []
srv3._send = lambda data, addr: sent3.append((data, addr))
srv3.set_trunks([
    {"id": "t1", "sip_host": "127.0.0.1", "sip_user": "09641111111", "sip_pass": "p1", "max_calls": 1, "enabled": True},
    {"id": "t2", "sip_host": "127.0.0.1", "sip_user": "09642222222", "sip_pass": "p2", "max_calls": 1, "enabled": True},
])
def gw_call(srv, sent, call_id, dest="01700000001"):
    sdp = sdp_offer("10.0.0.5", 40000)
    inv = SipMessage(f"INVITE sip:{dest}@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bK{call_id}\r\n"
                     f"From: <sip:user1@sip-gateway>;tag=t{call_id}\r\nTo: <sip:{dest}@sip-gateway>\r\n"
                     f"Call-ID: {call_id}@phone\r\nCSeq: 1 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                     f"Content-Type: application/sdp\r\nContent-Length: {len(sdp)}\r\n\r\n".encode() + sdp)
    srv._handle_invite(inv, USER_ADDR)
    nonce = parse_www_authenticate(SipMessage(sent[-1][0]).get("www-authenticate"))["nonce"]
    auth = digest_response("user1", "secret123", "sip-gateway", nonce, "INVITE", f"sip:{dest}@sip-gateway")
    inv2 = SipMessage(f"INVITE sip:{dest}@sip-gateway SIP/2.0\r\nVia: SIP/2.0/UDP 10.0.0.5:5060;branch=z9hG4bK{call_id}b\r\n"
                      f"From: <sip:user1@sip-gateway>;tag=t{call_id}\r\nTo: <sip:{dest}@sip-gateway>\r\n"
                      f"Call-ID: {call_id}@phone\r\nCSeq: 2 INVITE\r\nContact: <sip:user1@10.0.0.5:5060>\r\n"
                      f"Authorization: {auth}\r\n"
                      f"Content-Type: application/sdp\r\nContent-Length: {len(sdp)}\r\n\r\n".encode() + sdp)
    sent.clear()
    srv._handle_invite(inv2, USER_ADDR)
    return [d for d, a in sent if a == PROV_ADDR], [d for d, a in sent if a == USER_ADDR]

prov, _ = gw_call(srv3, sent3, "pool1")
check("call 1 via trunk1 (free)", len(prov) == 1 and b"From: <sip:09641111111@" in prov[0])
prov, _ = gw_call(srv3, sent3, "pool2")
check("call 2 via trunk2 (trunk1 full, max 1)", len(prov) == 1 and b"From: <sip:09642222222@" in prov[0])
prov, usr = gw_call(srv3, sent3, "pool3")
check("call 3: sob SIP busy -> 503", len(prov) == 0 and any(b"503" in d for d in usr))
# trunk1 call fails (402) -> slot free -> next call uses trunk1 again
t1_inv = SipMessage([d for d, a in sent3 if a == PROV_ADDR][-1]) if False else None
# find pool1 trunk call-id from pending
pool1_cid = next(cid for cid, p in srv3._pending.items()
                 if p.get("type") == "gateway-trunk" and p["trunk"]["id"] == "t1")
fail = SipMessage(("SIP/2.0 402 Payment Required\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=f\r\n"
                   "From: <sip:09641111111@127.0.0.1>;tag=x\r\nTo: <sip:+8801700000001@127.0.0.1>;tag=y\r\n"
                   f"Call-ID: {pool1_cid}\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n").encode())
srv3._handle_response(fail, PROV_ADDR)
check("402 frees trunk1 slot", srv3.trunks[0]["active"] == 0)
prov, _ = gw_call(srv3, sent3, "pool4")
check("call 4 via trunk1 again (free hoise)", len(prov) == 1 and b"From: <sip:09641111111@" in prov[0])
srv3.stop()

print(f"\n{passed} passed, {failed} failed")
sys.exit(1 if failed else 0)
