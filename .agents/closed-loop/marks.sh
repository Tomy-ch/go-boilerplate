#!/usr/bin/env sh
# Stamp the phase boundaries of a work window, so the closed loop can tell how long each phase
# actually took.
#
# A phase boundary exists nowhere but in the workflow that crosses it, so the workflow stamps it
# here. Why marks and not the transcript: docs/design/closed-loop.md (What is observed, and by whom).
#
# A window is one unit of work, so marks are filed per window rather than per checkout. What
# identifies a window is docs/adr/0010-development-window-as-feedback-unit.md.
#
# Every mark is an EVENT STREAM: one file, one epoch per line, always appended. The reader takes
# the first line, the last, or the count, whichever the question needs — "when did implementation
# start" and "how many times was this reviewed" are then the same recording. Nothing needs to
# decide up front which marks may repeat.
#
#   separate files  Marks are appended from more than one process — a git hook fires while a
#                   session is mid-turn, and every worktree writes to one place — so appending to
#                   one shared file would interleave writes. Separate files cannot collide. Note
#                   that this protects the MARKS only: each current-window pointer needs the lock
#                   below.
#   epoch per line  Comparable without parsing, in any language, with no timezone to get wrong.
#
# Marks live in the git common directory (docs/design/closed-loop.md, Where each thing lives). A
# sandbox that cannot write there leaves the mark in this checkout's ignored `tmp/`, and the next
# stamp or send that can write files it under the window that was open at that time.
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
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/../.." && pwd -P)
# A git hook exports these for its own repository, and they would override `git -C`.
unset GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE
GIT_COMMON=$(git -C "${REPO_ROOT}" rev-parse --path-format=absolute --git-common-dir 2>/dev/null) || GIT_COMMON=""
case "${GIT_COMMON}" in /*) ;; *) GIT_COMMON="" ;; esac
LOOP_DIR="${GIT_COMMON}/gbp-closed-loop"
STAGED_ROOT="${REPO_ROOT}/tmp/closed-loop/staged"
client="codex"
session_id=${CODEX_SESSION_ID:-${CODEX_THREAD_ID:-}}
if [ -z "${session_id}" ] && [ -n "${GBP_CLAUDE_SESSION_ID:-}" ]; then
  client="claude"
  session_id=${GBP_CLAUDE_SESSION_ID}
fi
if [ -z "${session_id}" ] && [ -n "${OPENCODE_SESSION_ID:-}" ]; then
  client="opencode"
  session_id=${OPENCODE_SESSION_ID}
fi
transcript=""
staged_branch=""

# The phases the loop reports on. Adding one here is what makes it writable.
KNOWN_MARKS='openedAt planApprovedAt implStartedAt commitAt reviewStartedAt prOpenedAt mergedAt closedAt'

# Do NOT add `compact` here — `SessionStart` reports the automatic and the manual form alike, and
# only the manual one is a boundary (docs/adr/0010-development-window-as-feedback-unit.md), which
# is why it is caught at `PreCompact` instead, whose payload carries `trigger`.
ROTATING_SOURCES='clear'
SESSION_START='session-start'

# The OS drops this lock when its holder dies, so a killed process cannot wedge later runs. Never
# delete the file: a process still holding the old one and a new one would both believe they hold
# the lock. The wait is a poll because BusyBox `flock` has no timeout, and it is bounded because
# losing a rotation degrades the data, while hanging the hook degrades the work.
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
  marks.sh --checkout Record a branch switch in the open windows working in this checkout
  marks.sh --collect  File the marks a sandbox left in this checkout
  marks.sh --feedback-note  Save the current session's finding from stdin
  marks.sh --worker-start             Open an assignment and print its window ID
  marks.sh --worker-note <window-id>  Read the finding from stdin and replace the checkpoint
  marks.sh --worker-finish <window-id> Close the assignment
  marks.sh --hook <event>
                      Called from a hook. <event> is one of:
                        session-start  rotate when `source` ends a window, else continue
                        pre-compact    rotate when `trigger` is manual, else continue
                        session-end    close the current window

Marks are written under gbp-closed-loop/marks/<window-id>/ in the git common directory.
USAGE
}

use_key() {
  key=$1
  CURRENT_FILE="${LOOP_DIR}/current${key}"
  LOCK_FILE="${LOOP_DIR}/.rotate${key}.flock"
  STAGED_DIR="${STAGED_ROOT}/session${key}"
}

# Without a session, the checkout is all that tells one piece of work from another.
select_current_file() {
  case "${session_id}" in
    ''|*[!a-zA-Z0-9_-]*)
      session_id=""
      git_dir=$(git -C "${REPO_ROOT}" rev-parse --absolute-git-dir 2>/dev/null) || git_dir=""
      case "${git_dir}" in
        */worktrees/*) use_key ".worktree.${git_dir##*/}" ;;
        *) use_key "" ;;
      esac
      ;;
    *) use_key ".${client}.${session_id}" ;;
  esac
}

