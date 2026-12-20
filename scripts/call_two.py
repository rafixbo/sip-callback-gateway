#!/usr/bin/env python3
"""Call two numbers and bridge them so they talk together.
Usage:
  SIP_HOST=amarip.net SIP_USER=09649000003 SIP_PASS=xxx EXIT_NODE_IP=100.64.0.10 \
    python3 scripts/call_two.py 01889315895 01700000002
  or: python3 scripts/call_two.py --a 01889315895 --b 01700000002 [--wait 120]
Flow: REGISTER (digest) -> INVITE A -> A answers -> INVITE B -> B answers
-> bridge RTP A <-> B. Either side hangs up (BYE) -> both legs torn down.
Needs UDP 5060 + RTP 10000-20000, and a BD IP for amarip.net — run on a
machine joined via the ImmortalWrt exit node (see pc-check/call-two-pc.sh).
On Muse VM / Heroku this cannot place real calls (UDP blocked, egress not BD).
Credentials only from env / config/sip.json — never from argv, never printed.
"""
import argparse, logging, os, sys, threading, time
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from sipcore.callback_server import CallbackServer, Config, normalize_number, check_bd_egress

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("a", nargs="?", help="first number")
    ap.add_argument("b", nargs="?", help="second number")
    ap.add_argument("--a", dest="a2", default=None)
    ap.add_argument("--b", dest="b2", default=None)
    ap.add_argument("--wait", type=int, default=180, help="max seconds to stay bridged")
    args = ap.parse_args()
    num_a = args.a2 or args.a or os.environ.get("NUMBER_A", "")
    num_b = args.b2 or args.b or os.environ.get("NUMBER_B", "")
    if not num_a or not num_b:
        print("Two numbers lagbe: python3 scripts/call_two.py 01889315895 01700000002")
        return 2
    cfg = Config.load()
    if not cfg.sip_host or not cfg.sip_user or not cfg.sip_pass:
        print("SIP_HOST / SIP_USER / SIP_PASS set koro (config/sip.json ba env).")
        return 2
    # BD gate — egress IP Bangladesh na hole REGISTER attempt-i korbo na:
    # amarip BD IP chara connect hoy na, Heroku/Muse VM er US IP diye try
    # korle sudhu fail dekhabe. Exit node (ImmortalWrt) join kore BD IP niye asho.
    egress, country, cc, is_bd = check_bd_egress()
    print(f"Egress IP (amarip eitai dekhbe): {egress or '?'} — {country} ({cc})")
    if egress and not is_bd:
        print("STOP: egress BD na — exit node chara call jabe na.")
        print("PC/VPS e: tailscale up --exit-node=immortalwrt-1, tarpor abar chalao.")
        return 1
    if not egress:
        print("WARNING: egress IP detect hoy nai — tobu try korchi (BD IP thakte hobe).")
    print(f"Dialling A {normalize_number(num_a)} then B {normalize_number(num_b)} via {cfg.sip_host}")
    srv = CallbackServer(cfg)
    print(f"Signalling IP (Via/Contact/SDP): {srv._sip_ip()} — exit node-r public BD IP")
    print(f"Exit node Tailscale IP (100.x, tailnet only): {os.environ.get('EXIT_NODE_IP', '(not set)')}")
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    # wait for REGISTER
    for _ in range(15):
        if srv.registered:
            break
        time.sleep(1)
    print("REGISTERED:", srv.registered)
    if not srv.registered:
        print("Register hoy nai — SIP credential / BD IP check koro (scripts/check_sip.py).")
        srv.stop()
        return 1
    pair = srv.dial_two(num_a, num_b)
    t0 = time.time()
    bridged_at = None
    last_rtp = None
    last_rtp_at = time.time()
    while time.time() - t0 < args.wait and srv.running:
        if pair.get("failed"):
            print(f"Call fail: {pair['failed']} — provider call ta atkay dise "
                  f"(402 = balance nai, recharge koro).")
            break
        if pair.get("bridged"):
            if bridged_at is None:
                bridged_at = time.time()
                print("BRIDGED — duijon kotha bolche. Hangup hole sesh hobe.")
            # stay until a leg hangs up; watchdog: 60s no RTP = dead session
            legs_up = (pair["a_leg"] and pair["b_leg"]
                       and pair["a_leg"].call_id in srv._legs
                       and pair["b_leg"].call_id in srv._legs)
            if not legs_up:
                for name, leg in (("A", pair["a_leg"]), ("B", pair["b_leg"])):
                    if leg and leg.rtp:
                        print(f"RTP {name}: rx={leg.rtp.rx_packets} tx={leg.rtp.tx_packets} packets")
                print("Ekjon kete dise — call sesh.")
                break
            rtp_now = (pair["a_leg"].rtp.rx_packets + pair["b_leg"].rtp.rx_packets)
            if rtp_now != last_rtp:
                last_rtp = rtp_now
                last_rtp_at = time.time()
            elif time.time() - last_rtp_at > 60:
                print("60s dhore kono audio nai — dead session, hangup korchi.")
                srv._teardown_leg(pair["a_leg"])
                break
        time.sleep(0.5)
    else:
        print("Timeout — keu dhorlo na ba bridge holo na. Ringing leg CANCEL korchi.")
        for cid in (pair.get("a_call_id"), pair.get("b_call_id")):
            if cid:
                srv._send_cancel(cid)
        for leg in (pair.get("a_leg"), pair.get("b_leg")):
            if leg and leg.answered:
                srv._send_bye(leg)
        time.sleep(2)
    srv.stop()
    return 0 if pair.get("bridged") else 1

if __name__ == "__main__":
    sys.exit(main())
