#!/usr/bin/env python3
"""SIP Callback Panel — add your SIP trunk in the browser, no config editing.
Run: python3 panel/app.py  -> http://localhost:5000
Login: admin password from env ADMIN_PASSWORD (default ChangeMe123! — change it!)
Saves to panel/sip_store.json + config/sip.json — the raw Python SIP server
(server.py / sipcore/) reads that file. No Asterisk, no /etc writes: saving
works on any host (VPS, Heroku, laptop) and never errors about missing Asterisk.
"""
import os, json, subprocess, functools, hashlib, re, secrets
from datetime import datetime, timezone
from flask import Flask, request, render_template, redirect, session, flash, jsonify, send_from_directory

BASE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(BASE)
# Next.js (Material 3, TypeScript) static export lives here after `npm run build`
# in panel-next/ — see panel-next/README.md. Flask serves it at /.
NEXT_DIR = os.path.join(BASE, "static-next")
STORE = os.path.join(BASE, "sip_store.json")
SIP_CONFIG = os.path.join(ROOT, "config", "sip.json")
# SIP gateway relay users — shared format with the SIP engine. Passwords are
# never stored: only ha1 = md5(username:realm:password), like SIP digest auth.
USERS_CONFIG = os.path.join(ROOT, "config", "users.json")
USERS_REALM = "sip-gateway"
# SIP trunk pool — admin ekadhik SIP account add kore; gateway call free
# trunk diye jay, prottek trunk er max concurrent call limit add er somoy
# bola hoy. Store format SIP engine er sathe shared, bodlano jabe na:
# {"trunks": [{"id","sip_host","sip_user","sip_pass","max_calls","enabled","created"}]}
TRUNKS_CONFIG = os.path.join(ROOT, "config", "trunks.json")
ADMIN_PASSWORD = os.environ.get("ADMIN_PASSWORD", "ChangeMe123!")
SECRET = os.environ.get("FLASK_SECRET", "callback-panel-secret-change-me")

app = Flask(__name__)
app.secret_key = SECRET

def load_store():
    # Heroku config vars (set from panel / set-config) backfill the store,
    # so the live site shows the SIP + exit-node values without a local file.
    env_backfill = {"sip_host": os.environ.get("SIP_HOST", ""),
                    "sip_user": os.environ.get("SIP_USER", ""),
                    "sip_pass": os.environ.get("SIP_PASS", ""),
                    "sip_did": os.environ.get("SIP_DID", ""),
                    "tailscale_exit_node": os.environ.get("TAILSCALE_EXIT_NODE", ""),
                    "exit_node_ip": os.environ.get("EXIT_NODE_IP", "")}
    if os.path.exists(STORE):
        d = json.load(open(STORE))
        # backfill new fields for old stores
        d.setdefault("proxy_mode", "direct")
        d.setdefault("socks5_host", ""); d.setdefault("socks5_port", 1080)
        d.setdefault("socks5_user", ""); d.setdefault("socks5_pass", "")
        d.setdefault("tailscale_authkey", ""); d.setdefault("tailscale_exit_node", "")
        d.setdefault("exit_node_ip", "")
        for k, v in env_backfill.items():
            if not d.get(k) and v:
                d[k] = v
        return d
    base = {"sip_host": "", "sip_user": "", "sip_pass": "", "sip_did": "",
            "allowed_numbers": [], "callback_delay": 2,
            "proxy_mode": "direct", "socks5_host": "", "socks5_port": 1080,
            "socks5_user": "", "socks5_pass": "",
            "tailscale_authkey": "", "tailscale_exit_node": "", "exit_node_ip": ""}
    base.update({k: v for k, v in env_backfill.items() if v})
    if os.environ.get("PROXY_MODE"):
        base["proxy_mode"] = os.environ["PROXY_MODE"]
    return base

def egress_ip():
    try:
        import urllib.request
        return urllib.request.urlopen("https://api.ipify.org", timeout=8).read().decode().strip()
    except Exception as e:
        return f"unknown ({e})"

def egress_country(ip):
    """(country, countryCode) via ip-api.com — egress BD kina check."""
    if not ip or ip.startswith("unknown"):
        return "?", "?"
    try:
        import urllib.request
        d = json.load(urllib.request.urlopen(f"http://ip-api.com/json/{ip}?fields=country,countryCode", timeout=8))
        return d.get("country", "?"), d.get("countryCode", "?")
    except Exception:
        return "?", "?"

