#!/usr/bin/env sh
set -eu

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  exit 0
fi

merge_head=$(git rev-parse --verify HEAD^2 2>/dev/null) || exit 0
[ "$merge_head" = "$1" ] || exit 0

if git diff --quiet --no-ext-diff --no-renames HEAD^1 HEAD -- \
  ':(glob)**/*.md' ':(glob).markdownlint*' \
  ':(glob)scripts/lib/**' ':(glob)scripts/mermaid-lint/**' \
  scripts/package.json scripts/pnpm-lock.yaml scripts/pnpm-workspace.yaml scripts/tsconfig.json \
  .makefiles/markdown/lint.mk makefile mise.toml mise.tool.toml \
  .github/workflows/md-lint.yaml .github/workflows/doc-references.yaml \
  ':(glob).github/actions/setup-mise/**' scripts/markdown-format-needed.sh; then
  printf '%s\n' skip
fi

exit 0
