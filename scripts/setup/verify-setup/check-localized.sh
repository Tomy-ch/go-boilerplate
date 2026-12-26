#!/usr/bin/env bash
set -euo pipefail

failed=0

# replace-module の対象判定を使わない。使うと、対象から漏れたファイルがここでも見えない。
leftovers=$(git grep -l 'go-boilerplate' -- . \
  ':!docs/' ':!scripts/setup/' \
  ':!*.gen.go' ':!*.sql.go' ':!*_mock.go' ':(exclude,glob)**/mock_*.go' ':!*/openapi.gen.yaml' \
  ':!.codex/scripts/gh-pr-merge.sh' ':!.codex/rules/github.rules' || [ $? -eq 1 ])
if [ -n "$leftovers" ]; then
  echo "FAIL: go-boilerplate is left in:"
  echo "$leftovers"
  failed=1
fi

expect() {
  if [ "$2" != "$3" ]; then
    echo "FAIL: $1: want '$3', got '$2'"
    failed=1
  fi
}

for file in env/.env env/.env.dast; do
  expect "$file AUTH_AUDIENCE" "$(sed -n 's/^AUTH_AUDIENCE=//p' "$file")" "${MODULE}-api"
done

claims() {
  jq -c "[.tokenCallbacks[].requestMappings[].claims.$1] | unique" docker/mock-auth-server/config.json
}
expect "mock provider aud" "$(claims aud)" "[[\"${MODULE}-api\",\"${MODULE}-client\"]]"
expect "mock provider azp" "$(claims azp)" "[\"${MODULE}-client\"]"

for file in .codex/scripts/runtime-check.sh .github/workflows/zap-api-scan.yaml; do
  expect "$file client_id" "$(sed -n "s/.*'client_id=\([^']*\)'.*/\1/p" "$file")" "${MODULE}-client"
done

expect "sonar.projectKey" "$(sed -n 's/^sonar\.projectKey=//p' sonar-project.properties)" "${REPOSITORY/\//_}"

[ "$failed" -eq 0 ]
echo "localized values: OK"
