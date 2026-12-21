#!/bin/sh
set -eu

usage() {
  printf '%s\n' '使い方: sh .codex/scripts/gh-pr-merge.sh <PR 番号>' >&2
  exit 2
}

[ "$#" -eq 1 ] || usage
case "$1" in
  ''|0*|*[!0123456789]*) usage ;;
esac

exec gh pr merge "$1" --repo Tomy-ch/go-boilerplate --merge
