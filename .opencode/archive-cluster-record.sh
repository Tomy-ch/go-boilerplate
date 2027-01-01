#!/bin/sh
set -eu

fail() {
  printf '%s\n' "$1" >&2
  exit 1
}

[ "$#" -eq 0 ] || fail '引数は指定できません。'
worktree=$(pwd -P)
repo=$(git rev-parse --show-toplevel)
common=$(git rev-parse --path-format=absolute --git-common-dir)
main=${common%/.git}
name=${worktree##*/}
worker=${name##*-worker}

case "$worker" in
  ''|*[!0-9]*) fail 'ワーカー番号を確認できません。' ;;
esac
case "$name" in
  "gbp-worker$worker"|gbp-opencode-smoke-*-worker"$worker") ;;
  *) fail '対象のワーカー worktree ではありません。' ;;
esac
[ "$worktree" = "$repo" ] &&
  [ "$worktree" = "$main.worktrees/$name" ] &&
  [ "$common" = "$main/.git" ] ||
  fail 'メインチェックアウトに対応する worktree のルートで実行してください。'
[ "$(cd -P "$main" && pwd -P)" = "$main" ] ||
  fail 'メインチェックアウトの実パスを確認できません。'

source=tmp/cluster-record.md
[ -d tmp ] && [ ! -L tmp ] && [ -f "$source" ] && [ ! -L "$source" ] ||
  fail '退避元は tmp 内の通常ファイルに限ります。'
[ ! -e tmp/closed-loop ] && [ ! -L tmp/closed-loop ] ||
  fail 'tmp/closed-loop があるため、単一ファイルの退避では完了できません。'

umask 077
directory="$main/tmp/worktree-records/gbp-worker$worker-$name"
for path in "$main/tmp" "$main/tmp/worktree-records" "$directory"; do
  [ ! -L "$path" ] || fail '退避先にシンボリックリンクがあります。'
  mkdir -p "$path"
  [ -d "$path" ] && [ ! -L "$path" ] || fail '退避先を確認できません。'
done
destination="$directory/cluster-record.md"
[ ! -L "$destination" ] || fail 'コピー先がシンボリックリンクです。'
if [ ! -e "$destination" ]; then
  cp -n "$source" "$destination"
fi
if [ ! -f "$destination" ] || [ -L "$destination" ] || ! cmp -s "$source" "$destination"; then
  fail 'コピー先を照合できません。既存のファイルは上書きしません。'
fi
printf '退避完了（%s）\n' "$destination"
