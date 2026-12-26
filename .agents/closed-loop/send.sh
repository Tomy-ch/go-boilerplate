#!/usr/bin/env sh
# Send the windows that have closed but never reached their feedback issue.
#
# This runs at SessionStart rather than SessionEnd, and the choice is deliberate. A window that
# has closed is complete and can be sent whenever; a session that is ending is the one moment the
# user wants the process gone, and a network call there hangs on the way out where nobody sees it
# fail. `/clear` closes a window and fires SessionStart in the same breath, so in practice a
# boundary sends almost at once.
#
# It sends only CLOSED windows. The one still open is incomplete, and half a window is worse than
# a late one.
#
# Everything here degrades to doing nothing. A missing Go, a failed build, an unauthenticated `gh`,
# no network — each leaves the index untouched and the window pending, which is the state the next
# run reads. It must never block or fail a session, so `--hook` ignores every failure and runs the
# actual send in the background. What it printed is appended to `gbp-closed-loop/send.log` in the
# git common directory, because nobody sees the terminal of a hook.
#
# Transcripts live under the user's home, one directory per checkout a session started in. The root is
# passed, not this checkout's directory, because a window can belong to a session that started elsewhere.

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)
LOG_LINES=200

usage() {
  cat <<'USAGE'
Usage:
  send.sh            Send closed, unsent windows with a summary read by the local Claude CLI
                     (blocking; prints the result)
  send.sh --no-summary
                     Send observations only; never call the model
  send.sh --hook     Same, detached and silent (SessionStart)
  send.sh --dry-run  Print the observations that would be sent; no model call, no write
  send.sh --retry-unconfirmed <window-id> [--no-summary]
                     After confirming no issue was created and the prior sender and gh stopped,
                     recheck and retry this window only
  send.sh --preview-summary <window-id> <session-id>
                     Send selected excerpts to the model and display the summary locally

All modes build the sender with Go. Normal sending needs an authenticated gh;
without a usable Claude CLI it sends the observations alone.
Summary preview uses the configured Claude CLI and does not use gh.
USAGE
}

TRANSCRIPTS="${HOME}/.claude/projects"

# The sender is built first and then started, not started with `go run`, so that an interrupt and
# the exit status reach it as they are.
build() {
  command -v go >/dev/null 2>&1 || { echo "go が見つかりません" >&2; return 1; }
  WORK=$(mktemp -d "${TMPDIR:-/tmp}/closed-loop.XXXXXX") || return 1
  trap 'rm -r "${WORK}"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  # A GOROOT inherited from an older session breaks the build. A stale vendor/ does too, and a
  # checkout can move on without refreshing it, so dependencies are read from the module cache.
  (unset GOROOT; cd "${REPO_ROOT}" && go build -mod=readonly -o "${WORK}/closed-loop" ./scripts/agent/closed-loop) || {
    echo "送出の道具をビルドできません" >&2
    return 1
  }
}

send() {
  (cd "${REPO_ROOT}" && exec "${WORK}/closed-loop" send "$@")
}

run() {
  if [ -d "${TRANSCRIPTS}" ]; then
    send "$@" --transcripts "${TRANSCRIPTS}"
  else
    send "$@"
  fi
}

# Marks a sandbox left in this checkout belong to windows that may be about to be sent.
collect() {
  "${SCRIPT_DIR}/marks.sh" --collect >/dev/null 2>&1 || :
}

# The log is cut in place, because another hooked run may still be appending to it.
hooked() {
  common=$(git -C "${REPO_ROOT}" rev-parse --path-format=absolute --git-common-dir) || return 0
  log="${common}/gbp-closed-loop/send.log"
  mkdir -p "${log%/*}" || return 0
  (umask 077 && : >>"${log}") || return 0
  if [ "$(wc -l <"${log}")" -gt "${LOG_LINES}" ]; then
    kept=$(tail -n "${LOG_LINES}" "${log}")
    printf '%s\n' "${kept}" >"${log}"
  fi
  {
    date '+%Y-%m-%dT%H:%M:%S%z'
    build && { collect; run; }
  } >>"${log}" 2>&1
}

case "${1:-}" in
  -h | --help)
    [ "$#" -eq 1 ] || exit 2
    usage
    ;;
  --hook)
    [ "$#" -eq 1 ] || exit 2
    # Detached: SessionStart must not wait on the build or the network.
    command -v gh >/dev/null 2>&1 || exit 0
    # The inner subshell is what makes the EXIT trap run in macOS's sh.
    ( (hooked) >/dev/null 2>&1 &) || :
    exit 0
    ;;
  --dry-run | --no-summary)
    [ "$#" -eq 1 ] || exit 2
    build
    [ "$1" = "--dry-run" ] || collect
    run "$1"
    ;;
  --preview-summary)
    [ "$#" -eq 3 ] || exit 2
    build
    send "$@"
    ;;
  --retry-unconfirmed)
    [ "$#" -eq 2 ] || { [ "$#" -eq 3 ] && [ "$3" = "--no-summary" ]; } || exit 2
    build
    collect
    run "$@"
    ;;
  '')
    [ "$#" -eq 0 ] || exit 2
    build
    collect
    run
    ;;
  *)
    usage >&2
    exit 2
    ;;
esac
