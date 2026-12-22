#!/usr/bin/env bash
set -euo pipefail

pnpm --dir scripts run tsx scripts/setup/replace-module go-boilerplate "$MODULE"
pnpm --dir scripts run tsx scripts/setup/replace-repository-reference "$REPOSITORY"
pnpm --dir scripts run tsx scripts/setup/replace-app-metadata \
  --app-name "$APP_NAME" --openapi-title "$OPENAPI_TITLE" --copilot-title "$COPILOT_TITLE"
pnpm --dir scripts run tsx scripts/setup/replace-license-copyright \
  --holder "$COPYRIGHT_HOLDER" --year "$COPYRIGHT_YEAR"
pnpm --dir scripts run tsx scripts/setup/replace-codeowners --owners "$CODE_OWNERS"
