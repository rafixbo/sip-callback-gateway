#!/usr/bin/env python3
"""
Simulate the whole callback flow WITHOUT a SIP trunk.
Tests: trigger -> reject -> callback -> DTMF number + # -> normalize -> Dial string
Usage: python3 scripts/test_flow.py [caller] [dtmf]
  e.g. python3 scripts/test_flow.py 01712345678 "01898765432#"
"""
import sys, re

def normalize(n):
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

def simulate(caller, dtmf):
    print(f"1. INCOMING  : {caller} calls SIP/DID")
    print(f"   -> System does NOT answer, sends SIP 486 Busy Here = REJECTED (no charge)")
    print(f"2. CALLBACK  : Raw Python SIP server INVITE kore {caller} ke (via SIP trunk) -> the operator's phone rings, he picks up")
    print(f"   -> Bangla voice: 'যাকে কল করতে চান, তার নম্বর দিন। শেষে হ্যাশ চাপ দিন।'")
    assert dtmf.endswith("#"), "DTMF must end with #"
    dest = dtmf[:-1]
    assert dest.isdigit() and 10 <= len(dest) <= 15, f"invalid dest '{dest}'"
    print(f"3. DTMF      : the operator typed {dtmf}  -> DEST={dest}")
    norm = normalize(dest)
    print(f"4. NORMALIZE : {dest} -> {norm}")
    dial = f"INVITE sip:{norm}@<sip_host> (raw Python SIP, SDP ulaw + telephone-event)"
    print(f"5. DIAL      : {dial}")
    print(f"   -> Both legs bridged. the operator talks to {norm}.")
    print("FLOW OK ✓")
    return dial

if __name__ == "__main__":
    caller = sys.argv[1] if len(sys.argv) > 1 else "01712345678"
    dtmf = sys.argv[2] if len(sys.argv) > 2 else "01898765432#"
    simulate(caller, dtmf)
    # extra cases
    print("\n--- extra normalize checks ---")
    for n, exp in [("01712345678","+8801712345678"),("8801812345678","+8801812345678"),
                   ("+8801912345678","+8801912345678"),("1912345678","+8801912345678")]:
        got = normalize(n)
        print(f"{n} -> {got}  {'OK' if got==exp else 'FAIL expected '+exp}")
        assert got == exp
    print("ALL CHECKS PASSED ✓")
