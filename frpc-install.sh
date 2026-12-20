#!/bin/sh
# Universal SIP relay installer (Linux, macOS, FreeBSD, OpenWrt).
#
# Usage:
#   sh frpc-install.sh SERVER_IP FRP_TOKEN [PROVIDER_HOST]
#
#   SERVER_IP      Public IP (or host name) of the relay server running frps.
#   FRP_TOKEN      Shared frp authentication token.
#   PROVIDER_HOST  SIP provider host name (default: provider.example.com).
#
# Optional environment overrides:
#   PROVIDER_IP        Provider SIP IP; skips DNS lookup of PROVIDER_HOST.
#   PROVIDER_API_BASE  Provider account API base URL (default https://PROVIDER_HOST).
#   SIP_RELAY_DIR      Install directory (default /opt/sip-relay when
#                      writable, otherwise $HOME/.sip-relay).
#
# Installs frpc plus the SIP forwarder, writes frpc.toml and provider.env,
# and registers a service (OpenWrt procd, systemd, macOS launchd, or a
# nohup + cron @reboot fallback). Safe to re-run: files are replaced and
# the service is restarted.
set -eu

FRP_VERSION="0.72.1"
RELEASE_BASE="https://github.com/rafixbo/sip-callback-gateway/releases/download/v2.1.5"
FRP_BASE="$RELEASE_BASE"
FRP_UPSTREAM="https://github.com/fatedier/frp/releases/download/v${FRP_VERSION}"
FORWARDER_BASE="$RELEASE_BASE"
HEROKU_MIRROR="https://sip-callback-rafi-9f126e38e439.herokuapp.com/engine/bin"

usage() {
    echo "Usage: sh frpc-install.sh SERVER_IP FRP_TOKEN [PROVIDER_HOST]" >&2
    exit 1
}

[ $# -ge 2 ] && [ $# -le 3 ] || usage
SERVER_IP=$1
FRP_TOKEN=$2
PROVIDER_HOST=${3:-provider.example.com}
[ -n "$SERVER_IP" ] && [ -n "$FRP_TOKEN" ] || usage

# Host/IP values end up in config files; keep them to safe characters.
case "$SERVER_IP" in
    *[!A-Za-z0-9._:-]*) echo "error: SERVER_IP contains unsupported characters" >&2; exit 1 ;;
esac
case "$PROVIDER_HOST" in
    *[!A-Za-z0-9._-]*) echo "error: PROVIDER_HOST contains unsupported characters" >&2; exit 1 ;;
esac
PROVIDER_IP=${PROVIDER_IP:-}
PROVIDER_API_BASE=${PROVIDER_API_BASE:-https://${PROVIDER_HOST}}
case "$PROVIDER_IP" in
    *[!A-Za-z0-9.:-]*) echo "error: PROVIDER_IP contains unsupported characters" >&2; exit 1 ;;
esac
case "$PROVIDER_API_BASE" in
    *[!A-Za-z0-9._:/-]*) echo "error: PROVIDER_API_BASE contains unsupported characters" >&2; exit 1 ;;
esac

# --- Detect OS and architecture -------------------------------------------
OS=$(uname -s | tr 'ABCDEFGHIJKLMNOPQRSTUVWXYZ' 'abcdefghijklmnopqrstuvwxyz')
case "$OS" in
    linux|darwin|freebsd) ;;
    *) echo "error: unsupported operating system: $(uname -s)" >&2; exit 1 ;;
esac

MACHINE=$(uname -m)
case "$MACHINE" in
    x86_64|amd64)        ARCH=amd64;  FRP_ARCH=amd64 ;;
    aarch64|arm64)       ARCH=arm64;  FRP_ARCH=arm64 ;;
    armv7l|armv7*)       ARCH=arm7;   FRP_ARCH=arm_hf ;;
    i386|i486|i586|i686) ARCH=386;    FRP_ARCH=386 ;;
    mipsel|mipsle)       ARCH=mipsle; FRP_ARCH=mipsle ;;
    *) echo "error: unsupported architecture: $MACHINE" >&2; exit 1 ;;