def bd_gate():
    """(egress_ip, country, cc, is_bd) — call/check korar age gate.
    amarip BD IP chara cholbe na; Heroku/Muse VM er US IP diye try korle
    sudhu fail dekhabe, tai agei thamiye sotyi karon janano hoy."""
    ip = egress_ip()
    country, cc = egress_country(ip)
    return ip, country, cc, cc == "BD"

def save_store(d):
    json.dump(d, open(STORE, "w"), indent=2)

def save_sip_config(d):
    """Write the raw-Python SIP server config. Pure file write inside the
    project — never /etc, never Asterisk. Returns a plain success message."""
    os.makedirs(os.path.dirname(SIP_CONFIG), exist_ok=True)
    cfg = {"sip_host": d.get("sip_host", ""), "sip_port": 5060,
           "sip_user": d.get("sip_user", ""), "sip_pass": d.get("sip_pass", ""),
           "sip_did": d.get("sip_did", ""),
           "allowed_numbers": d.get("allowed_numbers", []),
           "callback_delay": d.get("callback_delay", 2),
           "exit_node_ip": d.get("exit_node_ip", ""),
           "local_port": 5060, "rtp_base": 10000, "sounds_dir": "sounds"}
    json.dump(cfg, open(SIP_CONFIG, "w"), indent=2)
    return "Saved ✓ — raw Python SIP server (server.py) config/sip.json theke porbe. VPS e server restart korlei notun SIP active hobe."

def login_required(f):
    @functools.wraps(f)
    def w(*a, **k):
        if not session.get("logged_in"):
            return redirect("/login")
        return f(*a, **k)
    return w

@app.route("/login", methods=["GET", "POST"])
def login():
    if request.method == "POST":
        if request.form.get("password") == ADMIN_PASSWORD:
            session["logged_in"] = True
            return redirect("/")
        flash("Wrong password")
    return render_template("login.html")

@app.route("/classic-ui", methods=["GET", "POST"])
@login_required
def index():
    store = load_store()
    msg = ""
    if request.method == "POST":
        store = {
            "sip_host": request.form.get("sip_host", "").strip(),
            "sip_user": request.form.get("sip_user", "").strip(),
            "sip_pass": request.form.get("sip_pass", "").strip(),
            "sip_did": request.form.get("sip_did", "").strip(),
            "allowed_numbers": [x.strip() for x in request.form.get("allowed_numbers", "").replace(",", "\n").splitlines() if x.strip()],
            "callback_delay": int(request.form.get("callback_delay", "2") or 2),
            "proxy_mode": request.form.get("proxy_mode", "direct").strip(),
            "socks5_host": request.form.get("socks5_host", "").strip(),
            "socks5_port": int(request.form.get("socks5_port", "1080") or 1080),
            "socks5_user": request.form.get("socks5_user", "").strip(),
            "socks5_pass": request.form.get("socks5_pass", "").strip(),
            # Tailscale authkey: never log it; saved only in sip_store.json + .env on the VPS
            "tailscale_authkey": request.form.get("tailscale_authkey", "").strip(),
            "tailscale_exit_node": request.form.get("tailscale_exit_node", "").strip(),
            # Exit-node BD IP for SDP spoof (Via/Contact/SDP carry this IP)
            "exit_node_ip": request.form.get("exit_node_ip", "").strip(),
        }
        save_store(store)
        # .env only on a real VPS checkout (never on Heroku — config vars win there,
        # and the dyno filesystem is ephemeral anyway)
        if not os.environ.get("DYNO"):
            try:
                env_lines = [f"PROXY_MODE={store['proxy_mode']}",
                             f"SOCKS5_HOST={store['socks5_host']}", f"SOCKS5_PORT={store['socks5_port']}",
                             f"SOCKS5_USER={store['socks5_user']}", f"SOCKS5_PASS={store['socks5_pass']}",
                             f"TAILSCALE_EXIT_NODE={store['tailscale_exit_node']}",
                             f"TAILSCALE_AUTHKEY={store['tailscale_authkey']}"]
                open(os.path.join(ROOT, ".env"), "w").write("\n".join(env_lines) + "\n")
            except Exception:
                pass
        msg = save_sip_config(store)
        flash(msg)
    log = ""
    for p in [os.path.join(ROOT, "callback.log")]:
        if os.path.exists(p):
            log = open(p).read()[-4000:]
            break
    ip = egress_ip()
    country, cc = egress_country(ip)
    return render_template("index.html", store=store, msg=msg, log=log,
                           egress_ip=ip, egress_country=f"{country} ({cc})", egress_bd=(cc == "BD"))

