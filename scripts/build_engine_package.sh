#!/bin/sh
# Rebuild router packages after engine/panel changes.
#  panel/engine/sip-engine.tgz  — engine only (panel on Heroku, sync mode)
#  panel/engine/sip-router.tgz  — all-in-one (panel + engine on router)
set -e
cd "$(dirname "$0")/.."
mkdir -p panel/engine config
[ -f config/users.json ] || echo '{"realm": "sip-gateway", "users": {}}' > config/users.json
[ -f config/trunks.json ] || echo '{"trunks": []}' > config/trunks.json
tar --exclude='__pycache__' -czf panel/engine/sip-engine.tgz \
  sipcore/__init__.py sipcore/callback_server.py sipcore/sip_message.py \
  sipcore/rtp.py sipcore/config_sync.py server.py sounds \
  config/users.json config/trunks.json
tar --exclude='__pycache__' --exclude='panel/engine' --exclude='panel/sip_store.json' \
  -czf panel/engine/sip-router.tgz \
  sipcore/__init__.py sipcore/callback_server.py sipcore/sip_message.py \
  sipcore/rtp.py sipcore/config_sync.py server.py sounds \
  config/users.json config/trunks.json \
  panel/app.py panel/static-next panel/templates
ls -lh panel/engine/sip-engine.tgz panel/engine/sip-router.tgz
