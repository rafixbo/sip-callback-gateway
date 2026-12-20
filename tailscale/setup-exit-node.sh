#!/bin/bash
# Tailscale exit-node mode — VPS er SOB traffic exit node diye jabe.
# Usage:
#   TAILSCALE_AUTHKEY=tskey-auth-xxx TAILSCALE_EXIT_NODE=<node-name-or-100.x-IP> sudo bash tailscale/setup-exit-node.sh
#   --off : exit node bondho kore direct route
#   --status : ekhon kon route e achi dekhao
# IMPORTANT: Muse/Arlo-r nijer Tailscale client e exit node support NAI
# (client-only, TCP-only, kono hosting kore na). Tai exit node ta VPS ei
# chalate hobe — ekhane asol Tailscale install hoy.
# Exit node ta age thekei tomar tailnet e thakte hobe, ar "Allow exit node"
# hisebe approve kora thakte hobe (Tailscale admin console theke).
set -e
cd "$(dirname "$0")/.."
[ -f .env ] && set -a && . ./.env && set +a
say_ip() { echo "Public IP ekhon: $(curl -s -m 10 https://api.ipify.org || echo FAILED)"; }
case "$1" in
  --status)
    tailscale status 2>&1 | head -n 30; say_ip; exit 0;;
  --off)
    tailscale up --exit-node= --accept-routes 2>&1 | tail -n 3
    echo "Exit node OFF — direct route."; say_ip; exit 0;;
esac
: "${TAILSCALE_EXIT_NODE:?TAILSCALE_EXIT_NODE .env e boshao — exit node er naam ba 100.x IP}"
# Stage 1: key + exit node format validation (key kokhono print hobe na)
if [ -n "$TAILSCALE_AUTHKEY" ]; then
  echo "== Tailscale key validation =="
  python3 scripts/validate_tailscale.py --authkey "$TAILSCALE_AUTHKEY" --exit-node "$TAILSCALE_EXIT_NODE" || { echo "Key/exit-node valid na — upore error dekho, thik kore abar chalao."; exit 2; }
fi
echo "Direct IP age: $(curl -s -m 8 https://api.ipify.org)"
echo "== Tailscale install (VPS) =="
if ! command -v tailscale >/dev/null 2>&1; then
  curl -fsSL https://tailscale.com/install.sh | sh
fi
echo "== tailscale up --exit-node=${TAILSCALE_EXIT_NODE} =="
if [ -n "$TAILSCALE_AUTHKEY" ]; then
  tailscale up --authkey="$TAILSCALE_AUTHKEY" --exit-node="$TAILSCALE_EXIT_NODE" --exit-node-allow-lan-access --accept-routes
else
  # authkey na thakle login link asbe — terminal e dekhabe, approve koro
  tailscale up --exit-node="$TAILSCALE_EXIT_NODE" --exit-node-allow-lan-access --accept-routes
fi
sleep 3
tailscale status | head -n 20
say_ip
echo "== SIP registration check (sob traffic exit node diye) =="
grep -a "REGISTERED" callback.log 2>/dev/null | tail -n 3 || echo "callback.log e REGISTERED nai ekhono — python3 server.py cholche kina dekho"
echo "callback.log e REGISTERED dekhale bujhba: SIP reg + SIP call + RTP — sob exit node diye jacche ✓"
echo ""
echo "Exit node ON ✓ — VPS er sob traffic (SIP 5060 + RTP + panel) ekhon"
echo "${TAILSCALE_EXIT_NODE} diye jacche. Off: sudo bash tailscale/setup-exit-node.sh --off"
echo "Route check: bash tailscale/check-route.sh"