@app.route("/validate-proxy", methods=["POST"])
@login_required
def validate_proxy():
    """Ping validation for SOCKS proxy — ping + TCP + SOCKS5 + egress IP + UDP."""
    host = request.form.get("socks5_host", "").strip()
    port = int(request.form.get("socks5_port", "1080") or 1080)
    user = request.form.get("socks5_user", "").strip()
    password = request.form.get("socks5_pass", "").strip()
    sip_host = request.form.get("sip_host", "").strip()
    if not host:
        flash("Proxy host dao age"); return redirect("/classic-ui")
    cmd = ["python3", os.path.join(ROOT, "scripts", "validate_proxy.py"),
           "--host", host, "--port", str(port)]
    if user: cmd += ["--user", user, "--pass", password]
    if sip_host: cmd += ["--sip-host", sip_host]
    r = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    flash(f"Proxy validation ({host}:{port}):\n{r.stdout or r.stderr}")
    return redirect("/classic-ui")

@app.route("/validate-tailscale", methods=["POST"])
@login_required
def validate_tailscale():
    """Tailscale authkey + exit-node validation. Live join sudhu VPS e (--live)."""
    key = request.form.get("tailscale_authkey", "").strip()
    node = request.form.get("tailscale_exit_node", "").strip()
    if not key or not node:
        flash("Tailscale authkey + exit node — duitai dao"); return redirect("/classic-ui")
    live = request.form.get("live") == "1"
    cmd = ["python3", os.path.join(ROOT, "scripts", "validate_tailscale.py"),
           "--authkey", key, "--exit-node", node]
    if live: cmd.append("--live")
    # key must not appear in logs/flash verbatim — validator masks it in its own output
    r = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    flash(f"Tailscale validation (exit node: {node}):\n{r.stdout or r.stderr}")
    return redirect("/classic-ui")

@app.route("/check-sip", methods=["POST"])
@login_required
def check_sip():
    """Live SIP check (scripts/check_sip.py) with stored credentials.
    Uses EXIT_NODE_IP for SDP spoof. Never prints the password."""
    store = load_store()
    env = dict(os.environ)
    env.update({"SIP_HOST": store.get("sip_host", ""), "SIP_USER": store.get("sip_user", ""),
                "SIP_PASS": store.get("sip_pass", ""),
                "EXIT_NODE_IP": store.get("exit_node_ip", "") or os.environ.get("EXIT_NODE_IP", "")})
    if not env["SIP_HOST"] or not env["SIP_USER"] or not env["SIP_PASS"]:
        flash("SIP Host/User/Pass dao age, tarpor Check SIP"); return redirect("/classic-ui")
    r = subprocess.run(["python3", os.path.join(ROOT, "scripts", "check_sip.py")],
                       capture_output=True, text=True, timeout=90, env=env, cwd=ROOT)
    flash(f"SIP check ({env['SIP_HOST']}):\n{r.stdout or r.stderr}")
    return redirect("/classic-ui")

@app.route("/call-two", methods=["POST"])
@login_required
def call_two():
    """Call two numbers and bridge them. BD gate first: egress BD na hole
    (Heroku/Muse VM er US IP) try-i korbo na — PC/VPS e exit node diye
    pc-check/call-two-pc.sh chalate hobe."""
    store = load_store()
    a = request.form.get("number_a", "").strip()
    b = request.form.get("number_b", "").strip()
    if not a or not b:
        flash("Duita number-i dao"); return redirect("/classic-ui")
    ip, country, cc, is_bd = bd_gate()
    if ip and not is_bd:
        flash(f"STOP — ekhan theke call jabe na. Egress IP {ip} ({country}) — BD na.\n"
              f"amarip BD IP chara connect hoy na. PC/VPS e exit node (ImmortalWrt) join kore:\n"
              f"bash pc-check/call-two-pc.sh {a} {b}")
        return redirect("/classic-ui")
    env = dict(os.environ)
    env.update({"SIP_HOST": store.get("sip_host", ""), "SIP_USER": store.get("sip_user", ""),
                "SIP_PASS": store.get("sip_pass", ""),
                "EXIT_NODE_IP": store.get("exit_node_ip", "") or os.environ.get("EXIT_NODE_IP", "")})
    r = subprocess.run(["python3", os.path.join(ROOT, "scripts", "call_two.py"), a, b],
                       capture_output=True, text=True, timeout=120, env=env, cwd=ROOT)
    out = (r.stdout or "") + (r.stderr or "")
    flash(f"Call two ({a} + {b}):\n{out[-2000:]}")
    return redirect("/classic-ui")