writable() {
  mkdir -p "${LOOP_DIR}/marks" 2>/dev/null && (: >>"${LOCK_FILE}") 2>/dev/null
}

record_codex_transcript() {
  [ "${client}" = "codex" ] && [ -n "${session_id}" ] || return 0
  transcript_file="${LOOP_DIR}/marks/$1/codexTranscript"
  case "${transcript}" in
    /*.jsonl)
      { printf '%s\n' "${transcript}" >"${transcript_file}.tmp.$$" &&
        mv "${transcript_file}.tmp.$$" "${transcript_file}"; } 2>/dev/null ||
        rm -f "${transcript_file}.tmp.$$" 2>/dev/null || :
      ;;
    *)
      [ -f "${transcript_file}" ] || touch "${transcript_file}" 2>/dev/null || :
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
  if ! writable || ! acquire_lock; then
    # ロックを取れなければローテーションしない。ここで重ねて開くと窓が二重になる。
    current_window_unsafe || :
    return 0
  fi
  open_window_locked "$(date +%s)"
  release_lock
  printf '%s' "${id}"
}

open_window_locked() {
  opening_at=$1
  close_or_stage "${opening_at}"
  create_window "${opening_at}"
  # ポインタは最後に、一時ファイル経由で差し替える。窓の中身が揃う前にポインタだけが
  # 新窓を指す瞬間を作らないため。同一ディレクトリ内の mv は原子的に置き換わる。
  printf '%s\n' "${id}" >"${CURRENT_FILE}.tmp.$$"
  mv "${CURRENT_FILE}.tmp.$$" "${CURRENT_FILE}"
}

create_window() {
  id=$(new_window_id)
  mkdir -p "${LOOP_DIR}/marks/${id}"
  printf '%s\n' "$1" >>"${LOOP_DIR}/marks/${id}/openedAt"
  if [ -n "${session_id}" ]; then
    printf '%s\n' "${session_id}" >"${LOOP_DIR}/marks/${id}/${client}SessionId"
  fi
  record_codex_transcript "${id}"
}

# Stamping the outgoing window is what makes a window a closed interval. Without it the last
# phase of every window would run to infinity, and no duration could be computed for it.
close_or_stage() {
  ended_at=$1
  close_window "${ended_at}" || stage_mark closedAt "${id}" "${ended_at}"
}

# Closes window $2, or the current one, at $1. Fails only when the end could not be written.
close_window() {
  closing_at=$1
  if [ -n "${2:-}" ]; then id=$2; else id=$(current_window_unsafe) || return 0; fi
  dir="${LOOP_DIR}/marks/${id}"
  if [ ! -d "${dir}" ]; then
    # Without access to the parent, a window that exists looks as if it were gone.
    [ -x "${LOOP_DIR}/marks" ]
    return
  fi
  [ -f "${dir}/closedAt" ] && return 0
  # A failed close is tried again, so the branch is recorded only once the end can be written. The
  # end goes in last, because a reader takes a closed window as complete.
  # `mv` would move it into a directory of that name and succeed.
  if [ -d "${dir}/closedAt" ] || ! printf '%s\n' "${closing_at}" 2>/dev/null >"${dir}/.closedAt"; then return 1; fi
  if [ -f "${dir}/branchObservations" ]; then
    # A hook runs from the checkout the session started in, which need not be where it worked.
    worked_in=$(last_checkout "${dir}")
    if [ -n "${staged_branch}" ]; then
      # The checkout may have moved on since the mark was staged, so its branch now says nothing.
      if [ "${worked_in}" = "${REPO_ROOT}" ]; then
        branch=${staged_branch} commit=-
        append_branch_observation "${dir}"
      fi
    elif [ -d "${worked_in}" ]; then
      read_branch "${worked_in}" closedAt
      append_branch_observation "${dir}"
    fi
  fi
  mv "${dir}/.closedAt" "${dir}/closedAt" 2>/dev/null
}

last_checkout() {
  marks_dir=$1
  tail -n 1 "${marks_dir}/checkouts" 2>/dev/null || :
}

read_branch() {
  branch_source=$1 branch_mark=$2
  branch=$(git -C "${branch_source}" symbolic-ref --quiet HEAD 2>/dev/null) || branch=-
  commit=-
  if [ "${branch_mark}" = commitAt ]; then
    commit=$(git -C "${branch_source}" rev-parse --verify HEAD 2>/dev/null) || commit=-
  fi
}

append_branch_observation() {
  observed_dir=$1
  printf '%s\t%s\n' "${branch}" "${commit}" 2>/dev/null >>"${observed_dir}/branchObservations" || :
}

# Each open window is checked before its lock is taken: the pointers of every past session in the
# clone are here, and a branch switch must not wait on them.
observe_checkout() {
  for pointer in "${LOOP_DIR}"/current*; do
    case "${pointer##*/}" in *.tmp.*) continue ;; *) ;; esac
    [ -f "${pointer}" ] || continue
    use_key "${pointer##*/current}"
    works_here || continue
    acquire_lock 1 || continue
    if works_here; then
      read_branch "${REPO_ROOT}" checkout
      append_branch_observation "${LOOP_DIR}/marks/${id}"
    fi
    release_lock
  done
}

