#!/usr/bin/env sh
# Stamp the phase boundaries of a work window, so the closed loop can tell how long each phase
# actually took.
#
# A phase boundary exists nowhere but in the workflow that crosses it, so the workflow stamps it
# here. Why marks and not the transcript: docs/design/closed-loop.md (What is observed, and by whom).
#
# A window is one unit of work, not one session, so marks are filed per window rather than per
# checkout. Why the session is the wrong unit, with the measurements behind it, is
# docs/adr/0010-development-window-as-feedback-unit.md.
#
# Every mark is an EVENT STREAM: one file, one epoch per line, always appended. The reader takes
# the first line, the last, or the count, whichever the question needs — "when did implementation
# start" and "how many times was this reviewed" are then the same recording. Nothing needs to
# decide up front which marks may repeat.
#
#   separate files  Marks are appended from more than one process — a git hook fires while a
#                   session is mid-turn, and two sessions can share one checkout — so appending to
#                   one shared file would interleave writes. Separate files cannot collide. Note
#                   that this protects the MARKS only: each current-window pointer needs the lock
#                   below.
#   epoch per line  Comparable without parsing, in any language, with no timezone to get wrong.
#
# Marks live under the checkout's ignored `tmp/` (docs/design/closed-loop.md, Where each thing lives).
#
# The set of names is closed. An unknown name is refused rather than silently creating a file,
# because the failure it prevents is a typo becoming a mark nothing ever reads — invisible until
# someone asks why a phase has no data.
#
# A mark is the primary record even where GitHub knows the same moment; `gh` is the cross-check,
# never the origin (docs/adr/0010-development-window-as-feedback-unit.md).
#
# It always exits 0 when invoked as a hook. A window must open whether or not this can answer.

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd)
LOOP_DIR="${REPO_ROOT}/tmp/closed-loop"
CURRENT_FILE="${LOOP_DIR}/current"
client="codex"
session_id=${CODEX_SESSION_ID:-${CODEX_THREAD_ID:-}}
if [ -z "${session_id}" ] && [ -n "${GBP_CLAUDE_SESSION_ID:-}" ]; then
  client="claude"
  session_id=${GBP_CLAUDE_SESSION_ID}
fi
transcript=""

# The phases the loop reports on. Adding one here is what makes it writable.
KNOWN_MARKS='openedAt planApprovedAt implStartedAt commitAt reviewStartedAt prOpenedAt mergedAt closedAt'

# Do NOT add `compact` here — `SessionStart` reports the automatic and the manual form alike, and
# only the manual one is a boundary (docs/adr/0010-development-window-as-feedback-unit.md), which
# is why it is caught at `PreCompact` instead, whose payload carries `trigger`.
ROTATING_SOURCES='clear'

# The OS drops this lock when its holder dies, so a killed process cannot wedge later runs. Never
# delete the file: a process still holding the old one and a new one would both believe they hold
# the lock. The wait is a poll because BusyBox `flock` has no timeout, and it is bounded because
# losing a rotation degrades the data, while hanging the hook degrades the work.
LOCK_FILE="${LOOP_DIR}/.rotate.flock"

try_lock() {
  if command -v flock >/dev/null 2>&1; then
    flock -n 9 2>/dev/null
  else
    lockf -s -t 0 9 2>/dev/null
  fi
}

acquire_lock() {
  attempts=${1:-50}
  attempt=0
  command -v flock >/dev/null 2>&1 || command -v lockf >/dev/null 2>&1 || {
    echo "flock も lockf も無いため、打刻しません。" >&2
    return 1
  }
  # A failed redirection on `exec` ends the whole script, so try the file in a subshell first.
  (: >>"${LOCK_FILE}") 2>/dev/null || return 1
  exec 9>>"${LOCK_FILE}"
  while [ "${attempt}" -lt "${attempts}" ]; do
    try_lock && return 0
    attempt=$((attempt + 1))
    [ "${attempt}" -ge "${attempts}" ] || sleep 0.1
  done
  release_lock
  return 1
}