esac

# frp publishes only some OS/arch combinations.
case "$OS/$ARCH" in
    linux/amd64|linux/arm64|linux/arm7|linux/386|linux/mipsle) ;;
    darwin/amd64|darwin/arm64) ;;
    freebsd/amd64) ;;
    *) echo "error: no frpc release asset for $OS/$ARCH" >&2; exit 1 ;;
esac

echo "Detected: $OS/$ARCH"

# --- Pick install directory -------------------------------------------------
if [ -n "${SIP_RELAY_DIR:-}" ]; then
    INSTALL_DIR=$SIP_RELAY_DIR
elif mkdir -p /opt/sip-relay 2>/dev/null && [ -w /opt/sip-relay ]; then
    INSTALL_DIR=/opt/sip-relay
else
    INSTALL_DIR=$HOME/.sip-relay
fi
mkdir -p "$INSTALL_DIR"
echo "Install directory: $INSTALL_DIR"

# --- Download helpers ---------------------------------------------------------
download() {
    # OpenWrt wget can fail (exit 4) on IPv6/DNS; force IPv4 and fall back.
    if command -v curl >/dev/null 2>&1; then
        curl -4 -fsSL --retry 3 -o "$2" "$1" && [ -s "$2" ] && return 0
        curl -fsSL --retry 3 -o "$2" "$1" && [ -s "$2" ] && return 0
    fi
    if command -v wget >/dev/null 2>&1; then
        wget -4 -q -O "$2" "$1" && [ -s "$2" ] && return 0
        wget -q -O "$2" "$1" && [ -s "$2" ] && return 0
    fi
    echo "error: download failed: $1 (check router internet/DNS, then re-run)" >&2
    return 1
}
command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1 || { echo "error: curl or wget is required" >&2; exit 1; }
command -v tar >/dev/null 2>&1 || { echo "error: tar is required" >&2; exit 1; }

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/sip-relay.XXXXXX" 2>/dev/null || echo "${TMPDIR:-/tmp}/sip-relay.$$")
mkdir -p "$TMP_DIR"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

FRP_ASSET="frp_${FRP_VERSION}_${OS}_${FRP_ARCH}.tar.gz"
echo "Downloading $FRP_ASSET ..."
download "$FRP_BASE/$FRP_ASSET" "$TMP_DIR/$FRP_ASSET" || download "$HEROKU_MIRROR/$FRP_ASSET" "$TMP_DIR/$FRP_ASSET" || download "$FRP_UPSTREAM/$FRP_ASSET" "$TMP_DIR/$FRP_ASSET" || exit 1
mkdir -p "$TMP_DIR/frp"
tar -xzf "$TMP_DIR/$FRP_ASSET" -C "$TMP_DIR/frp"
FRPC_SRC=$(find "$TMP_DIR/frp" -type f -name frpc | head -n 1)
[ -n "$FRPC_SRC" ] && [ -s "$FRPC_SRC" ] || { echo "error: frpc not found in $FRP_ASSET" >&2; exit 1; }

FORWARDER_ASSET="sip-forwarder-${OS}-${ARCH}"
echo "Downloading $FORWARDER_ASSET ..."
download "$FORWARDER_BASE/$FORWARDER_ASSET" "$TMP_DIR/$FORWARDER_ASSET" || download "$HEROKU_MIRROR/$FORWARDER_ASSET" "$TMP_DIR/$FORWARDER_ASSET" || exit 1
[ -s "$TMP_DIR/$FORWARDER_ASSET" ] || { echo "error: downloaded forwarder is empty" >&2; exit 1; }

