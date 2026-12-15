#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
: "${WDM_STATE:?Set WDM_STATE to the installed private state directory}"
[[ $# -gt 0 ]] || { echo 'Expected a local command to run with the gateway.' >&2; exit 2; }

exec 9>"$WDM_STATE/whatsapp-connection.lock"
flock -w 200 -E 75 9

gateway_pid=
cleanup() {
  if [[ -n $gateway_pid ]]; then
    kill "$gateway_pid" 2>/dev/null || true
    wait "$gateway_pid" 2>/dev/null || true
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if ! bash cloud/run.sh cli health >/dev/null 2>&1; then
  bash cloud/run.sh gateway >>"$WDM_STATE/logs/gateway-batch.log" 2>&1 &
  gateway_pid=$!
  for ((i = 0; i < 20; i++)); do
    if bash cloud/run.sh cli health >/dev/null 2>&1; then
      break
    fi
    if ! kill -0 "$gateway_pid" 2>/dev/null; then
      break
    fi
    sleep 0.25
  done
  bash cloud/run.sh cli health >/dev/null || { echo 'Local gateway is unavailable.' >&2; exit 1; }
fi
"$@"
