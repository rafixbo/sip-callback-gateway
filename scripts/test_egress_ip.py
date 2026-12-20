#!/usr/bin/env python3
"""Test exit-node IP logic: 100.x tailnet IP must NEVER be the signalling IP.
amarip sees the exit node's PUBLIC BD IP (detected egress), not 100.x.
Run: python3 scripts/test_egress_ip.py
"""
import os, sys
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import sipcore.callback_server as cs
from sipcore.callback_server import CallbackServer, Config

passed = failed = 0
def check(name, cond, extra=""):
    global passed, failed
    if cond:
        passed += 1; print(f"  PASS {name}")
    else:
        failed += 1; print(f"  FAIL {name} {extra}")

print("== egress IP logic ==")
check("100.x is private", cs._is_private_ip("100.64.0.10"))
check("10.x is private", cs._is_private_ip("10.0.0.5"))
check("192.168.x is private", cs._is_private_ip("192.168.1.1"))
check("103.x BD public is NOT private", not cs._is_private_ip("103.152.45.10"))
check("8.8.8.8 is NOT private", not cs._is_private_ip("8.8.8.8"))

cfg = Config({"sip_host": "127.0.0.1", "sip_port": 15060, "sip_user": "u", "sip_pass": "p",
              "sip_did": "09649000003", "allowed_numbers": [], "local_ip": "127.0.0.1",
              "local_port": 0, "rtp_base": 12000, "callback_delay": 0.1, "sounds_dir": "sounds"})
srv = CallbackServer(cfg)

orig_detect = cs.detect_egress_ip
cs.detect_egress_ip = lambda timeout=8: "103.152.45.10"  # fake BD public IP
try:
    os.environ["EXIT_NODE_IP"] = "100.64.0.10"
    os.environ.pop("SIP_PUBLIC_IP", None)
    check("100.x tailnet IP -> signalling IP is detected BD public IP, not 100.x",
          srv._sip_ip() == "103.152.45.10", srv._sip_ip())
    os.environ["SIP_PUBLIC_IP"] = "103.200.11.22"
    check("SIP_PUBLIC_IP (detected egress) wins", srv._sip_ip() == "103.200.11.22", srv._sip_ip())
    os.environ.pop("SIP_PUBLIC_IP", None)
    os.environ["EXIT_NODE_IP"] = "103.99.8.7"
    check("public EXIT_NODE_IP is used as-is", srv._sip_ip() == "103.99.8.7", srv._sip_ip())
finally:
    cs.detect_egress_ip = orig_detect
    os.environ.pop("EXIT_NODE_IP", None)
    os.environ.pop("SIP_PUBLIC_IP", None)
srv.stop()
print(f"\n{passed} passed, {failed} failed")
sys.exit(1 if failed else 0)