works_here() {
  id=""
  IFS= read -r id <"${CURRENT_FILE}" || :
  [ -n "${id}" ] && [ -f "${LOOP_DIR}/marks/${id}/branchObservations" ] && ! is_window_closed "${id}" &&
    [ "$(last_checkout "${LOOP_DIR}/marks/${id}")" = "${REPO_ROOT}" ]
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
  if ! writable; then
    stage_mark "${name}"
    return 0
  fi
  acquire_lock || return 0
  collect_staged
  now=$(date +%s)
  id=$(current_window_unsafe) || open_window_locked "${now}"
  if is_window_closed "${id}"; then
    case "${name}" in
      closedAt)
        release_lock
        return 0
        ;;
      openedAt)
        open_window_locked "${now}"
        release_lock
        return 0
        ;;
      *) open_window_locked "${now}" ;;
    esac
  fi
  case "${name}" in
    closedAt) close_or_stage "${now}" ;;
    openedAt) printf '%s\n' "${now}" >>"${LOOP_DIR}/marks/${id}/openedAt" ;;
    *)
      read_branch "${REPO_ROOT}" "${name}"
      write_work_mark "${name}" "${now}"
      ;;
  esac
  release_lock
}

write_work_mark() {
  work_mark=$1 work_mark_at=$2
  dir="${LOOP_DIR}/marks/${id}"
  mkdir -p "${dir}"
  [ "$(last_checkout "${dir}")" = "${REPO_ROOT}" ] || printf '%s\n' "${REPO_ROOT}" >>"${dir}/checkouts"
  append_branch_observation "${dir}"
  printf '%s\n' "${work_mark_at}" >>"${dir}/${work_mark}"
}

