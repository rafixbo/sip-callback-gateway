#!/bin/sh
# SIP relay client (frpc) router install - outside IPv4 via the server relay.
# Usage: wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN [PANEL_URL]
# Legacy form also works: sh -s -- FRP_TOKEN (uses default server)
set -e
PANEL="${3:-https://your-panel.example.com}"
SERVER="203.0.113.10"
if [ -n "$2" ]; then SERVER="$1"; TOKEN="$2"; else TOKEN="$1"; fi
if [ -z "$TOKEN" ]; then
  echo "ERROR: token required"
  exit 1
fi
echo "== SIP relay client install started =="
mkdir -p /opt/sip-relay
/etc/init.d/sip-relay stop 2>/dev/null || true
sleep 1
wget -q -O /opt/sip-relay/frpc.new "$PANEL/engine/bin/frpc-arm64" || \
  wget -O /opt/sip-relay/frpc.new "$PANEL/engine/bin/frpc-arm64"
mv /opt/sip-relay/frpc.new /opt/sip-relay/frpc
chmod +x /opt/sip-relay/frpc
cat > /opt/sip-relay/frpc.toml <<EOF
serverAddr = "$SERVER"
serverPort = 7530
auth.method = "token"
auth.token = "$TOKEN"

[[proxies]]
name = "trunk"
type = "udp"
localIP = "127.0.0.1"
localPort = 15060
remotePort = 22651

[[proxies]]
name = "balance"
type = "http"
localIP = "127.0.0.1"
localPort = 18080
customDomains = ["balance.local"]
EOF
wget -q -O /opt/sip-relay/sip-forwarder.new "$PANEL/engine/bin/sip-forwarder-arm64" || \
  wget -O /opt/sip-relay/sip-forwarder.new "$PANEL/engine/bin/sip-forwarder-arm64"
mv /opt/sip-relay/sip-forwarder.new /opt/sip-relay/sip-forwarder
chmod +x /opt/sip-relay/sip-forwarder
cat > /etc/init.d/sip-forwarder <<'EOS'
#!/bin/sh /etc/rc.common
START=95
STOP=10
USE_PROCD=1
start_service() {
  procd_open_instance
  procd_set_param command /opt/sip-relay/sip-forwarder
  procd_set_param respawn 3600 5 0
  procd_set_param stdout 1
  procd_set_param stderr 1
  procd_close_instance
}
EOS
chmod +x /etc/init.d/sip-forwarder
/etc/init.d/sip-forwarder enable
/etc/init.d/sip-forwarder restart
cat > /etc/init.d/sip-relay <<'EOS'
#!/bin/sh /etc/rc.common
START=96
STOP=10
USE_PROCD=1
start_service() {
  procd_open_instance
  procd_set_param command /opt/sip-relay/frpc -c /opt/sip-relay/frpc.toml
  procd_set_param respawn 3600 5 0
  procd_set_param stdout 1
  procd_set_param stderr 1
  procd_close_instance
}
EOS
chmod +x /etc/init.d/sip-relay
/etc/init.d/sip-relay enable
/etc/init.d/sip-relay start
sleep 3
echo "== Relay client live =="
echo "Router is now only the local exit relay; engine and panel run on server"
logread 2>/dev/null | grep -i frpc | tail -n 5 || true