# --- Stop any previous copy before replacing binaries -------------------------
stop_existing() {
    if command -v pkill >/dev/null 2>&1; then
        pkill -f "$INSTALL_DIR/frpc" 2>/dev/null || true
        pkill -f "$INSTALL_DIR/sip-forwarder" 2>/dev/null || true
        pkill -f "$INSTALL_DIR/run.sh" 2>/dev/null || true
    fi
}
# Service managers below also restart their unit; this covers leftovers
# from a previous fallback (nohup) install.
stop_existing
sleep 1

install_file() {
    # install_file SOURCE DEST MODE -- replace via a temp name in the same dir
    cp "$1" "$2.new"
    chmod "$3" "$2.new"
    mv -f "$2.new" "$2"
}
install_file "$FRPC_SRC" "$INSTALL_DIR/frpc" 755
install_file "$TMP_DIR/$FORWARDER_ASSET" "$INSTALL_DIR/sip-forwarder" 755

# --- Configuration --------------------------------------------------------------
# Escape the token for a TOML basic string.
TOML_TOKEN=$(printf '%s' "$FRP_TOKEN" | sed 's/\\/\\\\/g; s/"/\\"/g')
cat > "$INSTALL_DIR/frpc.toml.new" <<EOF
serverAddr = "$SERVER_IP"
serverPort = 7530
auth.method = "token"
auth.token = "$TOML_TOKEN"

[[proxies]]
name = "sip-trunk"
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
chmod 600 "$INSTALL_DIR/frpc.toml.new"
mv -f "$INSTALL_DIR/frpc.toml.new" "$INSTALL_DIR/frpc.toml"

cat > "$INSTALL_DIR/provider.env.new" <<EOF
PROVIDER_HOST=$PROVIDER_HOST
PROVIDER_IP=$PROVIDER_IP
PROVIDER_API_BASE=$PROVIDER_API_BASE
SERVER_IP=$SERVER_IP
EOF
chmod 600 "$INSTALL_DIR/provider.env.new"
mv -f "$INSTALL_DIR/provider.env.new" "$INSTALL_DIR/provider.env"

# Wrapper: runs the forwarder and frpc together; if either exits, both
# stop so the service manager restarts the pair cleanly.
cat > "$INSTALL_DIR/run.sh.new" <<'EOF'
#!/bin/sh
set -u
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if [ -f "$DIR/provider.env" ]; then
    set -a
    # shellcheck disable=SC1091
    . "$DIR/provider.env"
    set +a
fi
"$DIR/sip-forwarder" &
FORWARDER_PID=$!
"$DIR/frpc" -c "$DIR/frpc.toml" &
FRPC_PID=$!
trap 'kill "$FORWARDER_PID" "$FRPC_PID" 2>/dev/null; exit 0' INT TERM
while kill -0 "$FORWARDER_PID" 2>/dev/null && kill -0 "$FRPC_PID" 2>/dev/null; do
    sleep 2
done
kill "$FORWARDER_PID" "$FRPC_PID" 2>/dev/null || true
wait "$FORWARDER_PID" 2>/dev/null || true
wait "$FRPC_PID" 2>/dev/null || true
exit 1
EOF
chmod 755 "$INSTALL_DIR/run.sh.new"
mv -f "$INSTALL_DIR/run.sh.new" "$INSTALL_DIR/run.sh"

LOG_FILE="$INSTALL_DIR/sip-relay.log"
SERVICE_KIND=""

# --- Service: OpenWrt procd ------------------------------------------------------
install_procd() {
    [ -w /etc/init.d ] || return 1
    cat > /etc/init.d/sip-relay <<EOF
#!/bin/sh /etc/rc.common
START=99
STOP=10
USE_PROCD=1

start_service() {
    procd_open_instance
    procd_set_param command $INSTALL_DIR/run.sh
    procd_set_param respawn 3600 5 0
    procd_set_param stdout 1
    procd_set_param stderr 1
    procd_close_instance
}
EOF
    chmod 755 /etc/init.d/sip-relay
    /etc/init.d/sip-relay enable >/dev/null 2>&1 || true
    /etc/init.d/sip-relay restart >/dev/null 2>&1 || /etc/init.d/sip-relay start
}

