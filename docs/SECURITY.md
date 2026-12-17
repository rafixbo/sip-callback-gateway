# Security

- Secrets live only in environment variables and panel data files. This repo
  ships placeholders only; keep `.env` and panel data out of git.
- Use a strong, unique admin password; panel login locks out after repeated
  failures. SIP auth locks out 10 fails / 5 min per IP; gateway passwords
  are stored only as HA1 hashes.
- Firewall UDP 5060 + RTP range as tightly as your users allow. SIP scanners
  will find an open 5060 quickly.
- Rotate trunk credentials immediately if they were ever pasted into chat,
  logs, or a shared file.
- UDP only, no TLS/SRTP yet: do not run this where call confidentiality is a
  hard requirement.
- You are responsible for trunk balance, provider terms, and local telecom
  regulations. A stuck trunk leg can keep billing; the watchdog cuts
  orphaned calls, but monitor your provider portal after hangups.