@app.route("/test", methods=["POST"])
@login_required
def test():
    caller = request.form.get("caller", "01712345678")
    dtmf = request.form.get("dtmf", "01898765432#")
    r = subprocess.run(["python3", os.path.join(ROOT, "scripts", "test_flow.py"), caller, dtmf],
                       capture_output=True, text=True, timeout=15)
    flash(r.stdout or r.stderr)
    return redirect("/classic-ui")

# ---------- JSON API (Next.js Material 3 UI uses this) ----------
def _api_login_required(f):
    @functools.wraps(f)
    def w(*a, **k):
        if not session.get("logged_in"):
            return jsonify({"ok": False, "error": "login required"}), 401
        return f(*a, **k)
    return w

@app.route("/api/login", methods=["POST"])
def api_login():
    pw = (request.get_json(silent=True) or {}).get("password", "")
    if pw == ADMIN_PASSWORD:
        session["logged_in"] = True
        return jsonify({"ok": True})
    return jsonify({"ok": False, "error": "Wrong password"}), 401

@app.route("/api/logout", methods=["POST"])
def api_logout():
    session.pop("logged_in", None)
    return jsonify({"ok": True})

@app.route("/api/status", methods=["GET"])
@_api_login_required
def api_status():
    store = load_store()
    store = {k: v for k, v in store.items() if k not in ("sip_pass", "socks5_pass", "tailscale_authkey")}
    ip, country, cc, is_bd = bd_gate()
    log = ""
    p = os.path.join(ROOT, "callback.log")
    if os.path.exists(p):
        log = open(p).read()[-4000:]
    return jsonify({"ok": True, "store": store, "has_sip_pass": bool(load_store().get("sip_pass")),
                    "egress_ip": ip, "egress_country": country, "egress_country_code": cc,
                    "egress_bd": is_bd, "log": log})

@app.route("/api/save", methods=["POST"])
@_api_login_required
def api_save():
    d = request.get_json(silent=True) or {}
    store = load_store()
    for k in ("sip_host", "sip_user", "sip_pass", "sip_did", "proxy_mode",
              "socks5_host", "socks5_user", "socks5_pass",
              "tailscale_authkey", "tailscale_exit_node", "exit_node_ip"):
        if k in d:
            store[k] = str(d[k]).strip()
    if "callback_delay" in d:
        store["callback_delay"] = int(d["callback_delay"] or 2)
    if "socks5_port" in d:
        store["socks5_port"] = int(d["socks5_port"] or 1080)
    if "allowed_numbers" in d:
        raw = d["allowed_numbers"]
        store["allowed_numbers"] = raw if isinstance(raw, list) else [x.strip() for x in str(raw).replace(",", "\n").splitlines() if x.strip()]
    save_store(store)
    msg = save_sip_config(store)
    return jsonify({"ok": True, "message": msg})

def _run_script_json(cmd, timeout=120):
    r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, cwd=ROOT)
    return {"ok": r.returncode == 0, "output": (r.stdout or "") + (r.stderr or "")}

