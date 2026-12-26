#!/bin/sh
set -eu

usage() {
  printf '%s\n' '使い方: approval-review.sh record WORK_ITEM OPERATION | approval-review.sh report | approval-review.sh candidates' >&2
  exit 2
}

validate_identifier() {
  case "$1" in
    ''|-*|*[!a-zA-Z0-9._-]*) usage ;;
    *) ;;
  esac
}

record_path=tmp/closed-loop/codex-approvals.tsv

case "${1:-}" in
  record)
    [ "$#" -eq 3 ] || usage
    validate_identifier "$2"
    validate_identifier "$3"
    root=$(git rev-parse --show-toplevel)
    record_file=$root/$record_path
    mkdir -p "${record_file%/*}"
    [ ! -L "$record_file" ] || exit 1
    timestamp=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    printf '%s\t%s\t%s\n' "$timestamp" "$2" "$3" >>"$record_file"
    ;;
  report|candidates)
    [ "$#" -eq 1 ] || usage
    minimum=1
    if [ "$1" = candidates ]; then
      minimum=2
    fi
    worktrees=$(git -c core.quotePath=false worktree list --porcelain)
    printf '%s\n' "$worktrees" |
      while IFS= read -r entry; do
        case "$entry" in
          'worktree '*)
            record_file=${entry#worktree }/$record_path
            if [ -f "$record_file" ] && [ ! -L "$record_file" ]; then
              cat "$record_file"
            fi
            ;;
          *) ;;
        esac
      done |
      awk -F '\t' -v minimum="$minimum" '
        NF == 3 && $2 ~ /^[a-zA-Z0-9._-]+$/ && $3 ~ /^[a-zA-Z0-9._-]+$/ && !seen[$2, $3]++ {
          count[$3]++
        }
        END {
          for (operation in count)
            if (count[operation] >= minimum)
              printf "%d\t%s\n", count[operation], operation
        }
      ' |
      LC_ALL=C sort -k1,1nr -k2,2
    ;;
  *) usage ;;
esac