release_lock() {
  exec 9>&-
}

usage() {
  cat <<'USAGE'
Usage:
  marks.sh <name>     Stamp <name> in the current window
  marks.sh --list     Print the current window's marks as `<name> <epoch>` lines
  marks.sh --window   Print the current window id (opening one if none exists)
  marks.sh --names    Print the writable mark names
  marks.sh --checkout Record a checkout in open windows with a work stamp
  marks.sh --hook <event>
                      Called from a hook. <event> is one of:
                        session-start  rotate when `source` ends a window, else continue
                        pre-compact    rotate when `trigger` is manual, else continue
                        session-end    close the current window

Marks are written under tmp/closed-loop/marks/<window-id>/ in this checkout.
USAGE
}

select_current_file() {
  CURRENT_FILE="${LOOP_DIR}/current"
  LOCK_FILE="${LOOP_DIR}/.rotate.flock"
  case "${session_id}" in
    ''|*[!a-zA-Z0-9_-]*) session_id="" ;;
    *)
      CURRENT_FILE="${LOOP_DIR}/current.${client}.${session_id}"
      LOCK_FILE="${LOOP_DIR}/.rotate.${client}.${session_id}.flock"
      ;;
  esac
}

record_codex_transcript() {
  [ "${client}" = "codex" ] && [ -n "${session_id}" ] || return 0
  transcript_file="${LOOP_DIR}/marks/$1/codexTranscript"
  case "${transcript}" in
    /*.jsonl)
      printf '%s\n' "${transcript}" >"${transcript_file}.tmp.$$"
      mv "${transcript_file}.tmp.$$" "${transcript_file}"
      ;;
    *)
      [ -f "${transcript_file}" ] || touch "${transcript_file}"
      ;;
  esac
}

is_known() {
  for known in ${KNOWN_MARKS}; do
    [ "$1" = "${known}" ] && return 0
  done
  return 1
}

# Enough entropy that two windows opened in the same second do not collide, without depending on
# a uuid binary being installed.
new_window_id() {
  suffix=$(od -An -N4 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n') || suffix=""
  [ -n "${suffix}" ] || suffix=$$
  printf 'w%s-%s' "$(date +%s)" "${suffix}"
}

open_window() {
  mkdir -p "${LOOP_DIR}"
  acquire_lock || {
    # ロックを取れなければローテーションしない。ここで重ねて開くと窓が二重になる。
    current_window_unsafe || :
    return 0
  }
  open_window_locked
  release_lock
  printf '%s' "${id}"
}

open_window_locked() {
  close_window
  id=$(new_window_id)
  mkdir -p "${LOOP_DIR}/marks/${id}"
  date +%s >>"${LOOP_DIR}/marks/${id}/openedAt"
  if [ -n "${session_id}" ]; then
    printf '%s\n' "${session_id}" >"${LOOP_DIR}/marks/${id}/${client}SessionId"
  fi
  record_codex_transcript "${id}"
  # ポインタは最後に、一時ファイル経由で差し替える。窓の中身が揃う前にポインタだけが
  # 新窓を指す瞬間を作らないため。同一ディレクトリ内の mv は原子的に置き換わる。
  printf '%s\n' "${id}" >"${CURRENT_FILE}.tmp.$$"
  mv "${CURRENT_FILE}.tmp.$$" "${CURRENT_FILE}"
}

# Stamping the outgoing window is what makes a window a closed interval. Without it the last
# phase of every window would run to infinity, and no duration could be computed for it.
close_window() {
  id=${1:-}
  if [ -z "${id}" ]; then
    id=$(current_window_unsafe) || return 0
  fi
  dir="${LOOP_DIR}/marks/${id}"
  [ -d "${dir}" ] || return 0
  [ -f "${dir}/closedAt" ] && return 0
  if [ -f "${dir}/branchObservations" ]; then
    append_branch_observation "${dir}" closedAt
  fi
  date +%s >>"${dir}/closedAt"
}

append_branch_observation() {
  dir=$1
  observation_mark=$2
  branch=$(git -C "${REPO_ROOT}" symbolic-ref --quiet HEAD 2>/dev/null) || branch=-
  commit=-
  if [ "${observation_mark}" = commitAt ]; then
    commit=$(git -C "${REPO_ROOT}" rev-parse --verify HEAD 2>/dev/null) || commit=-
  fi
  printf '%s\t%s\n' "${branch}" "${commit}" 2>/dev/null >>"${dir}/branchObservations" || :
}

observe_checkout() {
  for pointer in "${LOOP_DIR}/current" "${LOOP_DIR}"/current.codex.* "${LOOP_DIR}"/current.claude.*; do
    [ -f "${pointer}" ] || continue
    case "${pointer##*/}" in
      current) session_id="" ;;
      current.codex.*) client=codex session_id=${pointer##*/current.codex.} ;;
      current.claude.*) client=claude session_id=${pointer##*/current.claude.} ;;
      *) continue ;;
    esac
    select_current_file
    [ "${CURRENT_FILE}" = "${pointer}" ] || continue
    acquire_lock 1 || continue
    id=$(current_window_unsafe) || id=""
    dir="${LOOP_DIR}/marks/${id}"
    if [ -n "${id}" ] && [ -f "${dir}/branchObservations" ] && ! is_window_closed "${id}"; then
      append_branch_observation "${dir}" checkout
    fi
    release_lock
  done
}