# One file per mark, renamed into place, so writing needs no lock and a reader never sees half.
# $2 is the window the mark belongs to, where the caller knows it, and $3 its time.
stage_mark() {
  staging_mark=$1 staging_window=${2:-} staging_at=${3:-$(date +%s)}
  read_branch "${REPO_ROOT}" "${staging_mark}"
  mkdir -p "${STAGED_DIR}" 2>/dev/null &&
    { printf '%s\t%s\n%s\n%s\n%s\n' "${branch}" "${commit}" "${transcript}" "${REPO_ROOT}" "${staging_window}" >"${STAGED_DIR}/.$$"; } 2>/dev/null &&
    mv "${STAGED_DIR}/.$$" "${STAGED_DIR}/${staging_at}.${staging_mark}.$$" ||
    echo "打刻の置き場にも一時置き場にも書けないため、打刻しません。" >&2
}

record_feedback_note() {
  [ -n "${session_id}" ] || {
    echo "所見を記録するセッションを確認できません。" >&2
    return 1
  }
  note_id=$(current_window_unsafe) || note_id=""
  case "${note_id}" in
    ''|*[!a-zA-Z0-9_-]*) return 1 ;;
    *) ;;
  esac
  if is_window_closed "${note_id}"; then
    echo "窓が閉じているため、所見を記録できません。" >&2
    return 1
  fi

  [ ! -L "${STAGED_ROOT}" ] && [ ! -L "${STAGED_DIR}" ] || return 1
  mkdir -p "${STAGED_DIR}"
  note_tmp="${STAGED_DIR}/.feedbackNote.$$"
  (umask 077; head -c 4097 >"${note_tmp}") || return 1
  if [ "$(wc -c <"${note_tmp}")" -gt 4096 ]; then
    rm -f "${note_tmp}"
    echo "所見は 4096 バイト以下で入力してください。" >&2
    return 1
  fi
  mv -f "${note_tmp}" "${STAGED_DIR}/feedbackNote.${note_id}"
  if writable && acquire_lock; then
    collect_staged
    release_lock
  fi
}

collect_feedback_note() {
  note_source=$1
  note_id=${note_source##*.}
  case "${note_id}" in
    ''|*[!a-zA-Z0-9_-]*) return 0 ;;
    *) ;;
  esac
  note_dir="${LOOP_DIR}/marks/${note_id}"
  [ -n "${session_id}" ] && [ -d "${note_dir}" ] && [ ! -L "${note_dir}" ] || return 0
  [ "$(cat "${note_dir}/${client}SessionId" 2>/dev/null || :)" = "${session_id}" ] || return 0
  [ ! -d "${note_dir}/feedbackNote" ] || return 0
  mv -f "${note_source}" "${note_dir}/feedbackNote" &&
    rm -f "${note_dir}/feedbackFiltered"
}

# The caller holds the lock.
collect_staged() {
  [ -d "${STAGED_DIR}" ] && [ ! -L "${STAGED_DIR}" ] && [ ! -L "${STAGED_ROOT}" ] || return 0
  hook_transcript=${transcript}
  for entry in "${STAGED_DIR}"/*; do
    [ -f "${entry}" ] && [ ! -L "${entry}" ] || continue
    staged=${entry##*/}
    case "${staged}" in
      feedbackNote.*) collect_feedback_note "${entry}"; continue ;;
      *) ;;
    esac
    staged_at=${staged%%.*}
    staged=${staged#*.}
    staged_name=${staged%%.*}
    case "${staged_at}" in ''|*[!0-9]*) continue ;; *) ;; esac
    is_known "${staged_name}" || continue
    staged_branch=- staged_commit=- staged_from="" staged_window="" transcript=""
    {
      IFS='	' read -r staged_branch staged_commit || :
      IFS= read -r transcript || :
      IFS= read -r staged_from || :
      IFS= read -r staged_window || :
    } 2>/dev/null <"${entry}" || continue
    # `tmp` can be a link that another repository shares, and its marks must not enter this clone.
    [ "${staged_from}" = "${REPO_ROOT}" ] || continue
    unfiled=0
    file_staged_mark
    [ "${unfiled}" -eq 1 ] || rm -f "${entry}" 2>/dev/null || :
  done
  transcript=${hook_transcript} staged_branch=""
  rmdir "${STAGED_DIR}" 2>/dev/null || :
}

