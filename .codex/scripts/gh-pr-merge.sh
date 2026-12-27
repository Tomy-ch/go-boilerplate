#!/bin/sh
set -eu

usage() {
  printf '%s\n' '使い方: sh .codex/scripts/gh-pr-merge.sh <PR 番号> <承認された head の SHA>' >&2
  exit 2
}

[ "$#" -eq 2 ] || usage
case "$1" in
  ''|0*|*[!0123456789]*) usage ;;
  *) ;;
esac
printf '%s\n' "$2" | grep -Eqx '[0-9a-f]{40}' || usage
pr=$1
approved=$2

cd "$(dirname "$0")/../.."
origin=$(git remote get-url origin 2>/dev/null) || origin=
case "${origin%.git}" in
  https://github.com/Tomy-ch/go-boilerplate|git@github.com:Tomy-ch/go-boilerplate|ssh://git@github.com/Tomy-ch/go-boilerplate) ;;
  *)
    printf '%s\n' 'GBP を origin に設定したチェックアウトで実行してください。' >&2
    exit 1
    ;;
esac

repo=github.com/Tomy-ch/go-boilerplate
read_base() {
  base=$(gh pr view "$pr" --repo "$repo" --json baseRefName --jq .baseRefName)
  # ls-remote は、名前の末尾が一致する別の ref も返す。
  tip=$(git ls-remote origin "refs/heads/$base" | awk -v ref="refs/heads/$base" '$2 == ref { print $1 }')
  [ -n "$base" ] && [ -n "$tip" ] || { printf '%s\n' 'PR の base を読めません。' >&2; exit 1; }
}
read_base
judge=$base:$tip
git fetch --quiet --no-tags --no-write-fetch-head origin "$tip"

# 判定は checkout のコードで動くので、PR が自分の判定を変えられないようにする。
set -- makefile GNUmakefile .makefiles .gobp-db-slot scripts/workflow/pr-checks
if ! git diff --quiet "$tip" -- "$@" || [ -n "$(git status --porcelain -- "$@")" ]; then
  printf '%s\n' "判定のコードが $base と違います。$base の先端の checkout で実行してください。" >&2
  exit 1
fi

head=$(make --no-print-directory ci-verdict PR="$pr")
if [ "$head" != "$approved" ]; then
  printf '%s\n' "head が承認されたものと違います: $head" >&2
  exit 1
fi
read_base
if [ "$base:$tip" != "$judge" ]; then
  printf '%s\n' '判定の間に PR の base が変わりました。もう一度実行してください。' >&2
  exit 1
fi
gh pr merge "$pr" --repo "$repo" --merge --match-head-commit "$approved"

if candidates=$(sh .codex/scripts/approval-review.sh candidates 2>/dev/null) &&
  [ -n "$candidates" ] &&
  [ "$(gh pr view "$pr" --repo "$repo" --json state --jq .state 2>/dev/null)" = MERGED ]; then
  printf '\n%s\n%s\n' '承認の振り返り候補（別作業数・操作ID）' "$candidates"
fi
