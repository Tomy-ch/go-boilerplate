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
# Everything here degrades to doing nothing. A missing runner, an unauthenticated `gh`, no network
# — each leaves the index untouched and the window pending, which is the state the next run reads.
# It must never block or fail a session, so `--hook` ignores every failure and runs the actual
# send in the background.
#
# Transcripts live under the user's home, one directory per checkout a session started in. The root is
# passed, not this checkout's directory, because a window can belong to a session that started elsewhere.

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)
RUNNER="${REPO_ROOT}/scripts/node_modules/.bin/tsx"
ENTRY="${REPO_ROOT}/scripts/closed-loop/send"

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

All modes require scripts/node_modules/.bin/tsx. Normal sending needs an authenticated gh;
without a usable Claude CLI it sends the observations alone.
Summary preview uses the configured Claude CLI and does not use gh.
USAGE
}

TRANSCRIPTS="${HOME}/.claude/projects"

run() {
  if [ -d "${TRANSCRIPTS}" ]; then
    "${RUNNER}" "${ENTRY}" "$@" --transcripts "${TRANSCRIPTS}"
  else
    "${RUNNER}" "${ENTRY}" "$@"
  fi
}

# Marks a sandbox left in this checkout belong to windows that may be about to be sent.
collect() {
  "${SCRIPT_DIR}/marks.sh" --collect >/dev/null 2>&1 || :
}

case "${1:-}" in
  -h | --help)
    [ "$#" -eq 1 ] || exit 2
    usage
    ;;
  --hook)
    [ "$#" -eq 1 ] || exit 2
    # Detached: SessionStart must not wait on the network.
    [ -x "${RUNNER}" ] || exit 0
    command -v gh >/dev/null 2>&1 || exit 0
    ( (collect; run) >/dev/null 2>&1 &) || :
    exit 0
    ;;
  --dry-run | --no-summary)
    [ "$#" -eq 1 ] || exit 2
    [ -x "${RUNNER}" ] || { echo "tsx が見つかりません: ${RUNNER}" >&2; exit 1; }
    [ "$1" = "--dry-run" ] || collect
    run "$1"
    ;;
  --preview-summary)
    [ "$#" -eq 3 ] || exit 2
    [ -x "${RUNNER}" ] || { echo "tsx が見つかりません: ${RUNNER}" >&2; exit 1; }
    "${RUNNER}" "${ENTRY}" "$@"
    ;;
  --retry-unconfirmed)
    [ "$#" -eq 2 ] || { [ "$#" -eq 3 ] && [ "$3" = "--no-summary" ]; } || exit 2
    [ -x "${RUNNER}" ] || { echo "tsx が見つかりません: ${RUNNER}" >&2; exit 1; }
    collect
    run "$@"
    ;;
  '')
    [ "$#" -eq 0 ] || exit 2
    [ -x "${RUNNER}" ] || { echo "tsx が見つかりません: ${RUNNER}" >&2; exit 1; }
    collect
    run
    ;;
  *)
    usage >&2
    exit 2
    ;;
esac
