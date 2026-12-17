# Install

Requirements: Go 1.23+, a SIP trunk account (UDP), a host with inbound UDP
5060 and an RTP port range reachable, or a relay host if your provider
requires a specific egress IP.

1. Copy `config.example.env` to `.env` and fill in trunk host/user/password,
   admin password, and a random engine token. Never commit `.env`.
2. Optional full panel: `cd panel-next && npm install && npm run build`,
   then copy the static export into `engine-go/paneldist/`.
3. Build and run:
   `cd engine-go && go build -o sip-engine . && set -a; source ../.env; set +a; ./sip-engine`
4. Open the panel, add trunks and gateway users, set per-trunk max calls and
   per-user limits.
5. Gateway users register in any SIP softphone: server = your domain/IP,
   transport UDP, port 5060 (or LOCAL_PORT), username/password from panel.

Firewall: allow UDP 5060 and your RTP range. If the trunk provider only
accepts signalling/media from one egress IP, run `forwarder/` on a host with
that IP and point TRUNK_PROXY / TRUNK_MEDIA_PROXY at it.
