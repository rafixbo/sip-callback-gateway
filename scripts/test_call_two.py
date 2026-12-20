#!/usr/bin/env python3
"""Test dial_two: A answers -> B dialled -> B answers -> A<->B bridged.
Transport mocked (this VM blocks UDP send), same pattern as test_sipcore.py.
Run: python3 scripts/test_call_two.py
"""
import os, sys, threading, time
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from sipcore.sip_message import SipMessage
from sipcore.callback_server import CallbackServer, Config, normalize_number

passed = failed = 0
def check(name, cond, extra=""):
    global passed, failed
    if cond:
        passed += 1; print(f"  PASS {name}")
    else:
        failed += 1; print(f"  FAIL {name} {extra}")

print("== dial_two ==")
check("normalize A", normalize_number("01700000003") == "+8801700000003")
check("normalize B", normalize_number("01700000002") == "+8801700000002")
cfg = Config({"sip_host": "127.0.0.1", "sip_port": 15060, "sip_user": "u", "sip_pass": "p",
              "sip_did": "09649000003", "allowed_numbers": [], "local_ip": "127.0.0.1",
              "local_port": 15061, "rtp_base": 12000, "callback_delay": 0.1, "sounds_dir": "sounds"})
srv = CallbackServer(cfg)
srv.running = True
sent = []
srv._send = lambda data, addr: sent.append((data, addr))
# RtpSession would try to bind UDP (bind works here) — but recv_loop threads
# are fine; _make_rtp binds 0.0.0.0:port which works in this VM.
pair = srv.dial_two("01700000003", "01700000002")
check("dial_two dials A first", len(sent) == 1 and SipMessage(sent[0][0]).method == "INVITE"
      and b"+8801700000003" in sent[0][0], str([s[0][:60] for s in sent]))
a_call_id = SipMessage(sent[0][0]).get("call-id")

def answer_200(call_id, dest):
    return SipMessage((
        b"SIP/2.0 200 OK\r\nVia: SIP/2.0/UDP 127.0.0.1:15061\r\n"
        b"From: <sip:u@127.0.0.1>;tag=t\r\nTo: <sip:" + dest.encode() + b"@127.0.0.1>;tag=t1\r\n"
        b"Call-ID: " + call_id.encode() + b"\r\nCSeq: 1 INVITE\r\n"
        b"Contact: <sip:" + dest.encode() + b"@127.0.0.1:15062>\r\nContent-Type: application/sdp\r\nContent-Length: 100\r\n\r\n"
        b"v=0\r\no=x 0 0 IN IP4 127.0.0.1\r\ns=x\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 20000 RTP/AVP 0 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:101 telephone-event/8000\r\n"))

srv._handle_response(answer_200(a_call_id, "+8801700000003"), ("127.0.0.1", 15060))
time.sleep(0.5)
invites = [s for s in sent if SipMessage(s[0]).method == "INVITE"]
check("A answered -> B dialled", len(invites) == 2 and b"+8801700000002" in invites[1][0],
      str([s[0][:60] for s in invites]))
b_call_id = SipMessage(invites[1][0]).get("call-id")
srv._handle_response(answer_200(b_call_id, "+8801700000002"), ("127.0.0.1", 15060))
time.sleep(0.5)
check("bridged A<->B", pair.get("bridged") is True, str(pair.get("bridged")))
check("legs peered", pair["a_leg"] is not None and pair["a_leg"].peer is pair["b_leg"]
      and pair["b_leg"].peer is pair["a_leg"])
srv.stop()
print(f"\n{passed} passed, {failed} failed")
sys.exit(1 if failed else 0)
