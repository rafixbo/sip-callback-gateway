# SIP Gateway — Deploy & Integration Guide

Host the whole system yourself with one command on the server, one paste on a
router/SBC in the trunk's country, then manage everything from the web panel.

## Architecture

```
PortSIP user ──UDP 5060──> Engine + Panel (server, any country)
                              │  frp tunnel (TCP 7530)
                              ▼
                        Router / SBC (trunk country, BD IP)
                              │  SIP + RTP + balance API
                              ▼
                        SIP provider (provider.example.com, UDP 5060)
```

- **Server** runs the Go engine (SIP registrar/gateway, IVR, balance cache)
  with the admin panel embedded. No database; JSON config files.
- **Router/SBC** runs only two small clients: `frpc` (tunnel) and
  `sip-forwarder` (SIP/RTP relay + balance-API proxy). The trunk provider
  only ever sees the router's local IP — never the server IP.
- If the router goes offline, REGISTER attempts stop completely, users get
  **503 Service Unavailable**, and the panel shows **Relay offline**.

## 1. Server install (one command)

Linux (amd64/arm64) or FreeBSD:

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh
```

Windows server (PowerShell, no WSL, no administrator rights):

```powershell
irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.ps1 -OutFile $env:TEMP\install-server.ps1; & $env:TEMP\install-server.ps1
```

The script detects OS/arch, downloads the engine binary + IVR sounds,
generates the admin password and frp token, writes `engine.env` (mode 600),
installs a systemd service (or nohup + cron watchdog), and prints:

- Panel URL, username `admin`, generated password
- The router/SBC install command (next step)

Re-running the script is safe: config, password and token are kept, only the
binary is updated. That is also the **update command**.

Put HTTPS in front of the panel for production (reverse proxy or a CDN
origin rule to port 7530). SIP users enter your domain/IP, UDP, no port.

## 2. Router / SBC install (one paste)

On an OpenWrt/ImmortalWrt router (arm64) in the trunk's country:

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN
```

Installs `frpc` + `sip-forwarder` as procd services with respawn and
auto-reconnect. The panel Settings page shows this command ready to copy.

## 3. Panel setup

1. **Trunks → Add trunk**: name, host `provider.example.com`, SIP username/password,
   max concurrent calls. Status turns **Registered** when the relay is up.
2. **Trunk → API button**: SIP provider portal username/password for balance
   checks (fetched only through the router IP; panel shows the exact
   **Balance check IP**).
3. **Gateway users → Add user**: username/password for PortSIP, minute
   limit, assigned trunk (dedicated) or shared pool, fallback, per-call
   cap, blocked/allowed prefixes.
4. Dedicated trunk: inbound calls to that number ring the assigned users.

## IVR dial codes (free, no minutes deducted)

| Code | Action |
|---|---|
| 000 | Menu: 1 balance, 2 remaining minutes, 3 trunk status, 4 last call, 0 repeat, # exit |
| 001 | Remaining minutes |
| 002 | Trunk number + registration status |
| 003 | Last call duration |

Announcements are Bangla + English, amounts spoken as numbers, twice, then
the call auto-cuts. The menu code is editable in Settings.

## Ports

| Port | Where | Purpose |
|---|---|---|
| UDP 5060 | Server | SIP for gateway users (+ shared RTP) |
| TCP 7530 | Server | Panel HTTP + frp tunnel (multiplexed) |
| UDP 22651 | Server | Trunk proxy (via tunnel) |
| UDP 15060 | Router | Forwarder SIP/RTP relay |
| TCP 18080 | Router | Balance-API proxy (localhost only) |

## Security

- Panel: username + password, hashed storage, login lockout (5 fails =
  10 min), HttpOnly SameSite-Strict session cookie, CSRF header on
  mutations, security headers, log redaction, `no-store` API responses.
- SIP: digest auth, per-IP flood limit, auth lockout, minute limits.
- Secrets live only in `engine.env` and `config/*.json` (mode 600).
  Never commit or share them. Rotate any password pasted into chat.

## Backup / restore

Back up the install directory's `config/` folder plus `engine.env`.
Restore = run the install script on the new server, copy those files back,
restart. Trunks, users, CDR, bindings and admin credentials come back.

## Update

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh   # server
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN  # router
```

Do not restart during a live call.


For a quick tunnel test of the panel: `cloudflared tunnel --url http://localhost:8080`
