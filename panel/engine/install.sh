#!/bin/sh
# SIP Engine (Go, ~0.9 MB) router install — panel Heroku te, engine router e.
# Usage: wget -O - https://PANEL/engine/install.sh | sh -s -- ENGINE_TOKEN
set -e
PANEL="https://your-panel.example.com"
TOKEN="$1"
if [ -z "$TOKEN" ]; then
  echo "ERROR: token required: wget -O - $PANEL/engine/install.sh | sh -s -- TOKEN"
  exit 1
fi
echo "== SIP Engine (Go) install started =="

# --- arch detect ---
M="$(uname -m)"
case "$M" in
  aarch64) ARCH="arm64" ;;
  armv7*)  ARCH="arm7" ;;
  armv6*|armv5*|arm*) ARCH="arm5" ;;
  mipsel*) ARCH="mipsle" ;;
  mips*)   ARCH="mips" ;;
  x86_64)  ARCH="amd64" ;;
  *) echo "ERROR: unknown arch: $M"; exit 1 ;;
esac
echo "Router arch: $M -> $ARCH"

# --- free space check (binary ~0.9MB + sounds ~0.4MB) ---
FREE_KB="$(df -k /overlay 2>/dev/null | tail -n 1 | awk '{print $4}')"
case "$FREE_KB" in ''|*[!0-9]*) FREE_KB="$(df -k / | tail -n 1 | awk '{print $4}')" ;; esac
case "$FREE_KB" in ''|*[!0-9]*) FREE_KB=999999 ;; esac
echo "Free space: ${FREE_KB} KB"
if [ "$FREE_KB" -lt 1536 ]; then
  echo "ERROR: less than 1.5 MB free. Free some space, then run again."
  exit 1
fi

# --- download engine + sounds ---
mkdir -p /opt/sip-engine/config /opt/sip-engine/sounds
echo "Engine download hocche ($ARCH)..."
/etc/init.d/sip-engine stop 2>/dev/null || true
sleep 1
wget -q -O /opt/sip-engine/sip-engine.new "$PANEL/engine/bin/sip-engine-$ARCH" || \
  wget -O /opt/sip-engine/sip-engine.new "$PANEL/engine/bin/sip-engine-$ARCH"
mv /opt/sip-engine/sip-engine.new /opt/sip-engine/sip-engine
chmod +x /opt/sip-engine/sip-engine
wget -q -O /tmp/sounds.tgz "$PANEL/engine/sounds.tgz" || \
  wget -O /tmp/sounds.tgz "$PANEL/engine/sounds.tgz"
tar -xzf /tmp/sounds.tgz -C /opt/sip-engine
rm -f /tmp/sounds.tgz
ls -lh /opt/sip-engine/sip-engine

# --- env (local panel mode: router ei sob) ---
ADMIN_PW=""
if [ -f /opt/sip-engine/engine.env ]; then
  ADMIN_PW="$(grep '^export ADMIN_PASSWORD=' /opt/sip-engine/engine.env | cut -d= -f2-)"
fi
if [ -z "$ADMIN_PW" ]; then
  ADMIN_PW="$(head -c 64 /dev/urandom | tr -dc 'a-zA-Z0-9' | head -c 12)"
fi
cat > /opt/sip-engine/engine.env <<EOF
export PANEL_URL=$PANEL
export ENGINE_TOKEN=$TOKEN
export PANEL_LOCAL=1
export ADMIN_PASSWORD=$ADMIN_PW
EOF
# public IPv6 thakle bahirer user direct register korte parbe (shared IPv4 bypass)
IPV6="$(ip -6 addr show br-lan scope global 2>/dev/null | grep -o 'inet6 2[0-9a-f:]*' | head -n1 | cut -d' ' -f2)"
if [ -n "$IPV6" ]; then
  echo "export GW_PUBLIC_IP6=$IPV6" >> /opt/sip-engine/engine.env
  echo "Public IPv6 paisi: $IPV6"
fi
chmod 600 /opt/sip-engine/engine.env

# --- procd service (boot e auto-start, crash e respawn) ---
cat > /etc/init.d/sip-engine <<'EOF'
#!/bin/sh /etc/rc.common
START=99
USE_PROCD=1
start_service() {
    procd_open_instance
    procd_set_param command /bin/sh -c '. /opt/sip-engine/engine.env; exec /opt/sip-engine/sip-engine'
    procd_set_param respawn 3600 5 0
    procd_set_param stdout 1
    procd_set_param stderr 1
    procd_close_instance
}
EOF
chmod +x /etc/init.d/sip-engine
/etc/init.d/sip-engine enable || true
rm -f /opt/sip-engine/panel.port
/etc/init.d/sip-engine restart 2>/dev/null || /etc/init.d/sip-engine start || true

# --- firewall: SIP + RTP UDP khula (gateway user baire theke register/call) ---
uci -q delete firewall.sip_engine || true
uci set firewall.sip_engine=rule || true
uci set firewall.sip_engine.name='SIP Engine' || true
uci set firewall.sip_engine.src='wan' || true
uci set firewall.sip_engine.proto='udp' || true
uci set firewall.sip_engine.dest_port='5060 10000-20000' || true
uci set firewall.sip_engine.target='ACCEPT' || true
uci commit firewall || true
/etc/init.d/firewall reload >/dev/null 2>&1 || true

# panel uthte ektu somoy lagte pare (prothom bar seed sync) — port file er jonno wait
i=0
while [ ! -f /opt/sip-engine/panel.port ] && [ "$i" -lt 20 ]; do
  sleep 1
  i=$((i+1))
done
sleep 2
PANEL_PORT="$(cat /opt/sip-engine/panel.port 2>/dev/null || echo 8080)"
LAN_IP="$(ip -4 addr show br-lan 2>/dev/null | grep -o 'inet [0-9.]*' | head -n1 | cut -d' ' -f2)"
[ -z "$LAN_IP" ] && LAN_IP="192.168.1.1"
echo ""
echo "== Install complete =="
echo "Admin panel (router ei): http://$LAN_IP:$PANEL_PORT"
echo "Admin password: $ADMIN_PW"
[ -n "$IPV6" ] && echo "Bahirer user er SIP server (IPv6): [$IPV6]"
echo "Engine log dekhte: logread | grep -i sip"
echo "In the SIP app, use the router address as server and the user/password from Gateway Users in the panel."
logread 2>/dev/null | grep -iE 'sip|REGISTERED' | tail -n 5 || true