# --- Service: systemd (system unit as root, user unit otherwise) -----------------
install_systemd() {
    command -v systemctl >/dev/null 2>&1 || return 1
    [ -d /run/systemd/system ] || return 1
    if [ "$(id -u)" = "0" ] && [ -w /etc/systemd/system ]; then
        UNIT_DIR=/etc/systemd/system
        SYSTEMCTL="systemctl"
        WANTED_BY=multi-user.target
    else
        UNIT_DIR=$HOME/.config/systemd/user
        SYSTEMCTL="systemctl --user"
        WANTED_BY=default.target
    fi
    mkdir -p "$UNIT_DIR" || return 1
    cat > "$UNIT_DIR/sip-relay.service" <<EOF
[Unit]
Description=SIP relay (frpc + forwarder)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$INSTALL_DIR/run.sh
Restart=always
RestartSec=5

[Install]
WantedBy=$WANTED_BY
EOF
    # shellcheck disable=SC2086
    $SYSTEMCTL daemon-reload >/dev/null 2>&1 || return 1
    # shellcheck disable=SC2086
    $SYSTEMCTL enable sip-relay.service >/dev/null 2>&1 || return 1
    # shellcheck disable=SC2086
    $SYSTEMCTL restart sip-relay.service || return 1
    if [ "$SYSTEMCTL" = "systemctl --user" ] && command -v loginctl >/dev/null 2>&1; then
        # Keep the user service running after logout where permitted.
        loginctl enable-linger "$(id -un)" >/dev/null 2>&1 || \
            echo "note: could not enable linger; the service may stop at logout"
    fi
    SYSTEMD_CMD=$SYSTEMCTL
}

# --- Service: macOS launchd --------------------------------------------------------
install_launchd() {
    command -v launchctl >/dev/null 2>&1 || return 1
    AGENT_DIR=$HOME/Library/LaunchAgents
    mkdir -p "$AGENT_DIR" || return 1
    PLIST=$AGENT_DIR/com.sip-relay.agent.plist
    cat > "$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.sip-relay.agent</string>
    <key>ProgramArguments</key>
    <array>
        <string>/bin/sh</string>
        <string>$INSTALL_DIR/run.sh</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>$LOG_FILE</string>
    <key>StandardErrorPath</key>
    <string>$LOG_FILE</string>
</dict>
</plist>
EOF
    UID_NUM=$(id -u)
    launchctl bootout "gui/$UID_NUM/com.sip-relay.agent" >/dev/null 2>&1 || true
    if launchctl bootstrap "gui/$UID_NUM" "$PLIST" >/dev/null 2>&1; then
        launchctl kickstart -k "gui/$UID_NUM/com.sip-relay.agent" >/dev/null 2>&1 || true
    else
        # Older macOS fallback.
        launchctl unload "$PLIST" >/dev/null 2>&1 || true
        launchctl load -w "$PLIST" || return 1
    fi
}

# --- Fallback: nohup now + cron @reboot ---------------------------------------------
install_fallback() {
    nohup "$INSTALL_DIR/run.sh" >> "$LOG_FILE" 2>&1 &
    echo $! > "$INSTALL_DIR/sip-relay.pid"
    if command -v crontab >/dev/null 2>&1; then
        CRON_TMP=$TMP_DIR/crontab.new
        { crontab -l 2>/dev/null | grep -v '# sip-relay$' || true; } > "$CRON_TMP"
        echo "@reboot $INSTALL_DIR/run.sh >> $LOG_FILE 2>&1 # sip-relay" >> "$CRON_TMP"
        if crontab "$CRON_TMP" 2>/dev/null; then
            echo "Added cron @reboot entry."
        else
            echo "note: could not update crontab; start $INSTALL_DIR/run.sh manually after reboot"
        fi
    else
        echo "note: no crontab found; start $INSTALL_DIR/run.sh manually after reboot"
    fi
}

