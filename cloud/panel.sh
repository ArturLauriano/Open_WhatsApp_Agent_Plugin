#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
exec bash cloud/with-gateway.sh bash cloud/run.sh panel-browser
