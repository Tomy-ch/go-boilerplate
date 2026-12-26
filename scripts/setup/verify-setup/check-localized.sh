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
  node -p '
    const { tokenCallbacks } = JSON.parse(fs.readFileSync("docker/mock-auth-server/config.json", "utf8"));
    const values = tokenCallbacks.flatMap((c) => c.requestMappings.map((m) => JSON.stringify(m.claims[process.argv[1]] ?? null)));
    [...new Set(values)].join("\n")
  ' "$1"
}
aud=$(claims aud)
azp=$(claims azp)
expect "mock provider aud" "$aud" "[\"${MODULE}-api\",\"${MODULE}-client\"]"
expect "mock provider azp" "$azp" "\"${MODULE}-client\""

for file in .codex/scripts/runtime-check.sh .github/workflows/zap-api-scan.yaml; do
  expect "$file client_id" "$(sed -n "s/.*client_id=\([^'\" ]*\).*/\1/p" "$file")" "${MODULE}-client"
done

env_files=$(git ls-files -- 'env/.env*')
while IFS= read -r file; do
  expect "$file APP_NAME" "$(sed -n 's/^APP_NAME=//p' "$file")" "$APP_NAME"
done <<< "$env_files"

if [ -e .github/workflows/sonarqube.yaml ]; then
  sonar() { sed -n "s/^sonar\.$1=//p" sonar-project.properties; }
  expect "sonar.projectKey" "$(sonar projectKey)" "${REPOSITORY/\//_}"
  expect "sonar.organization" "$(sonar organization)" "$(tr '[:upper:]' '[:lower:]' <<< "${REPOSITORY%/*}")"
  expect "sonar.projectName" "$(sonar projectName)" "${REPOSITORY#*/}"
fi

[ "$failed" -eq 0 ]
echo "localized values: OK"
