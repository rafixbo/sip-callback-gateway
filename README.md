# SIP Callback Gateway

A production-grade SIP/VoIP gateway with a web admin panel, written in Go.
Gateway users register with any SIP client (for example PortSIP) and place
calls through SIP trunks. A small relay on a router or SBC in the trunk
provider's country carries the trunk signalling, media, and balance-API
traffic, so the provider only ever sees that local IP address.

## Features

- **SIP gateway** — digest-authenticated registrar, outbound calls through a
  trunk pool, dedicated or shared trunks, inbound ring groups for dedicated
  numbers, caller ID set to the trunk number.
- **Per-user controls** — minute limits with usage tracking, per-call duration
  caps, concurrent-call limits, blocked/allowed number prefixes, optional
  fallback from a dedicated trunk to the shared pool.
- **Free numbers** — destinations rated at zero (for example 096 IPTSP
  numbers and short codes) never deduct user minutes.
- **Balance IVR** — dial `000` for a DTMF menu that speaks the trunk balance,
  remaining minutes, trunk status, and last-call duration in Bangla and
  English, with amounts spoken as numbers.
- **Admin panel** — Next.js + TypeScript + Material Design 3, embedded in the
  engine binary. Dashboard, trunks with profile pages, numbers, gateway
  users, live calls, call history (CDR), routing, analytics, logs, and
  settings. Mobile card layout with bottom navigation.
- **Relay safety** — if the router/SBC goes offline, REGISTER attempts stop
  completely, users receive **503 Service Unavailable**, and the panel shows
  **Relay offline**. A credential-free OPTIONS probe detects recovery.
- **No database** — configuration is stored in JSON files with `600`
  permissions.

## Architecture

```text
SIP client (PortSIP) --UDP 5060--> Engine + Panel (server, any country)
                                      |  frp tunnel (TCP 7530)
                                      v
                                Router / SBC (trunk country, local IP)
                                      |  SIP + RTP + balance API
                                      v
                                Trunk provider (for example SIP provider)
```

- The **server** runs the Go engine: SIP registrar/gateway, IVR, balance
  cache, and the embedded admin panel.
- The **router/SBC** runs only two small clients: `frpc` (tunnel) and
  `sip-forwarder` (SIP/RTP relay and balance-API proxy). It carries minimal
  load.
- Trunk signalling and media always egress from the router's local IP. The
  server IP is never exposed to the trunk provider.

## Quick start — one install paste, then everything in the GUI

On a Linux (amd64/arm64) or FreeBSD server:

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh
```

The installer clones this repository, builds the engine with the panel
embedded, downloads `frps`, generates the admin password and frp token,
detects the server IP, starts the services, and prints:

- the panel URL, username `admin`, and the generated password;
- a ready-to-paste router/SBC install command containing the server IP and
  token.

Re-running the installer is safe: configuration, password, and token are
kept and only the binary is updated. It is also the update command.

For production, put HTTPS in front of the panel (a reverse proxy, or a CDN
origin rule to port 7530). SIP users enter your domain or IP, UDP transport,
and no port (5060 is the default).

## Router / SBC install

On an OpenWrt/ImmortalWrt router (arm64) or any small SBC located in the
trunk provider's country, paste the command printed by the server installer
(it is also shown, ready to copy, in the panel under
**Settings → Add router / SBC**):

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN
```

This installs `frpc` and `sip-forwarder` as supervised services with
automatic restart and reconnection.

## Panel setup (GUI only — no command line)

After the single install paste, open the panel and follow the **Setup wizard** on the Dashboard: admin account, add router/SBC command copy, add trunk, add user. No further CLI steps are needed.

1. **Trunks → Add trunk** — name, host (for example `provider.example.com`), SIP
   username/password, and maximum concurrent calls. The status becomes
   **Registered** once the relay is connected.
2. **Trunk → API** — enter the provider portal username/password to enable
   balance checks. Balance requests are fetched only through the router IP;
   the panel displays the exact **Balance check IP**.
3. **Gateway users → Add user** — username/password for the SIP client,
   minute limit, assigned trunk (dedicated) or shared pool, fallback,
   per-call cap, and blocked/allowed prefixes.
4. **Dedicated trunks** — inbound calls to a dedicated number ring the
   assigned users simultaneously; the first to answer is connected.
5. **Trunk profile** — select any trunk to see status, channels, balance,
   paid minutes, call counts, and recent calls in one place.

## IVR dial codes

All IVR calls are free and deduct no minutes.

| Code  | Action |
|-------|--------|
| `000` | Menu — 1: balance, 2: remaining minutes, 3: trunk status, 4: last call, 0: repeat menu, #: exit |
| `001` | Remaining minutes |
| `002` | Trunk number and registration status |
| `003` | Last call duration |

Announcements play in Bangla and English, amounts are spoken as numbers
(for example, "one hundred twenty-five taka fifty poisha"), each
announcement is repeated twice, and the call then ends automatically. The
menu code can be changed in **Settings**. DTMF is accepted via RFC 2833,
SIP INFO, and in-band tones.

## Balance

Each trunk can store provider portal API credentials in the panel. The
engine logs in through the router relay only, caches the balance, refreshes
it in the background every five minutes, and answers IVR balance requests
instantly from cache. The panel shows the cached balance, the last checked
time, a **Check balance** button, and the exact egress IP used for the
check. Portal passwords and tokens are never logged or returned by the API.

## Configuration

| Port      | Where  | Purpose |
|-----------|--------|---------|
| UDP 5060  | Server | SIP for gateway users (shared RTP) |
| TCP 7530  | Server | Panel HTTP and frp tunnel (multiplexed) |
| UDP 22651 | Server | Trunk proxy through the tunnel |
| UDP 15060 | Router | Forwarder SIP/RTP relay |
| TCP 18080 | Router | Balance-API proxy (localhost only) |

Runtime configuration lives in `engine.env` and `config/*.json` in the
install directory (mode `600`). Key settings include the admin credentials,
frp token, trunk list, gateway users, IVR balance code, and per-user
limits. Most settings are managed from the panel; the admin username and
password can be changed under **Settings → Admin account**.

## Security

- Panel: username + password with salted, iterated hashing; login lockout
  (5 failures = 10 minutes); HttpOnly, SameSite-Strict session cookie;
  CSRF header required on mutations; security headers; log redaction;
  `no-store` API responses; passwords are never returned by any API.
- SIP: digest authentication, per-IP flood limiting, authentication
  lockout, minute limits, and a call watchdog that ends silent or
  over-limit calls and always sends BYE to the trunk.
- Secrets exist only in `engine.env` and `config/*.json`. Never commit or
  share them, and rotate any password that has been pasted into chat.

## Backup and update

Back up the install directory's `config/` folder together with
`engine.env`. To restore, run the server installer on the new machine, copy
those files back, and restart — trunks, users, CDR, registrations, and
admin credentials are restored.

Update the server and router by re-running their install commands:

```sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.sh | sh
wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- SERVER_IP FRP_TOKEN
```

Do not restart the engine during a live call.

## License

No license has been granted yet. All rights are reserved by the author;
contact the repository owner before reusing this code.


For a quick tunnel test of the panel: `cloudflared tunnel --url http://localhost:8080`
