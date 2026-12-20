#!/bin/bash
# Call two numbers + bridge them — the operator-r PC (Zorin) theke ImmortalWrt exit node diye.
# Usage: bash pc-check/call-two-pc.sh 01889315895 01700000002
# Kono secret ei file-e lekha nai: Tailscale auth key ar SIP password
# run korar somoy lukiye (hidden) chawa hobe, kothao save hobe na.
# amarip.net BD IP chara connect hoy na — tai age exit node join korte hobe.
set -u
cd "$(dirname "$0")/.." 2>/dev/null || true
NUM_A="${1:-01889315895}"
NUM_B="${2:-01700000002}"
EXIT_NODE="${TAILSCALE_EXIT_NODE:-immortalwrt-1}"
EXIT_NODE_IP="${EXIT_NODE_IP:-100.64.0.10}"
SIP_HOST="${SIP_HOST:-amarip.net}"
SIP_USER="${SIP_USER:-09649000003}"
[ -f "scripts/call_two.py" ] || { echo "scripts/call_two.py pawa jacche na — zip unzip kore project folder-e dhuko."; exit 1; }
echo "== 1. Tailscale exit node: $EXIT_NODE =="
if ! command -v tailscale >/dev/null 2>&1; then
  curl -fsSL https://tailscale.com/install.sh | sh
fi
EXIT_ON="$(tailscale status --json 2>/dev/null | python3 -c "import json,sys; d=json.load(sys.stdin); s=d.get('ExitNodeStatus') or {}; print('yes' if s.get('Online') else 'no')" 2>/dev/null || echo no)"
if [ "$EXIT_ON" = "yes" ]; then
  echo "Age thekei exit node-e connected."
else
  printf "Tailscale auth key dao (single-use key, lukiye nibo): "
  read -rs TAILSCALE_AUTHKEY; echo
  [ -z "$TAILSCALE_AUTHKEY" ] && { echo "Key dao nai — bondho korlam."; exit 1; }
  sudo tailscale up --reset --authkey="$TAILSCALE_AUTHKEY" --exit-node="$EXIT_NODE" --exit-node-allow-lan-access --accept-routes
  unset TAILSCALE_AUTHKEY
fi
echo "--- egress IP (etai amarip dekhbe — exit node-r PUBLIC BD IP, BD hote hobe) ---"
EGRESS="$(curl -s -m 10 https://api.ipify.org || echo FAILED)"
echo "Egress IP: $EGRESS"
echo "Exit node Tailscale IP: $EXIT_NODE_IP (100.x — sudhu tailnet er vitore)"
COUNTRY="$(curl -s -m 10 "http://ip-api.com/json/$EGRESS?fields=country,countryCode" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('country','?')+' ('+d.get('countryCode','?')+')')" 2>/dev/null || echo "?")"
echo "Egress country: $COUNTRY"
case "$COUNTRY" in
  *"Bangladesh"*) echo "BD IP ✓ — amarip cholbe." ;;
  *) echo "⚠️ Egress BD na — call jabe na. Age exit node thik koro."; exit 1 ;;
esac
export SIP_PUBLIC_IP="$EGRESS"
echo "== 2. Call $NUM_A + $NUM_B, bridge korbo =="
printf "SIP password dao (lukiye nibo): "
read -rs SIP_PASS; echo
[ -z "$SIP_PASS" ] && { echo "Password dao nai — bondho korlam."; exit 1; }
SIP_HOST="$SIP_HOST" SIP_USER="$SIP_USER" SIP_PASS="$SIP_PASS" EXIT_NODE_IP="$EXIT_NODE_IP" SIP_PUBLIC_IP="$EGRESS" python3 scripts/call_two.py "$NUM_A" "$NUM_B"
RC=$?
unset SIP_PASS
[ "$RC" -eq 0 ] && echo "Done — duijon kotha bolse." || echo "Call hoy nai — uporer log dekho (REGISTERED / 401 / BD IP)."
