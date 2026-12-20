#!/usr/bin/env python3
"""Tests for the raw Python SIP stack — no Asterisk, no network to a provider.
Covers: SIP parse/build, digest auth, SDP, u-law roundtrip, RTP packets,
RFC2833 DTMF, WAV prompt loading, REGISTER 401->200 flow against a mock
provider, INVITE reject (486) + callback INVITE generation.
Run: python3 scripts/test_sipcore.py
"""
import os, socket, struct, sys, threading, time
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from sipcore.sip_message import (SipMessage, build, build_response, digest_response,
                                 parse_www_authenticate, sdp_offer, sdp_parse)
from sipcore.rtp import (RtpSession, load_wav_ulaw, pcm16_to_ulaw, ulaw_to_pcm16)
from sipcore.callback_server import normalize_number, Config, CallbackServer

passed = failed = 0
def check(name, cond, extra=""):
    global passed, failed
    if cond:
        passed += 1; print(f"  PASS {name}")
    else:
        failed += 1; print(f"  FAIL {name} {extra}")

print("== SIP parse/build ==")
raw = (b"INVITE sip:01712345678@sip.provider.com SIP/2.0\r\n"
       b"Via: SIP/2.0/UDP 1.2.3.4:5060;branch=z9hG4bKabc\r\n"
       b"From: <sip:01712345678@sip.provider.com>;tag=aaa\r\n"
       b"To: <sip:01712345678@sip.provider.com>\r\n"
       b"Call-ID: xyz@host\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n")
m = SipMessage(raw)
check("parse method", m.method == "INVITE", m.method)
check("parse call-id", m.get("call-id") == "xyz@host")
check("parse from tag", m.tag("from") == "aaa")
resp = SipMessage(b"SIP/2.0 200 OK\r\nCall-ID: xyz@host\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n")
check("parse status", resp.status_code == 200)
req = build("REGISTER", "sip:sip.provider.com", local_ip="127.0.0.1", local_port=5060,
            from_user="u", from_host="sip.provider.com", to_user="u", to_host="sip.provider.com",
            call_id="c@h", cseq=1, branch="z9hG4bKx")
check("build REGISTER", b"REGISTER sip:sip.provider.com SIP/2.0" in req and b"Call-ID: c@h" in req)
r200 = build_response(m, 486, "Busy Here", local_ip="127.0.0.1", local_port=5060, to_tag="t1")
check("build 486 reject", b"SIP/2.0 486 Busy Here" in r200 and b"tag=t1" in r200)

print("== digest auth ==")
h = digest_response("u", "p", "realm", "nonce1", "REGISTER", "sip:sip.provider.com")
check("digest format", 'username="u"' in h and 'response="' in h)
import hashlib
exp = hashlib.md5(f"{hashlib.md5(b'u:realm:p').hexdigest()}:nonce1:{hashlib.md5(b'REGISTER:sip:sip.provider.com').hexdigest()}".encode()).hexdigest()
check("digest value correct", f'response="{exp}"' in h, h)
check("parse www-auth", parse_www_authenticate('Digest realm="r", nonce="n1"') == {"realm": "r", "nonce": "n1"})

print("== SDP ==")
sdp = sdp_offer("127.0.0.1", 10000)
ip, port, tel = sdp_parse(sdp)
check("sdp roundtrip", (ip, port, tel) == ("127.0.0.1", 10000, True), f"{ip}:{port} tel={tel}")

print("== u-law / RTP ==")
pcm = struct.pack("<5h", 0, 1000, -1000, 8000, -8000)
ul = pcm16_to_ulaw(pcm)
back = ulaw_to_pcm16(ul)
check("ulaw roundtrip approx", abs(struct.unpack("<h", back[2:4])[0] - 1000) < 200, str(struct.unpack("<5h", back)))
s = RtpSession("127.0.0.1", 0, "127.0.0.1", 20000)
pkt = s._packet(b"\x00" * 160, pt=0)
check("rtp header", pkt[0] == 0x80 and pkt[1] == 0 and len(pkt) == 172)
s.stop()

print("== DTMF RFC2833 ==")
# NOTE: this VM blocks UDP sendto (PermissionError) — so DTMF is tested by
# injecting crafted RFC2833 packets straight into _handle_packet, no socket.
# On a VPS the same code path runs off real UDP packets (see recv_loop).
import struct as _st
got = []
rx = RtpSession("127.0.0.1", 0, "127.0.0.1", 20000)
rx.on_digit = got.append
def dtmf_pkt(ev, dur=480):
    return _st.pack(">BBHII", 0x80, 101, 1, 1000, 1234) + _st.pack(">BBH", ev, 0x80, dur)