@app.route("/api/check-sip", methods=["POST"])
@_api_login_required
def api_check_sip():
    store = load_store()
    if not store.get("sip_host") or not store.get("sip_user") or not store.get("sip_pass"):
        return jsonify({"ok": False, "error": "SIP Host/User/Pass dao age"}), 400
    env = dict(os.environ)
    env.update({"SIP_HOST": store.get("sip_host", ""), "SIP_USER": store.get("sip_user", ""),
                "SIP_PASS": store.get("sip_pass", ""),
                "EXIT_NODE_IP": store.get("exit_node_ip", "") or os.environ.get("EXIT_NODE_IP", "")})
    try:
        r = subprocess.run(["python3", os.path.join(ROOT, "scripts", "check_sip.py")],
                           capture_output=True, text=True, timeout=90, env=env, cwd=ROOT)
        return jsonify({"ok": True, "output": (r.stdout or "") + (r.stderr or "")})
    except subprocess.TimeoutExpired:
        return jsonify({"ok": False, "error": "check timeout"}), 504

@app.route("/api/call-two", methods=["POST"])
@_api_login_required
def api_call_two():
    d = request.get_json(silent=True) or {}
    a, b = str(d.get("a", "")).strip(), str(d.get("b", "")).strip()
    if not a or not b:
        return jsonify({"ok": False, "error": "Duita number-i dao"}), 400
    ip, country, cc, is_bd = bd_gate()
    if ip and not is_bd:
        return jsonify({"ok": False, "error": "egress_not_bd",
                        "egress_ip": ip, "egress_country": country,
                        "message": f"Ekhane theke call jabe na — egress IP {ip} ({country}), BD na. "
                                   f"PC/VPS e exit node diye: bash pc-check/call-two-pc.sh {a} {b}"})
    store = load_store()
    env = dict(os.environ)
    env.update({"SIP_HOST": store.get("sip_host", ""), "SIP_USER": store.get("sip_user", ""),
                "SIP_PASS": store.get("sip_pass", ""),
                "EXIT_NODE_IP": store.get("exit_node_ip", "") or os.environ.get("EXIT_NODE_IP", "")})
    try:
        r = subprocess.run(["python3", os.path.join(ROOT, "scripts", "call_two.py"), a, b],
                           capture_output=True, text=True, timeout=180, env=env, cwd=ROOT)
        out = (r.stdout or "") + (r.stderr or "")
        return jsonify({"ok": r.returncode == 0, "output": out})
    except subprocess.TimeoutExpired:
        return jsonify({"ok": False, "error": "call timeout — duijon dhorlo na ba bridge holo na"}), 504

# ---------- Gateway users (SIP gateway relay) ----------
# Admin ekhane user banay; oi user SIP client diye gateway te login kore call
# dile call ta trunk number (SIP trunk user) diyei ber hoy — created username
# diye na. Store format SIP engine er sathe shared, bodlano jabe na:
# {"realm": "sip-gateway", "users": {"<u>": {"ha1": ..., "enabled": bool, "created": iso}}}
def load_users():
    if os.path.exists(USERS_CONFIG):
        try:
            d = json.load(open(USERS_CONFIG))
            if isinstance(d, dict) and isinstance(d.get("users"), dict):
                d.setdefault("realm", USERS_REALM)
                return d
        except Exception:
            pass
    return {"realm": USERS_REALM, "users": {}}

def save_users(d):
    os.makedirs(os.path.dirname(USERS_CONFIG), exist_ok=True)
    tmp = USERS_CONFIG + ".tmp"
    json.dump(d, open(tmp, "w"), indent=2)
    os.replace(tmp, USERS_CONFIG)

def _public_users(d):
    # ha1 kokhono frontend e jabe na
    return [{"username": u, "enabled": bool(v.get("enabled", True)),
             "created": v.get("created", "")}
            for u, v in sorted(d["users"].items())]

@app.route("/api/users", methods=["GET"])
@_api_login_required
def api_users_list():
    return jsonify({"ok": True, "users": _public_users(load_users())})

@app.route("/api/users", methods=["POST"])
@_api_login_required
def api_users_create():
    d = request.get_json(silent=True) or {}
    username = str(d.get("username", "")).strip().lower()
    password = str(d.get("password", ""))
    if not re.fullmatch(r"[a-z0-9_.-]{3,32}", username):
        return jsonify({"ok": False, "error": "Username 3-32 character, sudhu chhoto hater letter/number/_ . - hobe"}), 400
    if len(password) < 6:
        return jsonify({"ok": False, "error": "Password kompokkhe 6 character lagbe"}), 400
    store = load_users()
    if username in store["users"]:
        return jsonify({"ok": False, "error": "Ei username already ache"}), 400
    ha1 = hashlib.md5(f"{username}:{store['realm']}:{password}".encode()).hexdigest()
    store["users"][username] = {
        "ha1": ha1, "enabled": True,
        "created": datetime.now(timezone.utc).isoformat(timespec="seconds"),
    }
    save_users(store)
    return jsonify({"ok": True, "users": _public_users(store)})

