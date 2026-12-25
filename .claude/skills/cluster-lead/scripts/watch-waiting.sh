#!/usr/bin/env bash
# Wait until a window whose name starts with PREFIX has waited for a person in two readings in a row,
# print it, and exit. Exit 2 means that the list of windows could not be read.
#
# Usage: watch-waiting.sh PREFIX [INTERVAL_SECONDS]
set -euo pipefail

prefix=${1:?usage: watch-waiting.sh PREFIX [INTERVAL_SECONDS]}
interval=${2:-60}
previous=""
failures=0

while true; do
  if current=$(claude agents --json 2>/dev/null | jq -r --arg prefix "$prefix" '
      .[] | select((.name // "") | startswith($prefix)) | select(.status == "waiting")
      | "\(.name)\t\(.waitingFor // "-")"' | sort); then
    failures=0
    repeated=$(comm -12 <(printf '%s\n' "$previous") <(printf '%s\n' "$current") | sed '/^$/d')
    if [[ -n "$repeated" ]]; then
      printf '%s\n' "$repeated"
      exit 0
    fi
    previous=$current
  else
    previous=""
    failures=$((failures + 1))
    if ((failures >= 5)); then
      echo "error: could not read the list of windows" >&2
      exit 2
    fi
  fi
  sleep "$interval"
done
