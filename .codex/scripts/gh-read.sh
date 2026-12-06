#!/bin/sh
set -eu

usage() {
  printf '%s\n' \
    '使い方: sh .codex/scripts/gh-read.sh auth-status' \
    '        sh .codex/scripts/gh-read.sh api-get <repository API path>' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage

api_get() {
  GH_HOST=github.com
  export GH_HOST
  exec gh api --method GET --paginate "$1"
}

case "$1" in
  auth-status)
    [ "$#" -eq 1 ] || usage
    exec gh auth status --active --hostname github.com
    ;;
  api-get)
    [ "$#" -eq 2 ] || usage
    path=$2
    case "$path" in
      'repos/Tomy-ch/go-boilerplate/code-scanning/alerts?state=open&per_page=100'|\
      'repos/Tomy-ch/go-boilerplate/dependabot/alerts?state=open&per_page=100')
        api_get "$path"
        ;;
      repos/Tomy-ch/go-boilerplate/commits/*/check-runs)
        sha=${path#repos/Tomy-ch/go-boilerplate/commits/}
        sha=${sha%/check-runs}
        case "$sha" in
          ''|*[!0-9a-fA-F]*) usage ;;
        esac
        [ "${#sha}" -ge 7 ] && [ "${#sha}" -le 40 ] || usage
        api_get "$path"
        ;;
      repos/Tomy-ch/go-boilerplate/branches/release/v*/protection/required_status_checks)
        version=${path#repos/Tomy-ch/go-boilerplate/branches/release/v}
        version=${version%/protection/required_status_checks}
        case "$version" in
          *[!0-9.]*|''|*.*.*.*) usage ;;
          *.*.*) ;;
          *) usage ;;
        esac
        major=${version%%.*}
        minor_patch=${version#*.}
        minor=${minor_patch%%.*}
        patch=${minor_patch#*.}
        [ -n "$major" ] && [ -n "$minor" ] && [ -n "$patch" ] || usage
        api_get "$path"
        ;;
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
    api_get "$path"
    ;;
  *)
    usage
    ;;
esac
