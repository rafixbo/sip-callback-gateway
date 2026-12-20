#!/bin/bash
# SIP callback check — the operator-r PC (Zorin) theke ImmortalWrt exit node diye.
# Kono secret ei file-e lekha nai: Tailscale auth key ar SIP password
# run korar somoy lukiye (hidden) chawa hobe, kothao save hobe na.
#
# Age: sip-callback-system.zip ta PC-te unzip koro, tarpor jekhan thekei chalao:
#   bash sip-callback-system/pc-check/sip-check-pc.sh
# Auth key ta ager chat-e deoa single-use key ta (ekbar use holei sesh).
set -u
# Script ta pc-check/ folder-e thake, project root tar parent — okhane jao,
# jate scripts/check_sip.py pawa jay.
cd "$(dirname "$0")/.." 2>/dev/null || true

EXIT_NODE="${TAILSCALE_EXIT_NODE:-immortalwrt-1}"
EXIT_NODE_IP="${EXIT_NODE_IP:-100.64.0.10}"
SIP_HOST="${SIP_HOST:-amarip.net}"
SIP_USER="${SIP_USER:-09649000003}"

if [ ! -f "scripts/check_sip.py" ]; then
  echo "scripts/check_sip.py pawa jacche na."
  echo "Age sip-callback-system.zip unzip kore oi folder-e dhuke script ta chalao."
  exit 1
fi

echo "== 1. Tailscale install (na thakle) =="
if ! command -v tailscale >/dev/null 2>&1; then
  curl -fsSL https://tailscale.com/install.sh | sh
else
  echo "tailscale ache."
fi

echo "== 2. Exit node join: $EXIT_NODE =="
EXIT_ON="$(tailscale status --json 2>/dev/null | python3 -c "import json,sys; d=json.load(sys.stdin); s=d.get('ExitNodeStatus') or {}; print('yes' if s.get('Online') else 'no')" 2>/dev/null || echo no)"
if [ "$EXIT_ON" = "yes" ]; then
  echo "Age thekei exit node-e connected."
else
  printf "Tailscale auth key dao (ager chat-er single-use key, lukiye nibo): "
  read -rs TAILSCALE_AUTHKEY; echo
  [ -z "$TAILSCALE_AUTHKEY" ] && { echo "Key dao nai — bondho korlam."; exit 1; }
  sudo tailscale up --reset --authkey="$TAILSCALE_AUTHKEY" --exit-node="$EXIT_NODE" --exit-node-allow-lan-access --accept-routes
  unset TAILSCALE_AUTHKEY
fi

echo "== 3. Route verify =="
tailscale status | head -n 8
echo "--- exit node list ---"
tailscale exit-node list 2>/dev/null | head -n 10 || true
echo "--- egress IP (etai amarip dekhbe — exit node-r PUBLIC BD IP) ---"
EGRESS="$(curl -s -m 10 https://api.ipify.org || echo FAILED)"
echo "Egress IP: $EGRESS"
echo "Exit node Tailscale IP: $EXIT_NODE_IP (100.x — sudhu tailnet er vitore, internet e jay na)"
COUNTRY="$(curl -s -m 10 "http://ip-api.com/json/$EGRESS?fields=country,countryCode" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('country','?')+' ('+d.get('countryCode','?')+')')" 2>/dev/null || echo "?")"
echo "Egress country: $COUNTRY"
case "$COUNTRY" in
  *"Bangladesh"*) echo "BD IP ✓ — amarip cholbe." ;;
  *) echo "⚠️ Egress BD na — exit node diye traffic jacche na mone hocche. tailscale status diye check koro." ;;
esac
export SIP_PUBLIC_IP="$EGRESS"

echo "== 4. SIP REGISTER check: $SIP_HOST ($SIP_USER) =="
printf "SIP password dao (lukiye nibo): "
read -rs SIP_PASS; echo
[ -z "$SIP_PASS" ] && { echo "Password dao nai — bondho korlam."; exit 1; }
SIP_HOST="$SIP_HOST" SIP_USER="$SIP_USER" SIP_PASS="$SIP_PASS" EXIT_NODE_IP="$EXIT_NODE_IP" SIP_PUBLIC_IP="$EGRESS" python3 scripts/check_sip.py
RC=$?
unset SIP_PASS
echo ""
if [ "$RC" -eq 0 ]; then
  echo "REGISTERED — SIP trunk thik ache, callback system live kora jabe."
else
  echo "NOT_REGISTERED — uporer reason dekho. 401 hole password/IP check koro,"
  echo "reply na ashle provider UDP-only — tokhon server.py (UDP 5060) chaliye dekho."
fi
