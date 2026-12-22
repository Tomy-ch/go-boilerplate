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

cd "$(dirname "$0")/../.."
origin=$(git remote get-url origin 2>/dev/null) || origin=
case "${origin%.git}" in
  https://github.com/Tomy-ch/go-boilerplate|git@github.com:Tomy-ch/go-boilerplate|ssh://git@github.com/Tomy-ch/go-boilerplate) ;;
  *)
    printf '%s\n' 'GBP を origin に設定したチェックアウトで実行してください。' >&2
    exit 1
    ;;
esac

exec gh pr merge "$1" --repo github.com/Tomy-ch/go-boilerplate --merge
