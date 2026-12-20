#!/bin/bash
# Local dev: panel + SIP core tests (no SIP trunk needed, no Asterisk)
cd "$(dirname "$0")"
python3 scripts/test_sipcore.py
echo ""
echo "Starting panel on http://localhost:5000 (password: ChangeMe123!)"
echo "SIP server start korte (VPS e): python3 server.py"
PORT=5000 ADMIN_PASSWORD=ChangeMe123! python3 panel/app.py
