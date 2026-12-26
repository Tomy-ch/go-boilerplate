#!/usr/bin/env bash
set -euo pipefail

make setup-replace-module OLD_MODULE=go-boilerplate NEW_MODULE="$MODULE"
make setup-replace-repository-reference REPOSITORY="$REPOSITORY"
make setup-replace-app-metadata \
  APP_NAME="$APP_NAME" OPENAPI_TITLE="$OPENAPI_TITLE" COPILOT_TITLE="$COPILOT_TITLE"
make setup-replace-license-copyright \
  COPYRIGHT_HOLDER="$COPYRIGHT_HOLDER" COPYRIGHT_YEAR="$COPYRIGHT_YEAR"
make setup-replace-codeowners OWNERS="$CODE_OWNERS"
