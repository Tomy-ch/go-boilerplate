#!/bin/sh
set -eu

[ "$#" -eq 1 ] || exit 2

case "$1" in
  mise)
    unset MAKEFLAGS MFLAGS GNUMAKEFLAGS MAKEFILES MAKEOVERRIDES
    exec make ai-install-tools
    ;;
  mise-go)
    exec mise install go
    ;;
  pnpm-scripts)
    exec pnpm --dir scripts install --frozen-lockfile
    ;;
  pnpm-docs)
    exec pnpm --dir docs-viewer install --frozen-lockfile
    ;;
  go-mod)
    exec go mod download
    ;;
  *)
    exit 2
    ;;
esac
