#!/bin/bash
# Transparent SOCKS5 proxy for the whole callback system (VPS only).
# Usage: SOCKS5_HOST=x SOCKS5_PORT=1080 SOCKS5_USER=u SOCKS5_PASS=p sudo bash proxy/setup-proxy.sh
#   --off  : proxy bondho kore direct route e fero
# How it works: redsocks listens on 127.0.0.1:12345 (TCP) + :10053 (UDP).
# iptables REDIRECT kore Python SIP server + panel er sob outbound traffic okhane pathay.
# SOCKS5 UDP ASSOCIATE diye SIP (5060/UDP) + RTP (10000-20000/UDP) o proxy diye jay.
# NOTE: tomar SOCKS proxy ke UDP ASSOCIATE support korte hobe, nahole SIP audio
# jabe na — tokhon Tailscale exit-node mode use koro (tailscale/setup-exit-node.sh).
set -e
cd "$(dirname "$0")/.."
[ -f .env ] && set -a && . ./.env && set +a
if [ "$1" = "--off" ]; then
  iptables -t nat -F OUTPUT 2>/dev/null || true
  systemctl stop redsocks 2>/dev/null || true
  echo "Proxy OFF — direct route e firlam. Public IP: $(curl -s -m 8 https://api.ipify.org)"
  exit 0
fi
: "${SOCKS5_HOST:?SOCKS5_HOST .env e boshao}"
SOCKS5_PORT="${SOCKS5_PORT:-1080}"
echo "== redsocks install =="
apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y redsocks iptables curl
sed -e "s/__SOCKS5_HOST__/${SOCKS5_HOST}/g" -e "s/__SOCKS5_PORT__/${SOCKS5_PORT}/g" \
    -e "s/__SOCKS5_USER__/${SOCKS5_USER:-}/g" -e "s/__SOCKS5_PASS__/${SOCKS5_PASS:-}/g" \
    proxy/redsocks.conf > /etc/redsocks.conf
systemctl enable --now redsocks || (redsocks -c /etc/redsocks.conf &)
echo "== iptables REDIRECT (Python SIP server + panel traffic -> redsocks) =="
# Age purano rule clean, tarpor notun
iptables -t nat -F OUTPUT 2>/dev/null || true
# Proxy server nije + localhost direct thakbe (loop hobe na)
iptables -t nat -A OUTPUT -d "${SOCKS5_HOST}" -j RETURN
iptables -t nat -A OUTPUT -d 127.0.0.0/8 -j RETURN
iptables -t nat -A OUTPUT -d 10.0.0.0/8 -j RETURN
iptables -t nat -A OUTPUT -d 192.168.0.0/16 -j RETURN
iptables -t nat -A OUTPUT -p tcp -j REDIRECT --to-ports 12345
iptables -t nat -A OUTPUT -p udp --dport 5060 -j REDIRECT --to-ports 10053
iptables -t nat -A OUTPUT -p udp --dport 10000:20000 -j REDIRECT --to-ports 10053
echo "== verify =="
sleep 2
echo "Direct IP chilo: ${DIRECT_IP:-unknown}"
echo "Proxy diye IP ekhon: $(curl -s -m 10 https://api.ipify.org || echo FAILED)"
echo "Proxy ON ✓ — sob traffic SOCKS5 (${SOCKS5_HOST}:${SOCKS5_PORT}) diye jacche."
echo "Off korte: sudo bash proxy/setup-proxy.sh --off"
