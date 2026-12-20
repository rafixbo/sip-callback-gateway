#!/usr/bin/env python3
"""Raw Python SIP callback server — entry point. No Asterisk.
Usage:
  python3 server.py                 # config from config/sip.json / panel/sip_store.json / env
  SIP_HOST=x SIP_USER=u SIP_PASS=p python3 server.py
Binds UDP 5060 (SIP) + RTP 10000-20000. Run on VPS, behind Tailscale exit-node
or SOCKS proxy routing (see proxy/ + tailscale/ — OS-level routing, no code change).
"""
import logging, os, signal, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from sipcore.callback_server import CallbackServer, Config

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s",
                    handlers=[logging.StreamHandler(), logging.FileHandler("callback.log")])

if __name__ == "__main__":
    cfg = Config.load()
    # Router mode: trunk + users come from the panel (PANEL_URL + ENGINE_TOKEN).
    panel_url = os.environ.get("PANEL_URL", "")
    engine_token = os.environ.get("ENGINE_TOKEN", "")
    srv = CallbackServer(cfg)
    if panel_url and engine_token:
        from sipcore.config_sync import ConfigSync
        sync = ConfigSync(srv, panel_url, engine_token)
        sync.poll_once()   # apply trunk/users before first REGISTER
        srv._config_sync = sync
        sync.start()
    if not cfg.sip_host or not cfg.sip_user:
        print("SIP_HOST / SIP_USER set koro — config/sip.json, panel, ba env diye.")
        print("Example: SIP_HOST=sip.provider.com SIP_USER=user SIP_PASS=pass python3 server.py")
        sys.exit(2)
    signal.signal(signal.SIGTERM, lambda *a: srv.stop())
    signal.signal(signal.SIGINT, lambda *a: srv.stop())
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        srv.stop()