# 現在の窓を読むだけで、無ければ開かない。診断や一覧のように「見るだけ」の経路が
# 窓を作ってしまうと、誰も打刻しない空の窓がレポートに残り続ける。
current_window_unsafe() {
  [ -f "${CURRENT_FILE}" ] || return 1
  id=$(cat "${CURRENT_FILE}")
  [ -n "${id}" ] || return 1
  printf '%s' "${id}"
}

current_window() {
  current_window_unsafe && return 0
  open_window
}

# 窓 ID を引数で受け取る。呼び出し側が 1 度だけ読んだ ID に対して判定と書き込みの両方を
# 行えるようにするため。読み直すと、その間にローテーションが割り込んだとき、判定した窓と
# 書き込む窓が食い違う。
is_window_closed() {
  [ -n "${1:-}" ] || return 1
  [ -f "${LOOP_DIR}/marks/$1/closedAt" ]
}

# Work arriving after a window closed belongs to the next window, not the last one. A commit that
# lands after the session ended is the start of something, not a late footnote to what finished —
# and filing it under the closed window puts a mark after that window's own end, which is a
# timestamp no interval can be computed from.
#
# The two terminal marks are exempt for opposite reasons: `closedAt` on an already-closed window
# is the same fact twice, and `openedAt` is stamped by opening itself, so rotating and then
# stamping it would record the open twice.
stamp_mark() {
  name=$1
  mkdir -p "${LOOP_DIR}"
  acquire_lock || return 0
  id=$(current_window_unsafe) || open_window_locked
  if is_window_closed "${id}"; then
    case "${name}" in
      closedAt)
        release_lock
        return 0
        ;;
      openedAt)
        open_window_locked
        release_lock
        return 0
        ;;
      *) open_window_locked ;;
    esac
  fi
  dir="${LOOP_DIR}/marks/${id}"
  mkdir -p "${dir}"
  if [ "${name}" = closedAt ]; then
    close_window "${id}"
  else
    if [ "${name}" != openedAt ]; then
      append_branch_observation "${dir}" "${name}"
    fi
    date +%s >>"${dir}/${name}"
  fi
  release_lock
}

select_current_file

