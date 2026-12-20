#!/usr/bin/env python3
"""SIP callback — ONE Python file, no bash, no CLI knowledge needed.
Run it and answer its questions (it hides passwords while you type):
    python3 run.py
Or with a mode:  python3 run.py check | call-two | server | force
    python3 run.py call-two 01889315895 01700000002

What it does, all in Python (stdlib only):
  1. Installs Tailscale if missing (downloads the official installer, runs it
     with sudo — it will ask your computer password once).
  2. Force-joins Tailscale with ImmortalWrt as exit node (asks the single-use
     auth key once, hidden; never saves it anywhere).
  3. Checks the egress IP + country — amarip.net needs Bangladesh.
  4. Runs the SIP job: check REGISTER, bridge two numbers, or the callback
     server (SIP number -> reject -> callback -> number + # -> connected).
Secrets are asked hidden (getpass) and live only in memory for this run.
"""
import getpass, os, subprocess, sys, urllib.request, json

EXIT_NODE = os.environ.get("TAILSCALE_EXIT_NODE", "immortalwrt-1")
EXIT_NODE_IP = os.environ.get("EXIT_NODE_IP", "100.64.0.10")
SIP_HOST = os.environ.get("SIP_HOST", "amarip.net")
SIP_USER = os.environ.get("SIP_USER", "09649000003")
HERE = os.path.dirname(os.path.abspath(__file__))

def sh(cmd, **kw):
    print("+ " + " ".join(cmd))
    return subprocess.run(cmd, **kw)

def have(cmd):
    return subprocess.run(["which", cmd], capture_output=True).returncode == 0

def http_json(url, timeout=10):
    try:
        with urllib.request.urlopen(url, timeout=timeout) as r:
            return json.load(r)
    except Exception:
        return {}

def egress():
    try:
        with urllib.request.urlopen("https://api.ipify.org", timeout=10) as r:
            return r.read().decode().strip()
    except Exception:
        return ""

def install_tailscale():
    if have("tailscale"):
        print("Tailscale ache.")
        return True
    print("Tailscale install korchi (official installer)...")
    try:
        urllib.request.urlretrieve("https://tailscale.com/install.sh", "/tmp/tailscale-install.sh")
    except Exception as e:
        print("Download hoy nai:", e); return False
    r = sh(["sudo", "sh", "/tmp/tailscale-install.sh"])
    return r.returncode == 0 and have("tailscale")

def tailscale_up():
    """Force join exit node. Returns True if egress is BD afterwards."""
    if not install_tailscale():
        return False
    key = os.environ.get("TAILSCALE_AUTHKEY", "") or getpass.getpass("Tailscale auth key dao (single-use, lukiye nibo): ")
    if not key:
        print("Key dao nai."); return False
    sh(["sudo", "tailscale", "down"], capture_output=True)
    r = sh(["sudo", "tailscale", "up", "--reset", "--authkey=" + key,
            "--exit-node=" + EXIT_NODE, "--exit-node-allow-lan-access",
            "--accept-routes", "--force-reauth"])
    key = ""
    if r.returncode != 0:
        print("Tailscale join hoy nai."); return False
    for i in range(5):
        eg = egress()
        d = http_json(f"http://ip-api.com/json/{eg}?fields=country,countryCode") if eg else {}
        print(f"Egress IP: {eg} — {d.get('country', '?')} ({d.get('countryCode', '?')})")
        if d.get("countryCode") == "BD":
            print("FORCE TAILSCALE ✓ CONNECTED — egress BD, amarip cholbe.")
            return True
        print(f"BD na (try {i+1}/5) — 10s por abar...")
        import time; time.sleep(10)
    print("BD egress ashe nai — exit node / router check koro.")
    return False

def sip_env(sip_pass):
    env = dict(os.environ)
    env.update({"SIP_HOST": SIP_HOST, "SIP_USER": SIP_USER, "SIP_PASS": sip_pass,
                "EXIT_NODE_IP": EXIT_NODE_IP, "SIP_PUBLIC_IP": egress()})
    return env

def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else ""
    if mode not in ("check", "call-two", "server", "force"):
        print("Ki korbo?")
        print("  1 = SIP check (REGISTER hoy kina)")
        print("  2 = Call two numbers + bridge")
        print("  3 = Callback server (number -> reject -> callback -> number + #)")
        print("  4 = Sudhu Tailscale force connect")
        pick = input("1/2/3/4 dao (default 1): ").strip() or "1"
        mode = {"1": "check", "2": "call-two", "3": "server", "4": "force"}[pick]
    if mode == "force":
        return 0 if tailscale_up() else 1
    # check / call-two / server — age Tailscale force, tarpor SIP
    if not tailscale_up():
        print("Tailscale BD IP chara amarip cholbe na — ekhanei thamlam.")
        return 1
    sip_pass = os.environ.get("SIP_PASS", "") or getpass.getpass("SIP password dao (lukiye nibo): ")
    if not sip_pass:
        print("Password dao nai."); return 1
    env = sip_env(sip_pass)
    os.chdir(HERE)
    if mode == "check":
        r = subprocess.run([sys.executable, "scripts/check_sip.py"], env=env)
    elif mode == "call-two":
        a = sys.argv[2] if len(sys.argv) > 2 else input("Number A (default 01889315895): ").strip() or "01889315895"
        b = sys.argv[3] if len(sys.argv) > 3 else input("Number B (default 01700000002): ").strip() or "01700000002"
        r = subprocess.run([sys.executable, "scripts/call_two.py", a, b], env=env)
    else:
        env["FORCE_BD_EGRESS"] = "1"
        print("Callback server cholche — SIP number-e call dile reject kore callback dibe. Bondho korte Ctrl+C.")
        r = subprocess.run([sys.executable, "server.py"], env=env)
    return r.returncode

if __name__ == "__main__":
    sys.exit(main())
