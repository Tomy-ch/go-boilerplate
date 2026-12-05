#!/bin/sh
set -eu

usage() {
  printf '%s\n' '使い方: sh .codex/scripts/make-ai.sh ai-<許可済みターゲット> [BASE=origin/release/vX.Y.Z]' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage
target=$1
shift

case "$target" in
  ai-actions-lint|ai-actions-shellcheck|ai-md-lint|ai-md-mermaid-lint|ai-md-doc-ref-lint|ai-md-skill-lint|\
  ai-pin-actions-check|ai-pin-images-check|ai-egress-check|ai-scripts-test|ai-scripts-test-cached|\
  ai-scripts-typecheck|ai-shell-lint|ai-required-check-lint|ai-openapi-client-check|ai-go-test-scripts-cached|\
  ai-tool-runners-build|ai-pnpm-cooldown-check|ai-gate-fix)
    [ "$#" -eq 0 ] || usage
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
    esac
    exec make "$target" "$1"
    ;;
  *) usage ;;
esac
