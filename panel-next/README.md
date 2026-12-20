# SIP Callback Panel — Next.js + TypeScript + Material 3 (soft)

New UI for the SIP callback panel. Soft Material 3 design, After Class pink
(#D9345E), flat, no gradients. Talks to the Flask JSON API (`/api/*`) on the
same origin — session cookie auth, no extra server.

## Dev

```bash
cd panel-next
npm install
npm run dev   # http://localhost:3000 (API proxy: run Flask on :5000 too)
```

For local dev, add to `next.config.js` a rewrite to `http://localhost:5000`
if you want the dev server to reach the Flask API.

## Build (static export — what the server serves)

```bash
cd panel-next
npm run build        # -> out/
rm -rf ../panel/static-next && cp -r out ../panel/static-next
```

Flask (`panel/app.py`) serves `panel/static-next/` at `/`. The classic Jinja
panel stays at `/classic-ui`. No Node buildpack needed on the server — the built
files are committed in the repo.

## Pages (single-page dashboard)

- Login card (admin password) → `/api/login`
- Egress IP card: IP + country + BD badge → `/api/status`
- Call 2 numbers: A + B → `/api/call-two` (BD gate: egress BD na hole button
  bondho, server-o refuse kore)
- SIP trunk form (provider.example.com) → `/api/save`, Check SIP → `/api/check-sip`
- Callback log → `/api/status` (log field)