@app.route("/api/users/<username>/toggle", methods=["POST"])
@_api_login_required
def api_users_toggle(username):
    username = username.strip().lower()
    store = load_users()
    if username not in store["users"]:
        return jsonify({"ok": False, "error": "User nai"}), 404
    store["users"][username]["enabled"] = not bool(store["users"][username].get("enabled", True))
    save_users(store)
    return jsonify({"ok": True, "users": _public_users(store)})

@app.route("/api/users/<username>", methods=["DELETE"])
@_api_login_required
def api_users_delete(username):
    username = username.strip().lower()
    store = load_users()
    if username not in store["users"]:
        return jsonify({"ok": False, "error": "User nai"}), 404
    del store["users"][username]
    save_users(store)
    return jsonify({"ok": True, "users": _public_users(store)})

# ---------- SIP trunk pool (gateway call free SIP diye jay) ----------
# Admin ekadhik SIP account add kore; user call dile jei SIP free thakbe
# (max_calls limit er vitore) oi SIP diyei call jabe. sip_pass frontend e
# kokhono jabe na — sudhu token-gated /api/engine/config e engine ke deya hoy.
def load_trunks():
    if os.path.exists(TRUNKS_CONFIG):
        try:
            d = json.load(open(TRUNKS_CONFIG))
            if isinstance(d, dict) and isinstance(d.get("trunks"), list) and d["trunks"]:
                return d
        except Exception:
            pass
    # File nai / khali — existing store/env e SIP thakle seta diye pool seed
    # koro, jate purono ekta trunk diyei kaj shuru hoy.
    store = load_store()
    if store.get("sip_host") and store.get("sip_user"):
        d = {"trunks": [{
            "id": "main",
            "sip_host": store["sip_host"],
            "sip_user": store["sip_user"],
            "sip_pass": store.get("sip_pass", ""),
            "max_calls": 2,
            "enabled": True,
            "created": datetime.now(timezone.utc).isoformat(timespec="seconds"),
        }]}
        save_trunks(d)
        return d
    return {"trunks": []}

def save_trunks(d):
    os.makedirs(os.path.dirname(TRUNKS_CONFIG), exist_ok=True)
    tmp = TRUNKS_CONFIG + ".tmp"
    json.dump(d, open(tmp, "w"), indent=2)
    os.replace(tmp, TRUNKS_CONFIG)

def _public_trunks(d):
    # sip_pass kokhono frontend e jabe na
    return [{"id": t.get("id", ""), "sip_host": t.get("sip_host", ""),
             "sip_user": t.get("sip_user", ""),
             "max_calls": t.get("max_calls", 2),
             "enabled": bool(t.get("enabled", True)),
             "created": t.get("created", "")}
            for t in d["trunks"]]

@app.route("/api/trunks", methods=["GET"])
@_api_login_required
def api_trunks_list():
    return jsonify({"ok": True, "trunks": _public_trunks(load_trunks())})

@app.route("/api/trunks", methods=["POST"])
@_api_login_required
def api_trunks_create():
    d = request.get_json(silent=True) or {}
    sip_host = str(d.get("sip_host", "")).strip()
    sip_user = str(d.get("sip_user", "")).strip()
    sip_pass = str(d.get("sip_pass", ""))
    if not sip_host or not sip_user or not sip_pass:
        return jsonify({"ok": False, "error": "SIP host, user ar password — tintai dao"}), 400
    raw_max = d.get("max_calls", 2)
    if isinstance(raw_max, bool):
        return jsonify({"ok": False, "error": "Max calls 1-100 er moddhe number hote hobe"}), 400
    try:
        max_calls = int(raw_max)
    except (TypeError, ValueError):
        return jsonify({"ok": False, "error": "Max calls 1-100 er moddhe number hote hobe"}), 400
    if not 1 <= max_calls <= 100:
        return jsonify({"ok": False, "error": "Max calls 1-100 er moddhe number hote hobe"}), 400
    store = load_trunks()
    if any(t.get("sip_user") == sip_user and t.get("sip_host") == sip_host
           for t in store["trunks"]):
        return jsonify({"ok": False, "error": "Ei SIP number ei host e already ache"}), 400
    store["trunks"].append({
        "id": secrets.token_hex(4),
        "sip_host": sip_host,
        "sip_user": sip_user,
        "sip_pass": sip_pass,
        "max_calls": max_calls,
        "enabled": True,
        "created": datetime.now(timezone.utc).isoformat(timespec="seconds"),
    })
    save_trunks(store)
    return jsonify({"ok": True, "trunks": _public_trunks(store)})

