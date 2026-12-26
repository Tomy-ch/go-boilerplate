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
# A failure here must never block or fail a session, so `--hook` ignores every one and does the work
# in the background.
#
# Transcripts live under the user's home, one directory per checkout a session started in. The root is
# passed, not this checkout's directory, because a window can belong to a session that started elsewhere.

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)
# A git hook exports its own repository through these, and an inherited configuration can rewrite the
# URL of origin. Either would send this checkout's windows somewhere else.
# shellcheck disable=SC2046 # one variable name per line
unset $(git rev-parse --local-env-vars 2>/dev/null) || :
LOG_LINES=200
child=""
starting=""
requested=""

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

TRANSCRIPTS="${HOME:-}/.claude/projects"

# The shell waits for the sender instead of running it in the foreground, so that a signal sent to
# this process alone still stops the sender before the work directory goes.
stop() {
  code=$1
  if [ -n "${starting}" ]; then
    requested=${code}
    return
  fi
  if [ -n "${child}" ]; then
    kill -s TERM "${child}" 2>/dev/null || :
    wait "${child}" || :
  fi
  exit "${code}"
}

workspace() {
  WORK=$(mktemp -d "${TMPDIR:-/tmp}/closed-loop.XXXXXX") || return 1
  trap 'rm -r "${WORK}"' EXIT
  trap 'stop 130' INT
  trap 'stop 143' TERM
}

compile() {
  (cd "${REPO_ROOT}" && go build "$@" -o "${WORK}/closed-loop" ./scripts/agent/closed-loop)
}

# A GOROOT inherited from an older session breaks the build. vendor/ is tried first because it needs no
# network, but a checkout can move on without refreshing it, and then the module cache is what works.
build() {
  command -v go >/dev/null 2>&1 || { echo "go が見つかりません" >&2; return 1; }
  unset GOROOT
  compile -mod=vendor 2>/dev/null || compile -mod=readonly || {
    echo "送出の道具をビルドできません" >&2
    return 1
  }
}

# A signal that arrives before the sender's process ID is known waits until it is.
send() {
  starting=1
  (cd "${REPO_ROOT}" && exec "${WORK}/closed-loop" send "$@") &
  child=$!
  starting=""
  [ -z "${requested}" ] || stop "${requested}"
  wait "${child}"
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

# What the go command prints can carry the credentials of a module proxy, so the log only says that the
# build failed.
attempt() {
  date '+%Y-%m-%dT%H:%M:%S%z'
  if build >/dev/null 2>&1; then
    collect
    run
  else
    echo "送出の道具を用意できません。make closed-loop-send で理由を確かめてください"
  fi
}

# The log is replaced, never written in place, so a link left there is not followed. Two hooks that
# finish at the same moment can lose one entry.
hooked() {
  common=$(git -C "${REPO_ROOT}" rev-parse --path-format=absolute --git-common-dir) || return 0
  dir="${common}/gbp-closed-loop"
  log="${dir}/send.log"
  if [ -L "${dir}" ]; then return 0; fi
  mkdir -p "${dir}" && workspace || return 0
  attempt >"${WORK}/entry" 2>&1 || :
  if [ -d "${log}" ] && [ ! -L "${log}" ]; then return 0; fi
  next=$(mktemp "${log}.XXXXXX") || return 0
  {
    if [ -f "${log}" ] && [ ! -L "${log}" ]; then tail -n "${LOG_LINES}" "${log}"; fi
    cat "${WORK}/entry"
  } >"${next}"
  # mv would move into the directory a link points to.
  if [ -L "${log}" ]; then rm "${log}"; fi
  mv -f "${next}" "${log}"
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
    workspace
    build
    [ "$1" = "--dry-run" ] || collect
    run "$1"
    ;;
  --preview-summary)
    [ "$#" -eq 3 ] || exit 2
    workspace
    build
    send "$@"
    ;;
  --retry-unconfirmed)
    [ "$#" -eq 2 ] || { [ "$#" -eq 3 ] && [ "$3" = "--no-summary" ]; } || exit 2
    workspace
    build
    collect
    run "$@"
    ;;
  '')
    [ "$#" -eq 0 ] || exit 2
    workspace
    build
    collect
    run
    ;;
  *)
    usage >&2
    exit 2
    ;;
esac
