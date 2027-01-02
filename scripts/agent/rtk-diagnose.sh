#!/bin/sh
set -eu

case "$#:${1-}" in
  0:) hook_mode=none ;;
  1:--hook-path-unknown) hook_mode=unknown ;;
  2:--hook-path)
    hook_mode=known
    hook_path=$2
    ;;
  *)
    printf '%s\n' '使い方: sh scripts/agent/rtk-diagnose.sh [--hook-path PATH | --hook-path-unknown]' >&2
    exit 2
    ;;
esac

root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
export MISE_AUTO_INSTALL=false
export MISE_SELF_UPDATE_AUTO=false

mise_bin=$(command -v mise || :)
case "$mise_bin" in
  /*|'') ;;
  *) mise_bin="$PWD/$mise_bin" ;;
esac

pin=''
mise_rtk=''
if [ -n "$mise_bin" ]; then
  pin=$("$mise_bin" config get --file "$root/mise.toml" tools.github:rtk-ai/rtk.version 2>/dev/null || :)
  mise_rtk=$(cd -- "$root" && "$mise_bin" which rtk 2>/dev/null) || mise_rtk=''
fi
printf 'リポジトリ固定版: %s\n' "${pin:-不明}"

version_of() {
  result=$("$1" --version 2>/dev/null) || return 1
  case "$result" in
    'rtk '?*) printf '%s\n' "${result#rtk }" ;;
    *) return 1 ;;
  esac
}

describe_rtk() {
  label=$1
  executable=$2
  if [ -z "$executable" ]; then
    printf '%s: 未導入または解決できません\n' "$label"
    return
  fi

  if version=$(version_of "$executable"); then
    if [ -z "$pin" ]; then
      status='比較不可'
    elif [ "$version" = "$pin" ]; then
      status='一致'
    else
      status='不一致'
    fi
    printf '%s: %s (%s、%s)\n' "$label" "$version" "$executable" "$status"
  else
    printf '%s: 実効版不明 (%s)\n' "$label" "$executable"
  fi
}

describe_rtk 'mise の解決結果' "$mise_rtk"

case "$hook_mode" in
  none)
    printf '%s\n' 'ホームフック: 未使用として確認'
    describe_rtk '現在の PATH' "$(command -v rtk || :)"
    ;;
  unknown) printf '%s\n' 'ホームフック: 実効 PATH 不明' ;;
  known)
    PATH=$hook_path
    export PATH
    describe_rtk 'ホームフックの PATH' "$(command -v rtk || :)"
    ;;
  *) exit 2 ;;
esac
