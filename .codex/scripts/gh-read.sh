#!/bin/sh
set -eu

usage() {
  printf '%s\n' \
    '使い方: sh .codex/scripts/gh-read.sh auth-status' \
    '        sh .codex/scripts/gh-read.sh api-get <repository API path>' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage

case "$1" in
  auth-status)
    [ "$#" -eq 1 ] || usage
    exec gh auth status --active --hostname github.com
    ;;
  api-get)
    [ "$#" -eq 2 ] || usage
    path=$2
    case "$path" in
      repos/Tomy-ch/go-boilerplate/actions/jobs/*)
        id=${path#repos/Tomy-ch/go-boilerplate/actions/jobs/}
        ;;
      repos/Tomy-ch/go-boilerplate/check-runs/*/annotations)
        id=${path#repos/Tomy-ch/go-boilerplate/check-runs/}
        id=${id%/annotations}
        ;;
      repos/Tomy-ch/go-boilerplate/code-scanning/alerts/*)
        id=${path#repos/Tomy-ch/go-boilerplate/code-scanning/alerts/}
        ;;
      *)
        usage
        ;;
    esac
    case "$id" in
      ''|*[!0-9]*) usage ;;
    esac
    GH_HOST=github.com
    export GH_HOST
    exec gh api --method GET --paginate "$path"
    ;;
  *)
    usage
    ;;
esac
