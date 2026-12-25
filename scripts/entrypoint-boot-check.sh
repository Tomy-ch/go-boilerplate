#!/usr/bin/env bash
set -euo pipefail

entrypoint="${1:-}"
case "$entrypoint" in
  job | worker) ;;
  *)
    echo "usage: $0 <job|worker>" >&2
    exit 2
    ;;
esac

code=0
output=$(go run ./cmd/ "$entrypoint" "__ci_boot_check_no_such_${entrypoint}__" 2>&1) || code=$?

echo "----- ${entrypoint} output -----"
echo "$output"
echo "------------------------"

if [[ "$code" -eq 0 ]]; then
  echo "FAIL: exit 0 returned for an unknown ${entrypoint} (dispatch may not be working)" >&2
  exit 1
fi

if [[ "$output" != *"unknown ${entrypoint}"* ]]; then
  echo "FAIL: non-zero exit but not via the 'unknown ${entrypoint}' path (boot / DI / DB connection may have failed)" >&2
  exit 1
fi

echo "OK: the ${entrypoint} entrypoint booted (DI / DB constructed) and correctly rejected an unknown ${entrypoint}"
