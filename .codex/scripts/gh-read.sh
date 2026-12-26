#!/bin/sh
set -eu

usage() {
  printf '%s\n' \
    '使い方: sh .codex/scripts/gh-read.sh auth-status' \
    '        sh .codex/scripts/gh-read.sh api-get <REST API path>' \
    '        sh .codex/scripts/gh-read.sh graphql-query <query>' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage

GH_HOST=github.com
export GH_HOST

case "$1" in
  auth-status)
    [ "$#" -eq 1 ] || usage
    exec gh auth status --active --hostname github.com
    ;;
  api-get)
    [ "$#" -eq 2 ] || usage
    path=$2
    case "$path" in
      [A-Za-z]*) ;;
      *) usage ;;
    esac
    case "$path" in
      ''|/*|*..*|*//*|*%*|*[!A-Za-z0-9/._?=\&,:+-]*) usage ;;
      *) ;;
    esac
    lower=$(printf '%s' "$path" | tr '[:upper:]' '[:lower:]')
    case "$lower" in
      *secret*|*token*|*credential*|*password*|*private*|*variable*|\
      *contents*|*blob*|*artifact*|*logs*|*archive*|*zipball*|*tarball*|*keys*|\
      *gists*|*emails*|*applications*) usage ;;
      *) ;;
    esac
    exec gh api --method GET --paginate "$path"
    ;;
  graphql-query)
    [ "$#" -eq 2 ] || usage
    query=$2
    case "$query" in
      query\ *|query\(*) ;;
      *) usage ;;
    esac
    lower=$(printf '%s' "$query" | tr '[:upper:]' '[:lower:]')
    case "$lower" in
      *mutation*|*subscription*|*secret*|*token*|*credential*|*password*|\
      *private*|*blob*|*object*|*rawtext*) usage ;;
      *) ;;
    esac
    exec gh api graphql -f "query=$query"
    ;;
  *) usage ;;
esac
