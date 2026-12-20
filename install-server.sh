#!/bin/sh
# One-command SIP gateway server install from GitHub.
#   wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh
# Clones the repo, builds the engine (panel embedded), starts frps + engine,
# then prints the panel URL and the ready router/SBC install command.
# Idempotent: re-running updates code and keeps config/password/token.
set -e
REPO="${REPO:-https://github.com/rafixbo/sip-callback-gateway.git}"
DIR="${SIP_DIR:-$HOME/sip-engine}"
SRC="$DIR/src"
OS="$(uname -s | tr 'A-Z' 'a-z')"; ARCH="$(uname -m)"
case "$ARCH" in x86_64|amd64) ARCH=amd64;; aarch64|arm64) ARCH=arm64;; armv7*) ARCH=arm7;; *) echo "ERROR: unsupported arch $ARCH"; exit 1;; esac
case "$OS" in linux|freebsd) ;; *) echo "ERROR: unsupported OS $OS"; exit 1;; esac
echo "== SIP gateway server install: $OS/$ARCH -> $DIR =="
mkdir -p "$DIR/config" "$DIR/sounds"
# 1. Clone / update source from GitHub
if [ -d "$SRC/.git" ]; then git -C "$SRC" pull --ff-only || true
elif command -v git >/dev/null 2>&1; then git clone --depth 1 "$REPO" "$SRC"
else echo "ERROR: git is required (apt install git / pkg install git)"; exit 1; fi
# 2. Build engine (panel embedded) - needs Go
command -v go >/dev/null 2>&1 || { echo "ERROR: Go is required (https://go.dev/dl/)"; exit 1; }
(cd "$SRC/engine-go" && CGO_ENABLED=0 GOOS="$OS" GOARCH="$ARCH" go build -trimpath -ldflags="-s -w" -o "$DIR/sip-engine.new" .)
mv "$DIR/sip-engine.new" "$DIR/sip-engine"; chmod +x "$DIR/sip-engine"
cp "$SRC"/sounds/*.wav "$DIR/sounds/" 2>/dev/null || true
# 3. frps relay server binary
if [ ! -x "$DIR/frps" ]; then
  FRP_VER="0.72.1"
  FRP_ARCH="$ARCH"; [ "$ARCH" = arm7 ] && FRP_ARCH=arm_hf
  FRP_ASSET="frp_${FRP_VER}_${OS}_${FRP_ARCH}.tar.gz"
  { wget -q -O /tmp/frp.tgz "https://github.com/rafixbo/sip-callback-gateway/releases/download/v2.1.5/$FRP_ASSET" \
      || wget -q -O /tmp/frp.tgz "https://sip-callback-rafi-9f126e38e439.herokuapp.com/engine/bin/$FRP_ASSET" \
      || wget -q -O /tmp/frp.tgz "https://github.com/fatedier/frp/releases/download/v$FRP_VER/$FRP_ASSET"; } \
    && tar -xzf /tmp/frp.tgz -C /tmp && cp /tmp/frp_${FRP_VER}_${OS}_${FRP_ARCH}/frps "$DIR/frps" && chmod +x "$DIR/frps" \
    || echo "WARN: frps download failed - router relay will not connect until frps is placed in $DIR"
fi
# 4. Secrets + server IP (generate once, keep on re-run)
gen() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-32; }
IP="$(wget -qO- http://api.ipify.org 2>/dev/null || curl -s http://api.ipify.org || echo YOUR-SERVER-IP)"
if [ -f "$DIR/engine.env" ]; then
  echo "Existing config kept: $DIR/engine.env"
  grep -q '^SERVER_IP=' "$DIR/engine.env" || echo "SERVER_IP=\"$IP\"" >> "$DIR/engine.env"
  # Migrate panel off the frps vhost port so tunnels/direct access work.
  sed -i.bak 's/^PANEL_PORT=7530$/PANEL_PORT=8080/' "$DIR/engine.env" 2>/dev/null || true
else
  ADMIN_PASSWORD="$(gen | cut -c1-16)"; FRP_TOKEN="$(gen)"
  cat > "$DIR/engine.env" <<EOF
PANEL_LOCAL=1
ADMIN_PASSWORD="$ADMIN_PASSWORD"
LOCAL_PORT=5060
SHARED_RTP=1
TRUNK_PROXY=127.0.0.1:22651
TRUNK_MEDIA_PROXY=127.0.0.1:22651
PANEL_PORT=8080
GW_PUBLIC_IP="$IP"
SERVER_IP="$IP"
FRP_TOKEN="$FRP_TOKEN"
SIP_USER_AGENT="PortSIP UC Client Android - v13.0.1"
EOF
  chmod 600 "$DIR/engine.env"
fi
. "$DIR/engine.env"
cat > "$DIR/frps.toml" <<EOF
bindPort = 7530
vhostHTTPPort = 7530
auth.method = "token"
auth.token = "$FRP_TOKEN"
allowPorts = [{ start = 22651, end = 22651 }]
EOF
chmod 600 "$DIR/frps.toml"
cat > "$DIR/run.sh" <<'EOR'
#!/bin/sh
cd "$(dirname "$0")"
set -a; . ./engine.env; set +a
pgrep -x frps >/dev/null 2>&1 || nohup ./frps -c frps.toml >> frps.log 2>&1 &
exec ./sip-engine >> engine.log 2>&1
EOR
chmod +x "$DIR/run.sh"
# 5. Start (systemd if available, else nohup + cron watchdog)
if command -v systemctl >/dev/null 2>&1 && [ "$(id -u)" = "0" ]; then
  cat > /etc/systemd/system/sip-engine.service <<EOF
[Unit]
Description=SIP gateway engine
After=network.target
[Service]
WorkingDirectory=$DIR
ExecStart=$DIR/run.sh
Restart=always
[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload; systemctl enable sip-engine >/dev/null 2>&1 || true
  systemctl restart sip-engine
else
  pkill -x sip-engine 2>/dev/null || true; sleep 1
  nohup "$DIR/run.sh" >/dev/null 2>&1 &
  (crontab -l 2>/dev/null | grep -v sip-engine; echo "*/5 * * * * pgrep -x sip-engine >/dev/null || nohup $DIR/run.sh >/dev/null 2>&1 &") | crontab - 2>/dev/null || true
fi
sleep 3
echo ""
echo "== Done =="
echo "Panel:    http://$IP:8080/   (direct panel port; put HTTPS/reverse proxy in front for production)"
echo "Tunnel test: cloudflared tunnel --url http://localhost:8080"
echo "Username: admin"
echo "Password: $ADMIN_PASSWORD"
echo "SIP:      users enter $IP (UDP, port 5060)"
echo ""
echo "Add a router/SBC (run on the router in the trunk country):"
echo "  wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- $IP $FRP_TOKEN"
echo "The same ready command is in Panel -> Settings -> Add router / SBC."
echo "Update later: re-run this script (config and secrets are kept)."