@app.route("/api/trunks/<trunk_id>/toggle", methods=["POST"])
@_api_login_required
def api_trunks_toggle(trunk_id):
    store = load_trunks()
    for t in store["trunks"]:
        if t.get("id") == trunk_id:
            t["enabled"] = not bool(t.get("enabled", True))
            save_trunks(store)
            return jsonify({"ok": True, "trunks": _public_trunks(store)})
    return jsonify({"ok": False, "error": "Trunk nai"}), 404

@app.route("/api/trunks/<trunk_id>", methods=["DELETE"])
@_api_login_required
def api_trunks_delete(trunk_id):
    store = load_trunks()
    kept = [t for t in store["trunks"] if t.get("id") != trunk_id]
    if len(kept) == len(store["trunks"]):
        return jsonify({"ok": False, "error": "Trunk nai"}), 404
    store["trunks"] = kept
    save_trunks(store)
    return jsonify({"ok": True, "trunks": _public_trunks(store)})

# ---------- Engine config sync (router/VPS engine pulls trunk + users) ----------
# Token-gated: header X-Engine-Token must match env ENGINE_TOKEN. Returns
# trunk credentials + gateway users (ha1) so the engine needs no local
# config editing. HTTPS only in production (Heroku).
import hmac as _hmac
ENGINE_TOKEN = os.environ.get("ENGINE_TOKEN", "")
ENGINE_DIR = os.path.join(BASE, "engine")

@app.route("/api/engine/config", methods=["GET"])
def api_engine_config():
    token = request.headers.get("X-Engine-Token", "") or request.args.get("token", "")
    if not ENGINE_TOKEN or not _hmac.compare_digest(token, ENGINE_TOKEN):
        return jsonify({"ok": False, "error": "bad engine token"}), 401
    store = load_store()
    users = load_users()
    return jsonify({"ok": True,
                    "sip_host": store.get("sip_host", ""),
                    "sip_user": store.get("sip_user", ""),
                    "sip_pass": store.get("sip_pass", ""),
                    "realm": users.get("realm", USERS_REALM),
                    "users": users.get("users", {}),
                    # Full trunk pool (sip_pass soho) — engine free SIP beche
                    # niye call pathabe; ei endpoint token-gated, tai safe.
                    "trunks": load_trunks()["trunks"]})

@app.route("/engine/<path:filename>")
def engine_files(filename):
    # Router install package (install.sh + sip-engine.tgz). No secrets inside;
    # the engine token is passed by the user as an install argument.
    return send_from_directory(ENGINE_DIR, filename)

# ---------- Next.js static UI (Material 3) ----------
@app.route("/classic")
@login_required
def classic():
    return redirect("/classic-ui")

@app.route("/", defaults={"path": ""})
@app.route("/<path:path>")
def next_ui(path):
    """Serve the Next.js static export at /. /api/* and the classic form
    routes above take precedence (registered first)."""
    if path.startswith(("api/", "login", "validate-", "check-sip", "call-two", "test", "classic")):
        return jsonify({"ok": False, "error": "not found"}), 404
    if os.path.isdir(NEXT_DIR):
        full = os.path.join(NEXT_DIR, path)
        if path and os.path.isfile(full):
            return send_from_directory(NEXT_DIR, path)
        index = os.path.join(NEXT_DIR, "index.html")
        if os.path.isfile(index):
            return send_from_directory(NEXT_DIR, "index.html")
    # No Next.js build yet — fall back to the classic Jinja panel
    if session.get("logged_in"):
        return redirect("/classic-ui")
    return redirect("/login")


if __name__ == "__main__":
    app.run(host="0.0.0.0", port=int(os.environ.get("PORT", "5000")))