rx._handle_packet(dtmf_pkt(5))
rx._handle_packet(dtmf_pkt(11))  # '#'
check("dtmf received", got == ["5", "#"], str(got))
# send_dtmf packet encoding: _packet builds RFC2833 payload (event 5, PT 101).
# (socket.sendto can't be monkeypatched on builtin sockets, and this VM blocks
#  UDP send anyway — encoding is what matters here; send path is one sendto call.)
tx = RtpSession("127.0.0.1", 0, "127.0.0.1", 20000)
pkt = tx._packet(struct.pack(">BBH", 5, 0x80, 480), pt=101)
check("dtmf send encodes event 5", pkt[1] & 0x7F == 101 and pkt[12] == 5 and pkt[13] == 0x80, pkt[:16].hex())
rx.stop(); tx.stop()

print("== WAV prompts ==")
for name in ("callback-ask-number", "callback-welcome"):
    fr = load_wav_ulaw(f"sounds/{name}.wav")
    check(f"wav {name}", len(fr) > 5 and all(len(x) == 160 for x in fr), f"frames={len(fr)}")

print("== normalize ==")
for n, exp in [("01712345678", "+8801712345678"), ("8801812345678", "+8801812345678"),
               ("+8801912345678", "+8801912345678")]:
    check(f"normalize {n}", normalize_number(n) == exp)

print("== REGISTER 401->200 + INVITE 486 reject (mocked transport) ==")
# NOTE: this VM blocks UDP sendto, so transport is mocked: srv._send captures
# outgoing packets instead of hitting the network. The SIP logic (digest
# re-REGISTER, 486 reject, callback INVITE) is exercised end-to-end.
# On a VPS the same handlers run off real UDP (serve_forever).
cfg = Config({"sip_host": "127.0.0.1", "sip_port": 15060, "sip_user": "u", "sip_pass": "p",
              "sip_did": "09600000000", "allowed_numbers": [], "local_ip": "127.0.0.1",
              "local_port": 15061, "rtp_base": 11000, "callback_delay": 0.05, "sounds_dir": "sounds"})
srv = CallbackServer(cfg)
srv.running = True
sent = []
srv._send = lambda data, addr: sent.append((data, addr))
srv.register()
check("REGISTER sent", len(sent) == 1 and SipMessage(sent[0][0]).method == "REGISTER", str(len(sent)))
# provider replies 401 -> server must re-REGISTER with digest auth
reg401 = SipMessage((b"SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:15061;branch=z9hG4bKx\r\n"
                     b"From: <sip:u@127.0.0.1>;tag=t\r\nTo: <sip:u@127.0.0.1>\r\nCall-ID: " + srv._reg_call_id.encode() + b"\r\n"
                     b"CSeq: 1 REGISTER\r\nWWW-Authenticate: Digest realm=\"test\", nonce=\"n123\"\r\nContent-Length: 0\r\n\r\n"))
srv._handle_response(reg401, ("127.0.0.1", 15060))
check("401 -> digest re-REGISTER", len(sent) == 2 and b"Authorization: Digest" in sent[1][0] and b"n123" in sent[1][0])
# provider replies 200 -> registered
reg200 = SipMessage((b"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061\r\nFrom: <sip:u@127.0.0.1>;tag=t\r\n"
                     b"To: <sip:u@127.0.0.1>;tag=t1\r\nCall-ID: " + srv._reg_call_id.encode() + b"\r\nCSeq: 2 REGISTER\r\nContent-Length: 0\r\n\r\n"))
srv._handle_response(reg200, ("127.0.0.1", 15060))
check("registered via digest", srv.registered)
# incoming INVITE -> 100 Trying + 486 Busy Here, then callback INVITE
sent.clear()
inv = SipMessage(b"INVITE sip:09600000000@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:15062;branch=z9hG4bKinv1\r\n"
                 b"From: <sip:01712345678@127.0.0.1>;tag=caller1\r\nTo: <sip:09600000000@127.0.0.1>\r\n"
                 b"Call-ID: inv1@host\r\nCSeq: 1 INVITE\r\nContact: <sip:01712345678@127.0.0.1:15062>\r\nContent-Length: 0\r\n\r\n")
srv._handle_invite(inv, ("127.0.0.1", 15062))
check("incoming INVITE: 100 + 486 sent", len(sent) == 2 and b"100 Trying" in sent[0][0] and b"486 Busy Here" in sent[1][0],
      str([s[0][:30] for s in sent]))
time.sleep(0.3)
cb = [s for s in sent if SipMessage(s[0]).method == "INVITE"]
check("callback INVITE sent to caller", len(cb) == 1 and b"01712345678" in cb[0][0], str(len(cb)))
srv.stop()
print(f"\n{passed} passed, {failed} failed")
sys.exit(1 if failed else 0)
