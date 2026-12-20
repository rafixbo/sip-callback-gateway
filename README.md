# SIP Callback Gateway

A self-hosted SIP callback and gateway system with a web admin panel. It lets
gateway users place calls through SIP trunks, gives dedicated numbers an
inbound ring group, and offers a free in-call IVR for balance and usage.

## Main concept: callback

```text
You call the SIP number
        |
        v
System rejects the call (486 Busy Here) - not answered, no charge
        |
        v
System calls you back through the trunk
        |
        v
Bangla voice IVR: "Enter the number, then press #"
        |
        v
You type the destination number + #
        |
        v
System calls that number and bridges both legs - you talk
```

Shared-pool numbers use this callback flow. A number assigned to specific
users instead rings those users directly (dedicated inbound, below).

## Features

- **Callback flow** - reject with 486 (no answer, no charge), call back,
  Bangla IVR collects the destination number terminated by `#`, then the
  system dials it and bridges the two legs.
- **Gateway users** - SIP accounts (username/password) for softphones such as
  PortSIP or Groundwire. Users register to the server and dial out through
  the trunks; the caller ID shown is the trunk number.
- **Trunks and assignment** - add multiple SIP trunks with a per-trunk
  concurrent-call limit. A trunk can be shared by everyone or assigned to
  specific users only (dedicated), with optional fallback to the shared pool.
- **Dedicated inbound ring** - when someone calls an assigned number, all
  assigned, registered users ring at the same time; the first to answer is
  bridged to the caller and the others stop ringing.
- **Minute limits** - per-user minute allowance and concurrent-call limit.
  Paid calls are metered by the second and cut automatically at the limit.
  Free destinations (for example the provider's own number range and short
  codes) never consume minutes and are never cut.
- **IVR service codes** - dialing these from a gateway account is answered
  locally by the system, free of charge, with Bangla + English speech:
  - `000` - menu: 1 balance, 2 remaining minutes, 3 trunk status,
    4 last call, 0 repeat, `#` exit (DTMF)
  - `001` - remaining minutes
  - `002` - your trunk number and registration status
  - `003` - last call details
  Amounts are spoken as numbers (for example "one hundred twenty-five taka"),
  each announcement plays twice, then the call ends automatically.
- **Provider balance** - optional per-trunk provider portal credentials let
  the panel and the `000` IVR report the real account balance. Balance
  requests leave through the router relay, so the provider only ever sees
  the router's public IP; the panel shows exactly which IP was used.
- **Router / SBC relay** - many SIP providers only accept signalling and
  media from an IP address inside their country. The engine and panel run on
  any server anywhere; a small relay client on a router, Raspberry Pi, or PC
  inside that country carries the trunk leg, so the provider sees only the
  local public IP. If the relay goes offline, registration attempts stop
  completely, callers get 503 Service Unavailable, and the panel shows
  "Relay offline" until it returns and re-registers automatically.
- **Web admin panel (GUI)** - everything after installation is done in the
  browser: setup wizard, dashboard, trunks, users, live calls, call history
  (CDR), analytics, logs, and settings. Mobile-friendly with bottom
  navigation. Username/password login, login lockout, and security headers.
- **Call quality and safety** - symmetric RTP for NAT/CGNAT and foreign IPs,
  DTMF by RFC 2833, SIP INFO, and in-band tones, hangup from either side,
  silence watchdog, and full call logging.

## Architecture

```text
Softphone (gateway user)
        |  SIP / RTP (UDP 5060)
        v
Server: engine + admin panel  ----  frp tunnel  ----  Router / SBC / PC relay
        |                                                    |
        | panel GUI (HTTPS)                                  | local public IP
        v                                                    v
   Your browser                                      SIP provider trunk
```

- **Server** - one Go binary: SIP engine, IVR, and the embedded admin panel.
- **Relay client** - frpc plus a small UDP forwarder on the router/PC. It
  rewrites signalling and media so the provider sees the local IP only, and
  proxies the provider balance API.
- **Panel** - served by the engine; put HTTPS (reverse proxy or tunnel) in
  front for production.

## Installation

### 1. Server (one command)

On any Linux or FreeBSD server:

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh
```

Windows server (PowerShell, no WSL, no administrator rights):

```powershell
irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.ps1 -OutFile $env:TEMP\install-server.ps1; & $env:TEMP\install-server.ps1
```

The installer clones this repository, builds the engine with the GUI panel
embedded, generates the admin password and relay token, starts the services,
and prints the panel URL, credentials, and the ready-to-copy relay command.
Re-running the same command updates the system and keeps all configuration.

### 2. Everything else in the GUI

Open the panel URL and log in. The setup wizard walks you through:

1. **Add a router / SBC / PC** - copy one command from the panel
   (Settings -> Add router / SBC / PC) and run it on the device in the
   trunk country:
   - OpenWrt, Linux, macOS, Raspberry Pi:
     `wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN`
   - Windows PC (PowerShell, no admin rights needed):
     `irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.ps1 -OutFile $env:TEMP\frpc-install.ps1; & $env:TEMP\frpc-install.ps1 -Server SERVER_IP -Token FRP_TOKEN`
2. **Add a SIP trunk** - trunk number, provider host, username, password,
   concurrent-call limit, and optional assignment to specific users.
3. **Add gateway users** - username, password, minute limit, assignment.
4. **Test** - register a softphone with a gateway account and dial `000`.

The relay installer supports OpenWrt (procd), generic Linux (systemd or
nohup + cron), macOS (launchd), Raspberry Pi and other SBCs (arm64/arm7),
Windows PCs (scheduled task, per-user install), and non-root installs
(falls back to `~/.sip-relay` when `/opt` is not writable).

## Ports

| Port | Protocol | Purpose |
| --- | --- | --- |
| 5060 | UDP | SIP signalling and shared RTP media (gateway users) |
| 7530 | TCP | Relay tunnel control and panel vhost |
| 8080 | TCP | Admin panel (direct; put HTTPS in front) |
| 22651 | UDP | Trunk leg from the relay (server side) |
| 15060 | UDP | Trunk leg on the relay device |
| 18080 | TCP | Provider balance API proxy on the relay device (localhost) |

## Security

- Admin login with lockout, hashed credentials, HttpOnly session cookie,
  CSRF header on mutations, CSP and related security headers.
- Gateway registration and call authentication with per-IP lockout.
- Configuration files are stored with mode 600; secrets are never shown in
  the panel or logs (log lines are redacted).
- Keep the relay token and trunk passwords private; rotate them if exposed.

## Backup and update

Back up the server's `config/` directory and `engine.env`. To update, re-run
the server install command; to update a relay device, re-run its install
command. Configuration and secrets are preserved.

## License

All rights reserved.
