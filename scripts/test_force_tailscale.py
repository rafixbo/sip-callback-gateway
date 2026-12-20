#!/usr/bin/env python3
"""Test force-Tailscale wait: BD egress ashle sathe sathe return, na ashle timeout.
Run: python3 scripts/test_force_tailscale.py
"""
import sys, os
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import sipcore.callback_server as cs

passed = failed = 0
def check(name, cond, extra=""):
    global passed, failed
    if cond:
        passed += 1; print(f"  PASS {name}")
    else:
        failed += 1; print(f"  FAIL {name} {extra}")

print("== force tailscale ==")
orig = cs.check_bd_egress
try:
    cs.check_bd_egress = lambda: ("103.152.45.10", "Bangladesh", "BD", True)
    ip, country, ok = cs.wait_for_bd_egress(timeout=30, interval=5)
    check("BD egress -> returns immediately, is_bd True", ok and ip == "103.152.45.10", f"{ip} {country} {ok}")
    calls = {"n": 0}
    def never_bd():
        calls["n"] += 1
        return ("98.81.176.254", "United States", "US", False)
    cs.check_bd_egress = never_bd
    ip, country, ok = cs.wait_for_bd_egress(timeout=12, interval=5)
    check("non-BD egress -> waits then gives up, is_bd False", not ok and calls["n"] >= 2, f"calls={calls['n']} ok={ok}")
finally:
    cs.check_bd_egress = orig
print(f"\n{passed} passed, {failed} failed")
sys.exit(1 if failed else 0)
