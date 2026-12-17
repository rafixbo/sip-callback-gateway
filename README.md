# SIP Callback Gateway

A self-hosted SIP callback + gateway system in Go: call the trunk number, it rejects without answering, calls you back, a voice prompt asks for a number, and `#` bridges the call. Gateway users created in the admin panel relay their calls out through your trunk number, so their own username never shows as caller ID.

Built and battle-tested on a real deployment (router, then a small VPS with a relay), then cleaned up and open-sourced. No Asterisk, no heavy PBX — one small Go engine, one admin panel.

## Features

- **Auto-callback**: inbound call is rejected unanswered, the system calls back, plays a voice prompt (sample prompts included in `sounds/`, replace with your own TTS), collects DTMF digits, bridges on `#`.
- **Gateway relay**: panel-created username/password users register from any SIP softphone; outbound calls relay through the trunk with the trunk number as caller ID.
- **Trunk pool**: multiple trunks, per-trunk max concurrent calls, least-loaded free trunk wins, `503` when all busy, slot freed on hangup.
- **Dedicated / shared assignment**: assign a trunk to one user or a group (outbound usable only by them, optional shared-pool fallback), or leave it in the shared pool. Callback flow never uses dedicated trunks.
- **Dedicated inbound ring**: a call to a dedicated trunk rings all enabled, registered, non-busy assigned members at once; first answer bridges, others cancel; all offline/busy/rejecting = busy, no callback fallback.
- **Limits**: per-user minute limit with auto-cutoff, per-user max simultaneous calls, per-call max duration, blocked/allowed destination prefixes (blocked wins), free-rate destinations deduct zero minutes.
- **Watchdog**: 1-second checks kill orphaned calls (silence, mid-call re-register from a new address, limit/duration exceeded) with BYE to both sides, so a lost hangup cannot keep billing.
- **NAT/CGNAT handling**: private/CGNAT (100.64–100.127) voice addresses are rewritten to the public signalling IP with a NAT punch burst; symmetric RTP latching.
- **Admin panel**: Next.js + TypeScript + Material 3 console (dashboard, trunks, gateway users, live calls, call history, numbers/DIDs, routing, analytics, settings; dark/light). A lightweight built-in panel is also embedded in the engine.
- **Security**: gateway passwords stored only as HA1 hashes, auth lockout (10 fails / 5 min per IP for SIP, panel login lockout), SIP flood drop, digest-auth BYE resend, consistent dialog tags.
- **Relay/forwarder**: optional UDP forwarder so signalling and media can exit through a relay host when your trunk provider requires a specific egress IP.
- **Restricted-host friendly**: shared-socket RTP demux and reserved-port pool modes for hosts with a tiny port budget.

## Architecture

```text
Caller ──INVITE──▶ ┌──────────────┐ ──reject──▶ Caller
                   │  Go engine   │ ──callback + voice prompt + DTMF──▶ Caller
Gateway user ─────▶│  (UDP 5060)  │ ──bridge──▶ Destination via trunk
                   │  RTP relay   │
Admin ──HTTPS─────▶│  Panel API   │
                   └──────┬───────┘
                          │ REGISTER / INVITE (UDP)
                   SIP trunk provider
```

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/INSTALL.md](docs/INSTALL.md).

## Quick start

```bash
cp config.example.env .env   # fill in your trunk + admin values, never commit .env
cd engine-go
go build -o sip-engine .
set -a; source ../.env; set +a
./sip-engine
```

Gateway users then register in any SIP softphone with the server domain/IP, UDP, port 5060 (or your `LOCAL_PORT`), and the username/password you created in the panel.

## Configuration

All configuration is via environment variables — see [config.example.env](config.example.env). Trunk credentials, admin password, and tokens live only in your environment/panel data, never in this repo.

## Tests

```bash
cd engine-go && go test ./...
```

## Security

Read [docs/SECURITY.md](docs/SECURITY.md) before exposing this to the internet. Short version: strong admin password, firewall UDP 5060 + RTP range to where you need it, rotate trunk credentials if they were ever shared, and never commit `.env` or panel data files.

## Honest limits

- UDP only (many trunk providers refuse TCP 5060); no TLS/SRTP yet.
- Voice quality depends on your network path; a relay adds latency.
- The embedded panel placeholder must be replaced with the built `panel-next` static export for the full Material 3 console (see INSTALL).
- You are responsible for your trunk provider's terms, balance, and local telecom rules.

## License

MIT — see [LICENSE](LICENSE).
