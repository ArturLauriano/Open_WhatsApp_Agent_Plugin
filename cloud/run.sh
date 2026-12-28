#!/usr/bin/env bash
set -euo pipefail
umask 077

cd "$(dirname "$0")/.."
: "${WDM_STATE:?Set WDM_STATE to a private persistent directory outside the source tree}"
if [[ $WDM_STATE != /* ]]; then
  echo 'WDM_STATE must be an absolute path.' >&2
  exit 2
fi

export WDM_ON_DEMAND_ROOT="$WDM_STATE"
export WDM_OUTBOUND_JOURNAL="$WDM_STATE/outbound"
export ALLOWLIST="$WDM_STATE/policy/allowlist.json"
export SESSION_DB="$WDM_STATE/session/whatsapp.db"
export MESSAGES_DB="$WDM_STATE/source/messages.db"
export INDEX_DB="$WDM_STATE/index/transcriptions.db"
export HF_HOME="$WDM_STATE/models"
export BRIDGE_TOKEN_FILE="$WDM_STATE/bridge.token"
export QUERY_TOKEN_FILE="$WDM_STATE/read.token"
export DOT_READ_TOKEN_FILE="$QUERY_TOKEN_FILE"
export BRIDGE_BIND=127.0.0.1:8091 QUERY_BIND=127.0.0.1
unset BRIDGE_URL
export PYTHONDONTWRITEBYTECODE=1
# Keep the symlink path: resolving it can make Python ignore the virtual environment.
if [[ -x "$WDM_STATE/venv/bin/python" ]]; then
  py="${WDM_PYTHON:-$WDM_STATE/venv/bin/python}"
else
  py="${WDM_PYTHON:-python3}"
fi
bridge="$WDM_STATE/app/bridge"

action="${1:-}"
case "$action" in
  init)
    "$py" - <<'PY'
import os, pathlib, secrets
state = pathlib.Path(os.environ["WDM_ON_DEMAND_ROOT"])
state.mkdir(mode=0o700, parents=True, exist_ok=True)
state.chmod(0o700)
for name in ("app", "policy", "session", "source", "index", "models", "logs"):
    (state / name).mkdir(mode=0o700, exist_ok=True)
for name in ("bridge.token", "read.token", "panel.token"):
    try:
        fd = os.open(state / name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    except FileExistsError:
        continue
    with os.fdopen(fd, "w", encoding="ascii") as fh:
        fh.write(secrets.token_hex(32) + "\n")
try:
    fd = os.open(state / "policy" / "allowlist.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
except FileExistsError:
    pass
else:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write("{}\n")
PY
    ;;
  pair-code|pair-code-setup)
    # The phone file is private and supplied only for an explicitly approved pairing.
    : "${WDM_PAIR_PHONE_FILE:?Set the temporary private phone file}"
    exec "$bridge" "$action"
    ;;
  directory)
    exec flock -w 200 -E 75 "$WDM_STATE/whatsapp-connection.lock" "$bridge" directory
    ;;
  panel-browser)
    exec "$py" - <<'PYTHON'
import os
from pathlib import Path
import webbrowser
from monitor.db import secret
token = secret(Path(os.environ["WDM_ON_DEMAND_ROOT"]) / "panel.token")
if not webbrowser.open("http://127.0.0.1:8790/#" + token):
    raise SystemExit("No browser on this host. Use the offline panel with owner approval.")
print("Painel aberto no navegador desta máquina. Mantenha o processo ativo até salvar; Ctrl+C encerra.")
try:
    while True:
        import time
        time.sleep(60)
except KeyboardInterrupt:
    pass
PYTHON
    ;;
  panel-export)
    shift
    exec flock -w 200 -E 75 "$WDM_STATE/whatsapp-connection.lock" "$py" -m monitor.setup_panel export "$@"
    ;;
  panel-apply)
    shift
    exec "$py" -m monitor.setup_panel apply "$@"
    ;;
  doctor)
    test -x "$bridge" || { echo 'Bridge not installed. Run bash cloud/install.sh.' >&2; exit 2; }
    exec "$py" - <<'PY'
import sqlite3
from monitor.db import policy
from monitor.worker import AudioConfigurationError, whisper_model_class
try:
    whisper_model_class()
except AudioConfigurationError as exc:
    raise SystemExit(str(exc)) from None
with sqlite3.connect(":memory:") as db:
    db.execute("CREATE VIRTUAL TABLE local_check USING fts5(body)")
print(f"Local prerequisites OK. Authorized chats: {len(policy())}. WhatsApp not contacted.")
PY
    ;;
  send-approved|verify-recipient|verify-group|recover-history)
    exec flock -w 200 -E 75 "$WDM_STATE/whatsapp-connection.lock" "$bridge" "$action"
    ;;
  send-status)
    exec "$bridge" "$action"
    ;;
  download-attachment)
    shift
    exec flock -w 200 -E 75 "$WDM_STATE/whatsapp-connection.lock" "$bridge" download-attachment "$@"
    ;;
  gateway)
    test -s "$ALLOWLIST" || { echo 'Authorization policy has not been loaded.' >&2; exit 2; }
    exec "$py" -m monitor.api
    ;;
  cli)
    shift
    exec "$py" dot_monitor.py "$@"
    ;;
  *)
    echo "Usage: $0 init | pair-code | pair-code-setup | directory | doctor | panel-export PATH | panel-apply PATH | send-approved | send-status | verify-recipient | verify-group | recover-history | download-attachment CHAT ID | gateway | cli [args ...]" >&2
    exit 2
    ;;
esac