file_staged_mark() {
  current=$(current_window_unsafe) || current=""
  find_window_at "${staged_at}"
  case "${staged_name}" in
    openedAt)
      # A run killed between filing and deleting leaves the entry for the next one.
      [ "${found_opened}" != "${staged_at}" ] || return 0
      if [ -z "${id}" ] || [ "${closed}" = "${staged_at}" ] || { [ "${id}" = "${current}" ] && [ -z "${closed}" ]; }; then
        open_staged_window
      fi
      ;;
    closedAt)
      # A later window can have opened in the same second, so the time alone may find the wrong one.
      case "${staged_window}" in
        '') [ "${id}" = "${current}" ] || id="" ;;
        *[!a-zA-Z0-9-]*) id="" ;;
        *) id=${staged_window} ;;
      esac
      [ -z "${id}" ] || close_window "${staged_at}" "${id}" || unfiled=1
      ;;
    *)
      [ -n "${id}" ] || open_staged_window
      if ! grep -qx "${staged_at}" "${LOOP_DIR}/marks/${id}/${staged_name}" 2>/dev/null; then
        branch=${staged_branch} commit=${staged_commit}
        write_work_mark "${staged_name}" "${staged_at}"
      fi
      ;;
  esac
}

# Sets `id` and `closed` for the window of this session open at $1, and `next_open` for the
# earliest one opened after it. `found_opened` is when the former opened, or 0.
find_window_at() {
  searched_at=$1
  found="" found_opened=0 found_closed="" next_open=""
  for opened_file in "${LOOP_DIR}"/marks/*/openedAt; do
    [ -f "${opened_file}" ] || continue
    candidate=${opened_file%/openedAt}
    if [ -n "${session_id}" ]; then
      owner=""
      IFS= read -r owner 2>/dev/null <"${candidate}/${client}SessionId" || :
      [ "${owner}" = "${session_id}" ] || continue
    else
      [ "${candidate##*/}" = "${current}" ] || continue
    fi
    opened="" closed=""
    IFS= read -r opened <"${opened_file}" || :
    [ ! -f "${candidate}/closedAt" ] || IFS= read -r closed <"${candidate}/closedAt" || :
    if [ "${opened}" -gt "${searched_at}" ]; then
      if [ -z "${next_open}" ] || [ "${opened}" -lt "${next_open}" ]; then next_open=${opened}; fi
    elif [ "${opened}" -ge "${found_opened}" ] && { [ -z "${closed}" ] || [ "${closed}" -ge "${searched_at}" ]; }; then
      found=${candidate##*/} found_opened=${opened} found_closed=${closed}
    fi
  done
  id=${found} closed=${found_closed}
}

# A window that a later one already follows must not become the current one again.
open_staged_window() {
  if [ -z "${next_open}" ]; then
    open_window_locked "${staged_at}"
  else
    create_window "${staged_at}"
    printf '%s\n' "${next_open}" >>"${LOOP_DIR}/marks/${id}/closedAt"
  fi
}

collect_all() {
  for STAGED_DIR in "${STAGED_ROOT}"/session*; do
    [ -d "${STAGED_DIR}" ] || continue
    staged_key=${STAGED_DIR##*/session}
    client=codex session_id=""
    case "${staged_key}" in
      .codex.*) session_id=${staged_key#.codex.} ;;
      .claude.*) client=claude session_id=${staged_key#.claude.} ;;
      .opencode.*) client=opencode session_id=${staged_key#.opencode.} ;;
      *) ;;
    esac
    case "${session_id}" in *[!a-zA-Z0-9_-]*) continue ;; *) ;; esac
    use_key "${staged_key}"
    if ! writable || ! acquire_lock; then continue; fi
    collect_staged
    release_lock
  done
}

last_staged_name() {
  last=""
  for entry in "${STAGED_DIR}"/*; do
    [ -f "${entry}" ] || continue
    last=${entry##*/}
    last=${last#*.}
    last=${last%%.*}
  done
  printf '%s' "${last}"
}

