#!/usr/bin/env bash
# Starts the simulator the way this lab runs it, from anywhere.
# Extra flags are passed on, e.g.: local/start.sh -unanswered-stdout
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./cmd/vcsimulator \
  -scenario local/lab.yaml \
  -data ./data \
  -tls-names mercury \
  -appliance-dns-servers 192.168.0.2 \
  "$@"
