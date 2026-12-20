#!/bin/bash
# FORCE Tailscale connect — the operator-r PC (Zorin) ba VPS theke ek command-e.
# Usage: bash pc-check/force-tailscale.sh
# Kono secret ei file-e lekha nai: Tailscale auth key run korar somoy lukiye
# (hidden) chawa hobe, kothao save hobe na. Key ta single-use — ekbar join
# holei sesh, tai sudhu ei machine-e chalao.
#
# Ja kore:
#  1. Tailscale install (na thakle)
#  2. Purono connection chhere force re-join: --exit-node=immortalwrt-1
#     --exit-node-allow-lan-access --accept-routes --force-reauth
#  3. Verify: exit node online? egress IP + country BD?
#  4. BD na hole 5 bar retry kore, tarpor thambe.
set -u
cd "$(dirname "$0")/.." 2>/dev/null || true
EXIT_NODE="${TAILSCALE_EXIT_NODE:-immortalwrt-1}"
EXIT_NODE_IP="${EXIT_NODE_IP:-100.64.0.10}"

echo "== 1. Tailscale install (na thakle) =="
if ! command -v tailscale >/dev/null 2>&1; then
  curl -fsSL https://tailscale.com/install.sh | sh
else
  echo "tailscale ache."
fi

echo "== 2. FORCE connect: exit node $EXIT_NODE =="
printf "Tailscale auth key dao (single-use key, lukiye nibo): "
read -rs TAILSCALE_AUTHKEY; echo
[ -z "$TAILSCALE_AUTHKEY" ] && { echo "Key dao nai — bondho korlam."; exit 1; }
sudo tailscale down 2>/dev/null || true
sudo tailscale up --reset --authkey="$TAILSCALE_AUTHKEY" --exit-node="$EXIT_NODE" \
  --exit-node-allow-lan-access --accept-routes --force-reauth
unset TAILSCALE_AUTHKEY

echo "== 3. Verify (BD IP na asha porjonto retry) =="
for i in 1 2 3 4 5; do
  echo "--- try $i/5 ---"
  tailscale status | head -n 6
  echo "--- exit node list ---"
  tailscale exit-node list 2>/dev/null | head -n 6 || true
  EGRESS="$(curl -s -m 10 https://api.ipify.org || echo FAILED)"
  COUNTRY="$(curl -s -m 10 "http://ip-api.com/json/$EGRESS?fields=country,countryCode" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('country','?')+' ('+d.get('countryCode','?')+')')" 2>/dev/null || echo "?")"
  echo "Egress IP: $EGRESS — $COUNTRY (exit node Tailscale IP: $EXIT_NODE_IP)"
  case "$COUNTRY" in
    *"Bangladesh"*)
      echo "FORCE TAILSCALE ✓ CONNECTED — egress BD, amarip cholbe."
      echo "Ekhon call dao: bash pc-check/call-two-pc.sh 01889315895 01700000002"
      echo "Ba callback server force mode-e: FORCE_BD_EGRESS=1 python3 server.py"
      exit 0 ;;
    *) echo "Ekhono BD na — 10s por abar try..."; sleep 10 ;;
  esac
done
echo "5 bar try koreo BD egress ashe nai. tailscale status dekho — exit node online kina, ar ImmortalWrt router on ache kina."
exit 1
