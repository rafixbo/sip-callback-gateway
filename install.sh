#!/bin/bash
# SIP Callback System — RAW PYTHON, no Asterisk. 1-command install, Ubuntu 22.04/24.04 VPS.
# Usage:  cp config/sip.json.example config/sip.json   # fill SIP_HOST / SIP_USER / SIP_PASS / SIP_DID
#         (or panel e boshao) — tarpor:
#         sudo bash install.sh
set -e
cd "$(dirname "$0")"
[ -f .env ] && set -a && . ./.env && set +a
echo "== Python deps (stdlib only for SIP core; Flask for panel) =="
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y python3 python3-pip curl
pip3 install --break-system-packages -q flask gtts || true
echo "== SIP server service (raw Python, UDP 5060 + RTP 10000-20000) =="
cat > /etc/systemd/system/sip-callback.service <<'EOF'
[Unit]
Description=Raw Python SIP Callback Server
After=network.target tailscale.service
[Service]
WorkingDirectory=/opt/sip-callback-system
ExecStart=/usr/bin/python3 server.py
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
EOF
cat > /etc/systemd/system/sip-callback-panel.service <<'EOF'
[Unit]
Description=SIP Callback Panel
After=network.target
[Service]
WorkingDirectory=/opt/sip-callback-system
ExecStart=/usr/bin/python3 panel/app.py
Restart=always
Environment=PORT=5000
[Install]
WantedBy=multi-user.target
EOF
mkdir -p /opt/sip-callback-system && cp -r . /opt/sip-callback-system/ 2>/dev/null || true
systemctl daemon-reload
systemctl enable --now sip-callback
systemctl enable --now sip-callback-panel || true
echo "== Route: PROXY_MODE=${PROXY_MODE:-direct} =="
case "${PROXY_MODE:-direct}" in
  socks5) bash proxy/setup-proxy.sh;;
  tailscale) bash tailscale/setup-exit-node.sh;;
  *) echo "Direct route — kono proxy/exit-node na. Change korte .env e PROXY_MODE boshao.";;
esac
echo ""
echo "DONE ✓  Panel: http://YOUR-VPS-IP:5000  (password: ADMIN_PASSWORD / ChangeMe123!)"
echo "SIP server: python3 server.py — UDP 5060, logs: tail -f /opt/sip-callback-system/callback.log"
echo "Test (no SIP needed): python3 scripts/test_sipcore.py"
echo "Live test: call your DID ${SIP_DID:-<DID>} — reject hobe, tarpor callback asbe."
