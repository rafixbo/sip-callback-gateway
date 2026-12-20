"""Panel config sync for the SIP engine (router/VPS/runner).

The admin panel (Heroku) is where the operator creates gateway users and sets the
trunk. The engine pulls that config over HTTPS with a shared token:
  GET {PANEL_URL}/api/engine/config   header X-Engine-Token: <token>
  -> {"sip_host","sip_user","sip_pass","realm","users": {...ha1 records...}}
Cached to disk; if the panel is unreachable the engine keeps the last
config and keeps calling. Env: PANEL_URL, ENGINE_TOKEN.
"""
import json, logging, os, threading, time, urllib.request

log = logging.getLogger("sip-callback")


def fetch_panel_config(panel_url, token, timeout=15):
    req = urllib.request.Request(
        panel_url.rstrip("/") + "/api/engine/config",
        headers={"X-Engine-Token": token, "User-Agent": "Groundwire"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.load(r)


class ConfigSync:
    """Polls the panel and applies trunk + gateway users to the server."""

    def __init__(self, server, panel_url, token, interval=60):
        self.server = server
        self.panel_url = panel_url
        self.token = token
        self.interval = interval
        self._stop = threading.Event()

    def apply(self, data):
        cfg = self.server.cfg
        changed = []
        for key in ("sip_host", "sip_user", "sip_pass"):
            if data.get(key) and getattr(cfg, key) != data[key]:
                setattr(cfg, key, data[key])
                changed.append(key)
        users = data.get("users")
        if isinstance(users, dict):
            # Write users.json cache where _load_users() reads it.
            path = cfg.users_file
            if not os.path.isabs(path):
                root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
                path = os.path.join(root, path)
            payload = {"realm": data.get("realm", cfg.gateway_realm), "users": users}
            try:
                os.makedirs(os.path.dirname(path), exist_ok=True)
                tmp = path + ".tmp"
                with open(tmp, "w") as f:
                    json.dump(payload, f)
                os.replace(tmp, path)
            except OSError as e:
                log.warning("users cache write failed: %s", e)
            self.server._users = users
            self.server._users_mtime = None
        trunks = data.get("trunks")
        if isinstance(trunks, list) and trunks:
            self.server.set_trunks(trunks)
        if changed:
            log.info("Panel config applied: %s", ", ".join(changed))
        return changed

    def poll_once(self):
        try:
            data = fetch_panel_config(self.panel_url, self.token)
        except Exception as e:
            log.warning("Panel config fetch failed (keeping last config): %s", e)
            return False
        self.apply(data)
        return True

    def start(self):
        def loop():
            while not self._stop.is_set():
                self.poll_once()
                self._stop.wait(self.interval)
        threading.Thread(target=loop, daemon=True).start()
        log.info("Panel config sync on: %s (every %ss)", self.panel_url, self.interval)

    def stop(self):
        self._stop.set()
