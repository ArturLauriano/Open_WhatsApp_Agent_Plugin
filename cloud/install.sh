#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
repo="$(pwd -P)"
: "${WDM_STATE:?Set WDM_STATE to an absolute, private persistent directory outside the checkout}"
[[ $WDM_STATE = /* ]] || { echo 'WDM_STATE must be an absolute path.' >&2; exit 2; }
export WDM_STATE="$(realpath -m -- "$WDM_STATE")"
case "$WDM_STATE/" in
  "$repo/"*) echo 'WDM_STATE must be outside the checkout.' >&2; exit 2 ;;
esac
case "$repo/" in
  "${WDM_STATE%/}/"*) echo 'WDM_STATE must not contain the checkout.' >&2; exit 2 ;;
esac
py="${WDM_BOOTSTRAP_PYTHON:-python3}"
go_cmd="${WDM_GO:-go}"
"$py" -c 'import sys, venv; assert sys.version_info >= (3, 11), "Python 3.11+ required"'
go_version="$("$go_cmd" version 2>/dev/null || true)"
[[ $go_version == "go version go"* ]] || { echo 'Install the Go toolchain, or set WDM_GO to its absolute executable path.' >&2; exit 2; }

# Do not overwrite policy, existing secrets, or the linked device.
WDM_PYTHON="$py" bash cloud/run.sh init
# Keep toolchain caches writable on managed Linux hosts with a read-only home.
export GOCACHE="${GOCACHE:-$WDM_STATE/cache/go-build}"
export GOMODCACHE="${GOMODCACHE:-$WDM_STATE/cache/go-mod}"
mkdir -p -- "$GOCACHE" "$GOMODCACHE"
[[ -x "$WDM_STATE/venv/bin/python" ]] || "$py" -m venv "$WDM_STATE/venv"
export WDM_PYTHON="$WDM_STATE/venv/bin/python"
"$WDM_PYTHON" -m pip install -r cloud/requirements.txt
build="$(mktemp -d "$WDM_STATE/app/.build.XXXXXX")"
trap 'rm -f -- "$build/bridge"; rmdir -- "$build"' EXIT
(cd bridge && CGO_ENABLED=0 "$go_cmd" build -trimpath -buildvcs=false -o "$build/bridge" .)
mv -- "$build/bridge" "$WDM_STATE/app/bridge"
bash cloud/run.sh doctor
