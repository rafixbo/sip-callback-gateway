# Architecture

- `engine-go/` — the SIP engine (Go, UDP): trunk registration, callback flow
  (reject, call back, voice prompt, DTMF collect, bridge), gateway registrar
  and outbound relay, dedicated/shared trunk assignment, dedicated inbound
  ring groups, minute/per-call limits, 1-second orphan-call watchdog, RTP
  relay with NAT/CGNAT rewriting and symmetric latching, panel API, and an
  embedded lightweight admin panel.
- `panel-next/` — Next.js + TypeScript + Material 3 admin console. Build it
  and copy the static export into `engine-go/paneldist/` to embed it.
- `forwarder/` — optional UDP forwarder: signalling and media exit through a
  relay host when a trunk provider requires a specific egress IP.
- `relay/` — optional UDP relay helper.
- `sounds/` — sample callback voice prompts (WAV). Replace with your own TTS
  recordings in any language.

Dialog handling notes: BYE challenged with 401 is resent with digest auth;
dialog tags stay consistent across INVITE/ACK/BYE/CANCEL; a ringing leg is
cancelled on peer hangup/timeout; dead RTP sessions are reaped by watchdog.