worker_task() {
  worker_action=$1
  worker_requested_id=${2:-}
  if [ -z "${session_id}" ] || ! writable || ! acquire_lock; then
    echo "worker のセッションまたは打刻の書き込み先を確認できません。" >&2
    return 1
  fi
  collect_staged
  id=$(current_window_unsafe) || id=""
  if [ "${worker_action}" = "--worker-start" ]; then
    if [ ! -f "${LOOP_DIR}/marks/${id}/worker" ] || is_window_closed "${id}"; then
      now=$(date +%s)
      close_window "${now}" || return 1
      create_window "${now}"
      touch "${LOOP_DIR}/marks/${id}/worker"
      printf '%s\n' "${id}" >"${CURRENT_FILE}.tmp.$$"
      mv "${CURRENT_FILE}.tmp.$$" "${CURRENT_FILE}"
    fi
    printf '%s\n' "${id}"
  else
    [ -n "${id}" ] && [ "${id}" = "${worker_requested_id}" ] && [ -f "${LOOP_DIR}/marks/${id}/worker" ] || {
      echo "現在の worker の担当 ID を指定してください。" >&2
      return 1
    }
    if [ "${worker_action}" = "--worker-finish" ]; then
      close_window "$(date +%s)" "${id}"
    elif ! is_window_closed "${id}"; then
      dir="${LOOP_DIR}/marks/${id}"
      head -c 4097 >"${dir}/.workerNote.$$" || return 1
      if [ "$(wc -c <"${dir}/.workerNote.$$")" -gt 4096 ]; then
        rm "${dir}/.workerNote.$$"
        echo "worker の記録は 4096 バイト以下で入力してください。" >&2
        return 1
      fi
      mv "${dir}/.workerNote.$$" "${dir}/workerNote"
    else
      return 1
    fi
  fi
  release_lock
}

case "${1:-}" in
  '' | -h | --help | --names) ;;
  *)
    [ -n "${GIT_COMMON}" ] || {
      echo "git のリポジトリを確認できないため、打刻しません。" >&2
      exit 0
    }
    ;;