# Clear the file log so the self-check below cannot match a previous run.
: > "$LOG_FILE" 2>/dev/null || true

SYSTEMD_CMD=""
if [ -f /etc/rc.common ]; then
    if install_procd; then SERVICE_KIND=procd; fi
fi
if [ -z "$SERVICE_KIND" ] && [ "$OS" = "darwin" ]; then
    if install_launchd; then SERVICE_KIND=launchd; fi
fi
if [ -z "$SERVICE_KIND" ] && [ "$OS" = "linux" ]; then
    if install_systemd; then SERVICE_KIND=systemd; fi
fi
if [ -z "$SERVICE_KIND" ]; then
    install_fallback
    SERVICE_KIND=fallback
fi

# --- Self-check: frpc must actually log in and register both proxies ---------------------
# A running process alone does not prove the relay connected (for example, an
# frp version mismatch leaves frpc running but never logged in).
relay_log() {
    case "$SERVICE_KIND" in
        procd)
            if command -v logread >/dev/null 2>&1; then logread 2>/dev/null | tail -n 200; fi
            ;;
        systemd)
            # shellcheck disable=SC2086
            journalctl ${SYSTEMD_CMD#systemctl} -u sip-relay --since "-2 min" --no-pager 2>/dev/null | tail -n 200
            ;;
        *)
            if [ -f "$LOG_FILE" ]; then tail -n 200 "$LOG_FILE" 2>/dev/null; fi
            ;;
    esac
}
RELAY_CONNECTED=0
ATTEMPT=0
while [ "$ATTEMPT" -lt 8 ]; do
    FRPC_LOG=$(relay_log || true)
    case "$FRPC_LOG" in
        *"login to server success"*)
            case "$FRPC_LOG" in
                *"proxy added"*) RELAY_CONNECTED=1; break ;;
            esac
            ;;
    esac
    ATTEMPT=$((ATTEMPT + 1))
    sleep 2
done

# --- Report ---------------------------------------------------------------------------
echo ""
echo "SIP relay installed."
echo "  Directory : $INSTALL_DIR"
echo "  Server    : $SERVER_IP:7530 (udp trunk 15060 -> 22651, balance.local -> 127.0.0.1:18080)"
echo "  Provider  : $PROVIDER_HOST"
echo "  Service   : $SERVICE_KIND"
if [ "$RELAY_CONNECTED" = "1" ]; then
    echo "  Relay     : Connected (frpc login and proxy registration confirmed)"
else
    echo "  Relay     : NOT connected - frpc did not confirm login/proxy registration." >&2
    echo "              Check that the server is reachable on port 7530 and the token is correct." >&2
    echo "              Last relay log lines:" >&2
    relay_log 2>/dev/null | tail -n 20 | sed 's/^/    /' >&2 || true
fi
case "$SERVICE_KIND" in
    procd)
        echo "  Status    : /etc/init.d/sip-relay status"
        echo "  Stop      : /etc/init.d/sip-relay stop"
        echo "  Logs      : logread | grep -i sip-relay"
        ;;
    systemd)
        echo "  Status    : $SYSTEMD_CMD status sip-relay"
        echo "  Stop      : $SYSTEMD_CMD stop sip-relay"
        echo "  Logs      : journalctl ${SYSTEMD_CMD#systemctl} -u sip-relay -f"
        ;;
    launchd)
        echo "  Status    : launchctl print gui/$(id -u)/com.sip-relay.agent"
        echo "  Stop      : launchctl bootout gui/$(id -u)/com.sip-relay.agent"
        echo "  Logs      : tail -f $LOG_FILE"
        ;;
    fallback)
        echo "  Status    : ps | grep -E 'frpc|sip-forwarder' | grep -v grep"
        echo "  Stop      : kill \$(cat $INSTALL_DIR/sip-relay.pid)"
        echo "  Logs      : tail -f $LOG_FILE"
        ;;
esac
