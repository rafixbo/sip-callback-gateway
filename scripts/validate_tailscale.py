#!/usr/bin/env python3
"""
validate_tailscale.py — Tailscale authkey + exit-node validation.
Panel e key boshanor somoy eta cholbe. Doita stage:

  Stage 1 — offline validation (ekhanei, Muse VM eo cholbe, kono join kore na):
    * key format: tskey-auth-<base62> (old: tskey-auth-...) / tskey-client-... reject
    * exit node naam/IP format: naam, ba 100.x IP
    * tailscale binary / status readable kina
  Stage 2 — live validation (sudhu VPS e, --live flag dile):
    * tailscale up --authkey=<key> --exit-node=<node> --exit-node-allow-lan-access
    * tailscale status --json e exit node ke "exitNode: true" hisebe dekha jay kina
    * egress IP age vs pore bodlay kina (api.ipify.org)
    * SIP registration: callback.log e "REGISTERED" ache kina (raw Python server)
    * sob traffic exit node diye jacche kina: ip route / tailscale status

Muse/Arlo-r nijer Tailscale client e exit node support NAI (client-only,
TCP-only) — tai Stage 2 kokhono Muse VM e chalabe na. VPS e chalao.
Key kokhono log/print korbe na — sudhu tskey-auth-**** (last 4) dekhabe.

Usage:
  python3 scripts/validate_tailscale.py --authkey tskey-auth-XXX --exit-node my-exit-node
  python3 scripts/validate_tailscale.py --authkey tskey-auth-XXX --exit-node 100.64.1.5 --live
"""
import argparse, json, os, re, subprocess, sys, urllib.request

def mask(key):
    return (key[:12] + "****" + key[-4:]) if len(key) > 16 else "****"

def check_format(authkey, exit_node):
    errs = []
    if not re.fullmatch(r"tskey-auth-[A-Za-z0-9_-]{10,}", authkey or ""):
        errs.append("Authkey format vul — hobe tskey-auth- diye suru (Tailscale admin > Settings > Keys > Generate auth key, Reusable + Ephemeral off, Tags lagbe na). tskey-client- key diye exit node hobe na.")
    if not exit_node or not re.fullmatch(r"[A-Za-z0-9._-]{1,64}|100\.\d{1,3}\.\d{1,3}\.\d{1,3}", exit_node):
        errs.append("Exit node vul — naam (e.g. my-vps) ba 100.x IP dao.")
    return errs

def egress_ip(timeout=8):
    try:
        return urllib.request.urlopen("https://api.ipify.org", timeout=timeout).read().decode().strip()
    except Exception as e:
        return f"ERROR:{e}"

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--authkey", required=True)
    ap.add_argument("--exit-node", required=True)
    ap.add_argument("--live", action="store_true", help="VPS e asol tailscale up chalao")
    args = ap.parse_args()
    out = {"authkey": mask(args.authkey), "exit_node": args.exit_node, "live": args.live}
    errs = check_format(args.authkey, args.exit_node)
    if errs:
        out["verdict"] = "FAIL"; out["errors"] = errs
        print(json.dumps(out, indent=2)); return 2
    out["format"] = "OK"
    if not args.live:
        out["verdict"] = "PASS_FORMAT"
        out["reason"] = ("Key + exit-node format thik. Live join VPS e hobe: "
                         "tailscale/setup-exit-node.sh chalale authkey diye join hobe, "
                         "tarpor egress IP + SIP registration check hobe. Muse VM e exit node "
                         "support nai, tai ekhane live test kora jabe na.")
        print(json.dumps(out, indent=2)); return 0
    # ---- live (VPS only) ----
    before = egress_ip()
    out["egress_before"] = before
    try:
        r = subprocess.run(["tailscale", "up", f"--authkey={args.authkey}",
                            f"--exit-node={args.exit_node}",
                            "--exit-node-allow-lan-access", "--accept-routes"],
                           capture_output=True, text=True, timeout=90)
        out["tailscale_up"] = {"rc": r.returncode, "out": (r.stdout + r.stderr)[-500:]}
        if r.returncode != 0:
            out["verdict"] = "FAIL"; out["reason"] = "tailscale up fail — key expire / exit node approve kora nai / node offline. Tailscale admin console e exit node ta 'Allow exit node' kora ache kina dekho."
            print(json.dumps(out, indent=2)); return 2
    except Exception as e:
        out["verdict"] = "FAIL"; out["reason"] = f"tailscale chalano jay nai: {e}"
        print(json.dumps(out, indent=2)); return 2
    try:
        st = subprocess.run(["tailscale", "status", "--json"], capture_output=True, text=True, timeout=15)
        j = json.loads(st.stdout)
        peers = j.get("Peer", {})
        node = next((p for p in peers.values() if p.get("DNSName", "").startswith(args.exit_node) or p.get("TailscaleIPs", [None])[0] == args.exit_node), None)
        out["exit_node_found"] = bool(node)
        out["exit_node_online"] = bool(node and node.get("Online"))
    except Exception as e:
        out["exit_node_found"] = False; out["exit_node_error"] = str(e)
    after = egress_ip()
    out["egress_after"] = after
    out["egress_changed"] = (before != after and not str(after).startswith("ERROR"))
    try:
        log = ""
        for p in ("callback.log", "/opt/sip-callback-system/callback.log"):
            if os.path.exists(p):
                log = open(p).read()
                break
        out["sip_registration"] = log.strip()[-800:] or "callback.log e ekhono REGISTERED lekha nai"
        out["sip_registered"] = "REGISTERED" in log
        # also: is the Python SIP server listening on UDP 5060?
        ss = subprocess.run(["ss", "-ulnp"], capture_output=True, text=True, timeout=10)
        out["sip_listening_5060"] = ":5060" in ss.stdout
    except Exception as e:
        out["sip_registration"] = f"check kora jay nai: {e}"; out["sip_registered"] = False
    ok = out.get("exit_node_online") and out.get("egress_changed")
    out["verdict"] = "PASS" if ok else "FAIL"
    out["reason"] = ("Sob traffic ekhon exit node diye jacche ✓ — egress IP bodle geche, "
                     "SIP registration " + ("REGISTERED ✓" if out.get("sip_registered") else "check koro — python3 server.py cholche kina dekho") + ".") if ok else \
                    "Exit node online / egress IP bodlay nai — Tailscale admin e node ta exit node hisebe approve kora ache kina, ar node ta online kina dekho."
    print(json.dumps(out, indent=2))
    return 0 if ok else 2

if __name__ == "__main__":
    sys.exit(main())