esac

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
  --collect)
    collect_all
    ;;
  --feedback-note)
    [ "$#" -eq 1 ] || exit 2
    record_feedback_note
    ;;
  --worker-start)
    [ "$#" -eq 1 ] || exit 2
    worker_task "$1"
    ;;
  --worker-note | --worker-finish)
    [ "$#" -eq 2 ] || exit 2
    worker_task "$1" "$2"
    ;;
  --list)
    id=$(current_window_unsafe) || id=""
    for known in ${KNOWN_MARKS}; do
      file="${LOOP_DIR}/marks/${id}/${known}"
      [ -n "${id}" ] && [ -f "${file}" ] || continue
      while IFS= read -r epoch; do
        [ -n "${epoch}" ] && printf '%s %s\n' "${known}" "${epoch}"
      done <"${file}"
    done
    for entry in "${STAGED_DIR}"/*; do
      [ -f "${entry}" ] || continue
      staged=${entry##*/}
      name=${staged#*.}
      printf '%s %s\n' "${name%%.*}" "${staged%%.*}"
    done
    ;;
  --hook)
    client=${3:-claude}
    case "${client}" in claude | codex | opencode) ;; *) exit 0 ;; esac
    session_id=""
    field=""
    case "${2:-}" in
      "${SESSION_START}") field='.source' ;;
      pre-compact) field='.trigger' ;;
      session-end) field='' ;;
      *) exit 0 ;;
    esac

    value=""
    payload=""
    if [ "${client}" = opencode ]; then
      session_id=${GBP_OPENCODE_SESSION_ID:-}
      case "${session_id}" in
        ses_*) ;;
        *) exit 0 ;;
      esac
      [ "${2}" != pre-compact ] || value=${GBP_OPENCODE_COMPACTION_REASON:-}
    elif command -v jq >/dev/null 2>&1; then
      payload=$(cat 2>/dev/null) || payload=""
      if [ -n "${payload}" ] && [ -n "${field}" ]; then
        value=$(printf '%s' "${payload}" | jq -r "${field} // empty" 2>/dev/null || printf '')
      fi
    fi
    [ "${client}" = opencode ] || [ -n "${payload}" ] || exit 0
    if [ "${client}" = "codex" ]; then
      session_id=$(printf '%s' "${payload}" | jq -r 'select(.subagent == null) | .session_id | strings' 2>/dev/null || printf '')
      transcript=$(printf '%s' "${payload}" | jq -r '.transcript_path | strings' 2>/dev/null || printf '')
    elif [ "${client}" = "claude" ]; then
      session_id=$(printf '%s' "${payload}" | jq -r '.session_id | strings' 2>/dev/null || printf '')
    fi
    select_current_file
    [ -n "${session_id}" ] || exit 0
    if [ "${client}" = "claude" ] && [ "${2}" = "${SESSION_START}" ] && [ -n "${CLAUDE_ENV_FILE:-}" ]; then
      printf 'export GBP_CLAUDE_SESSION_ID=%s\n' "${session_id}" >>"${CLAUDE_ENV_FILE}" 2>/dev/null || :
    fi

    can_write=0
    if writable; then
      can_write=1
      if [ -d "${STAGED_DIR}" ] && acquire_lock; then
        collect_staged
        release_lock
      fi
    fi
    id=$(current_window_unsafe) || id=""
    if [ "${can_write}" -eq 1 ] && [ -n "${id}" ] && ! is_window_closed "${id}"; then
      record_codex_transcript "${id}"
    fi
    if [ "${2}" = "session-end" ]; then
      if [ "${can_write}" -eq 0 ]; then
        stage_mark closedAt
      elif [ -n "${id}" ] && acquire_lock && [ "$(current_window_unsafe || :)" = "${id}" ]; then
        close_or_stage "$(date +%s)"
      fi
      exit 0
    fi

    if [ "${client}" = opencode ] && [ "${2}" = "${SESSION_START}" ]; then
      if [ "${can_write}" -eq 1 ]; then
        if acquire_lock; then
          id=$(current_window_unsafe) || id=""
          if [ -z "${id}" ] || is_window_closed "${id}"; then
            open_window_locked "$(date +%s)"
          fi
          release_lock
        fi
      elif [ "$(last_staged_name)" = closedAt ] ||
          { [ ! -f "${CURRENT_FILE}" ] && [ -z "$(last_staged_name)" ]; }; then
        stage_mark openedAt
      fi
      exit 0
    fi

    rotate=0
    case "${2}" in
      "${SESSION_START}")
        for ending in ${ROTATING_SOURCES}; do
          [ "${value}" = "${ending}" ] && rotate=1
        done
        if is_window_closed "${id}"; then
          rotate=1
        fi
        ;;
      pre-compact)
        if [ "${value}" = "manual" ]; then
          if [ "${client}" != opencode ] || [ -n "${id}" ] || [ -n "$(last_staged_name)" ]; then
            rotate=1
          fi
        fi
        ;;
      *)
        # 知らないフックからは窓を回さない。開くべきかどうかを判断できない以上、
        # 回さないほうが安全（回し損ねた作業は次の打刻で拾えるが、誤って回すと 1 つの
        # 作業が 2 窓に割れて元に戻せない）。
        ;;
    esac

    if [ "${can_write}" -eq 0 ]; then
      case "$(last_staged_name)" in
        '') [ -f "${CURRENT_FILE}" ] || [ "${2}" != "${SESSION_START}" ] || rotate=1 ;;
        closedAt) [ "${2}" != "${SESSION_START}" ] || rotate=1 ;;
        *) [ "${2}" != "${SESSION_START}" ] || [ "${value}" = clear ] || rotate=0 ;;
      esac
      [ "${rotate}" -eq 0 ] || stage_mark openedAt
      exit 0
    fi
    if [ "${rotate}" -eq 1 ] || { [ "${2}" = "${SESSION_START}" ] && [ ! -f "${CURRENT_FILE}" ]; }; then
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
