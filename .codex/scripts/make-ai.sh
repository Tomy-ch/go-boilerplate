#!/bin/sh
set -eu

usage() {
  printf '%s\n' \
    '使い方: sh .codex/scripts/make-ai.sh ai-<許可済みターゲット> [BASE=origin/release/vX.Y.Z]' \
    '        sh .codex/scripts/make-ai.sh help|load-status|base-branch|slot-status' \
    '        sh .codex/scripts/make-ai.sh graphify-query Q=<検索語> GRAPH=graphify-out/graph.json' \
    '        sh .codex/scripts/make-ai.sh graphify-query Q=<検索語> GRAPH=graphify-out/shared/graph.json' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage
target=$1
shift
unset MAKEFLAGS MFLAGS GNUMAKEFLAGS MAKEFILES MAKEOVERRIDES

case "$target" in
  help|load-status|base-branch|slot-status)
    [ "$#" -eq 0 ] || usage
    exec make -s "$target"
    ;;
  graphify-query)
    [ "$#" -eq 2 ] || usage
    case "$1" in Q=?*) ;; *) usage ;; esac
    case "$2" in GRAPH=graphify-out/graph.json|GRAPH=graphify-out/shared/graph.json) ;; *) usage ;; esac
    exec make -s "$target" "$1" "$2"
    ;;
  ai-actions-lint|ai-actions-shellcheck|ai-actions-zizmor|ai-actions-mise-pin-lint|\
  ai-md-lint|ai-md-mermaid-lint|ai-md-doc-ref-lint|ai-md-skill-lint|ai-md-premise-lint|\
  ai-pin-actions-check|ai-pin-images-check|ai-egress-check|ai-graphify-check|\
  ai-scripts-test|ai-scripts-test-cached|ai-scripts-typecheck|ai-shell-lint|\
  ai-required-check-lint|ai-openapi-client-check|ai-oapi-lint|ai-sql-lint|\
  ai-compose-lint|ai-docker-lint|ai-go-lint-config-check|ai-go-lint-fast|ai-go-test-arch|\
  ai-go-test-scripts-cached|ai-go-cooldown-audit|ai-tool-cooldown-audit|ai-tool-cooldown-outdated|\
  ai-build-scripts|ai-slot-status|ai-go-fix|ai-tidy-lib|ai-gen-go-code|ai-py-lock|\
  ai-gen-api-docs|ai-gen-portal-build|ai-gen-docs|ai-gen-docs-json|ai-sync-versions|\
  ai-tool-runners-build|ai-pnpm-cooldown-check|ai-gate-fix)
    [ "$#" -eq 0 ] || usage
    exec make "$target"
    ;;
  ai-slot-acquire)
    [ "$#" -eq 0 ] || usage
    unset DB DB_LOCAL DB_TEST DB_NAME_LOCAL DB_NAME_TEST
    exec make "$target"
    ;;
  ai-slot-free|ai-db-init|ai-db-init-local|ai-db-init-test|\
  ai-db-local-reinit|ai-db-test-reinit|\
  ai-db-local-migrate-up|ai-db-test-migrate-up|\
  ai-db-local-seed|ai-db-test-seed|ai-realtime-reset)
    [ "$#" -eq 0 ] || usage
    unset DB DB_LOCAL DB_TEST DB_NAME_LOCAL DB_NAME_TEST
    go run ./cmd/ db-slot require-owner >/dev/null
    exec make "$target"
    ;;
  ai-go-cooldown-gate|ai-tool-cooldown-gate)
    [ "$#" -eq 1 ] || usage
    case "$1" in
      BASE=origin/release/v*) ;;
      *) usage ;;
    esac
    base=${1#BASE=origin/release/v}
    case "$base" in
      *[!0-9.]*|'') usage ;;
      *.*.*) ;;
      *) usage ;;
    esac
    major=${base%%.*}
    minor_patch=${base#*.}
    minor=${minor_patch%%.*}
    patch=${minor_patch#*.}
    [ -n "$major" ] && [ -n "$minor" ] && [ -n "$patch" ] || usage
    case "$patch" in
      *.*) usage ;;
      *) ;;
    esac
    exec make "$target" "$1"
    ;;
  *) usage ;;
esac
