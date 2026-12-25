#!/usr/bin/env bash
# Wait until a window whose name starts with PREFIX has waited for a person in two readings in a row,
# print it, and exit. Exit 2 means that the list of windows could not be read.
#
# A window given as REPORTED is skipped until it stops waiting once.
#
# Usage: watch-waiting.sh PREFIX [INTERVAL_SECONDS [REPORTED...]]
set -euo pipefail

prefix=${1:?usage: watch-waiting.sh PREFIX [INTERVAL_SECONDS [REPORTED...]]}
interval=${2:-60}
shift $(($# < 2 ? $# : 2))
reported=$(printf '%s\n' "$@" | sort -u)
previous=""
failures=0

both() {
  local first=$1 second=$2
  comm -12 <(printf '%s\n' "$first") <(printf '%s\n' "$second") | sed '/^$/d'
}

while true; do
  if current=$(claude agents --json 2>/dev/null | jq -r --arg prefix "$prefix" '
      .[] | select((.name // "") | startswith($prefix)) | select(.status == "waiting")
      | "\(.name)\t\(.waitingFor // "-")"' | sort); then
    failures=0
    reported=$(both "$reported" "$(printf '%s\n' "$current" | cut -f1 | sort -u)")
    current=$(join -t $'\t' -v 1 <(printf '%s\n' "$current") <(printf '%s\n' "$reported"))
    repeated=$(both "$previous" "$current")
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