case "${1:-}" in
  -h | --help)
    usage
    ;;
  --names)
    for known in ${KNOWN_MARKS}; do printf '%s\n' "${known}"; done
    ;;
  --window)
    current_window
    printf '\n'
    ;;
  --checkout)
    observe_checkout
    ;;
  --list)
    id=$(current_window_unsafe) || exit 0
    dir="${LOOP_DIR}/marks/${id}"
    [ -d "${dir}" ] || exit 0
    for known in ${KNOWN_MARKS}; do
      file="${dir}/${known}"
      [ -f "${file}" ] || continue
      while IFS= read -r epoch; do
        [ -n "${epoch}" ] && printf '%s %s\n' "${known}" "${epoch}"
      done <"${file}"
    done
    ;;
  --hook)
    client=${3:-claude}
    case "${client}" in claude | codex) ;; *) exit 0 ;; esac
    session_id=""
    field=""
    case "${2:-}" in
      session-start) field='.source' ;;
      pre-compact) field='.trigger' ;;
      session-end) field='' ;;
      *) exit 0 ;;
    esac

    value=""
    payload=""
    if command -v jq >/dev/null 2>&1; then
      payload=$(cat 2>/dev/null) || payload=""
      if [ -n "${payload}" ] && [ -n "${field}" ]; then
        value=$(printf '%s' "${payload}" | jq -r "${field} // empty" 2>/dev/null || printf '')
      fi
    fi
    [ -n "${payload}" ] || exit 0
    if [ "${client}" = "codex" ]; then
      session_id=$(printf '%s' "${payload}" | jq -r 'select(.subagent == null) | .session_id | strings' 2>/dev/null || printf '')
      transcript=$(printf '%s' "${payload}" | jq -r '.transcript_path | strings' 2>/dev/null || printf '')
    else
      session_id=$(printf '%s' "${payload}" | jq -r '.session_id | strings' 2>/dev/null || printf '')
    fi
    select_current_file
    [ -n "${session_id}" ] || exit 0
    if [ "${client}" = "claude" ] && [ "${2}" = "session-start" ] && [ -n "${CLAUDE_ENV_FILE:-}" ]; then
      printf 'export GBP_CLAUDE_SESSION_ID=%s\n' "${session_id}" >>"${CLAUDE_ENV_FILE}" 2>/dev/null || :
    fi

    id=$(current_window_unsafe) || id=""
    if [ -n "${id}" ] && ! is_window_closed "${id}"; then
      record_codex_transcript "${id}"
    fi
    if [ "${2}" = "session-end" ]; then
      if [ -n "${id}" ] && acquire_lock && [ "$(current_window_unsafe || :)" = "${id}" ]; then
        close_window
      fi
      exit 0
    fi

    rotate=0
    case "${2}" in
      session-start)
        for ending in ${ROTATING_SOURCES}; do
          [ "${value}" = "${ending}" ] && rotate=1
        done
        if is_window_closed "${id}"; then
          rotate=1
        fi
        ;;
      pre-compact)
        [ "${value}" = "manual" ] && rotate=1
        ;;
      *)
        # 知らないフックからは窓を回さない。開くべきかどうかを判断できない以上、
        # 回さないほうが安全（回し損ねた作業は次の打刻で拾えるが、誤って回すと 1 つの
        # 作業が 2 窓に割れて元に戻せない）。
        ;;
    esac

    if [ "${rotate}" -eq 1 ] || { [ "${2}" = "session-start" ] && [ ! -f "${CURRENT_FILE}" ]; }; then
      open_window >/dev/null
    fi
    exit 0
    ;;
  '')
    usage >&2
    exit 2
    ;;
  *)
    if is_known "$1"; then
      stamp_mark "$1"
    else
      printf 'unknown mark: %s\n' "$1" >&2
      printf 'writable names: %s\n' "${KNOWN_MARKS}" >&2
      exit 2
    fi
    ;;
esac
