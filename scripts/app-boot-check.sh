#!/usr/bin/env bash
set -euo pipefail

boot_dir=$(mktemp -d)
go build -o "$boot_dir/server" ./cmd/
"$boot_dir/server" serve > "$boot_dir/server.log" 2>&1 &
server_pid=$!
trap '
  kill "$server_pid" 2>/dev/null || true
  for ((retry = 0; retry < 10; retry++)); do
    if ! kill -0 "$server_pid" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  kill -KILL "$server_pid" 2>/dev/null || true
  wait "$server_pid" || true
' EXIT

for attempt in {1..30}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    break
  fi
  if status=$(curl -s --max-time 2 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${PORT}/ready") &&
     [[ "$status" == 200 ]] && kill -0 "$server_pid" 2>/dev/null; then
    echo "Readiness check OK (HTTP 200)"
    exit 0
  fi
  echo "Waiting for server ($attempt/30)"
  sleep 2
done

cat "$boot_dir/server.log"
echo "Readiness check failed" >&2
exit 1
