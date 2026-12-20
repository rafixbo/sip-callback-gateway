#!/bin/bash
# Route check: direct vs proxy vs exit-node — ekhon traffic kon poth e jacche?
# Usage: bash tailscale/check-route.sh
echo "--- egress IP (etai SIP provider dekhbe) ---"
curl -s -m 10 https://api.ipify.org; echo
echo "--- tailscale ---"
tailscale status 2>&1 | head -n 5 || echo "tailscale not installed / not up"
echo "--- redsocks (SOCKS proxy) ---"
systemctl is-active redsocks 2>/dev/null || echo "redsocks off"
ss -tlnp 2>/dev/null | grep -E "12345|10053" || echo "no redsocks listener"
echo "--- raw Python SIP server ---"
ss -ulnp 2>/dev/null | grep ":5060" || echo "SIP server UDP 5060 te listen korche na — python3 server.py chalao"
grep -a "REGISTERED" callback.log /opt/sip-callback-system/callback.log 2>/dev/null | tail -n 3 || echo "callback.log e REGISTERED nai ekhono"
