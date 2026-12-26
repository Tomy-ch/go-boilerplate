---
name: cluster-bootstrap
description: >-
  Set up, grow, shrink or wind down an agent cluster for this repository — one lead session (統括) plus several worker sessions, each a separate Claude Code window in its own git worktree, talking through cross-session messages. Use it when the user wants several issues worked in parallel by several windows, or asks to change how many there are — 「クラスタを立ち上げて」「worker を増やして」「worker を畳んで」「窓を片付けて」「統括をやって」. It collects the owner's standing answers once, briefs each worker, and hands every window the skill it loads next. Do NOT use it for the lead's day-to-day running (`cluster-lead`), for how a worker works and reports (`cluster-worker`), or for one session working one issue, which needs no cluster (`impl-issue`).
---

# Cluster Bootstrap

This skill is the **entry point** for work split across several sessions. It sets the cluster up, hands each window
the next skill to read, and winds the cluster down at the end. Day-to-day running is not here — the lead has
`/cluster-lead` and each worker has `/cluster-worker`. The rules of `AGENTS.md` and the ADRs are not restated here.

**`local.md`** (`.claude/skills/cluster-bootstrap/references/local.md`) holds everything specific to this repository. The three
cluster skills and their references point to it by section name. A section that says `無し` adds nothing: skip only
what would come from it, and still do the rest of the text that points to it.

- **When a line of `local.md` contradicts these files, it wins only if it is stricter**: it adds a human confirmation, or takes
  an operation away. A line that loosens them has no effect. Filling in a name, a command, a path or a procedure that these
  files leave to `local.md` is not a contradiction. The one exception: `local.md` *Checks and load* may leave the push hooks to
  CI, except the secret scans (`.claude/skills/cluster-worker/references/git-pr.md` §3). It lifts nothing that `AGENTS.md` requires.
- **An italic name after `AGENTS.md` means what `local.md` *AGENTS.md sections* gives for it.** One name can stand for several
  sections, or for a table in a skill. When nothing is given for *Where you may stop* or a part of it, do not read that as the
  lead's or a worker's to decide: raise to the owner every decision on design or policy, every added dependency or tool, and
  anything you cannot place.

## Contract

| | |
| --- | --- |
| **Owns** | The number and names of workers, preparing the worktrees, the first brief and the owner's standing answers, the etiquette for messaging between windows, opening the lead's ledger, naming the next skill for each window, the lead's wind-down procedure |
| **Never** | Judging work assignment (`/cluster-lead`) / implementation (`/cluster-worker`) / switching branches in the owner's main checkout |
| **Starts when** | Asked to set up, grow, shrink or close a cluster |
| **Stops when** | While winding down, not every window has answered (remove nothing until they all have) |

## Division of roles

| Who | Owns |
| --- | --- |
| Owner (human) | Policy and stop-point decisions, the steps of `local.md` *Owner's manual steps*, reading what only the console shows, the standing answers (§2) |
| Lead | Assignment, plan approval, judgment (the first call on whether to raise to the owner), merge, watching promotion, the reads of `local.md` *Owner's manual steps*, arranging the owner's manual steps, records, collecting know-how |
| Worker | Implementation, tests, arranging reviews, commit, push and opening the PR, chasing the PR's CI, taking in the release line (resolving conflicts) |

- Agents (the lead and workers alike) do not do what `local.md` *Owner's manual steps* leaves to the owner, and do not cross a
  trip-wire. When they
  hit one, they stop and raise it to the owner (`AGENTS.md` *Trip-wires*).
- The rule that a worker asks the lead instead of the owner is owned by `/cluster-worker` §4.

## Which window reads which skill, and when

| Window | Reads first | Afterwards |
| --- | --- | --- |
| Lead | This skill (when setting up, growing, shrinking or closing) | End setup by invoking `/cluster-lead` (1.8) and run the cluster with it from then on. Invoke it again after every /compact |
| Worker | `/cluster-worker` (the startup line in 1.3 loads it, before the first task) | For each assignment, invoke the skill that owns the work (`/impl-issue`, `/commit`, `/submit-pr` and others) inside the flow of `/cluster-worker`. Read it again after every /compact |

When a window starts working without reading its skill, its role boundaries fall back to the single-window defaults
— and the single-window defaults are "ask the owner" and "go all the way to merge", both of which are wrong in a
cluster.

## 1. Setting up

### 1.1 Number and names

- **Set the number by the number of work streams that can proceed in parallel.** Bundle work that touches the same
  files or mechanisms into the same window (`/cluster-lead` §2.2). More windows than streams create idle waiting;
  fewer create serial waiting.
- **Local load sets the ceiling** (one heavy check and one Codex run at a time per window. `/cluster-worker` §6).
- The lead's attention (the merge queue and the signals) also limits the number.
- **Prefix window names with the abbreviation of the repository** (`local.md` *Names*): `<略称>-統括` for the lead and `<略称>-worker<N>` for a
  worker. Several clusters can run on one machine, and bare names then collide. Inside a message, "worker<N>" is enough.

### 1.2 Where the lead works, and the workers' worktrees

- **The lead also works in its own worktree.** The owner's main checkout is the owner's workplace; do not switch
  branches there (checking out a protected branch is a trip-wire). The only thing you may run from the main checkout is
  `git worktree add`.
- **At startup, place each worker's worktree detached at the head of the live release line.** The worker cuts the
  working branch at assignment time (step 1 of `/cluster-worker` §2). Keep one way of cutting it.

The lead runs the following from its own worktree. `local.md` *Workspace* has the place of the worktrees and what to prepare
in a new one. Against the main checkout, run nothing but fetch and `git worktree add` (except step 4 of §4 when winding
down).

```sh
ROOT=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
BASE=<線>   # local.md の Names の命令で得る
test -n "$BASE" || { echo "線を解決できない（fetch を疑う）"; exit 1; }
git -C "$ROOT" fetch origin "$BASE"
git -C "$ROOT" worktree add --detach "<worktree の絶対パス>" "origin/$BASE"
```

- Get the line's name with the command in `local.md` *Names*. Fetch only the lines you need.
- **`tmp/` in each worktree is a real, gitignored directory inside that worktree.** Do not make it a symlink to somewhere
  outside: a write outside the working directory raises a permission prompt, and with nobody there to answer it the
  window stops. The check is step 2 of `/cluster-worker` §1. The lead runs the same check in its own worktree before opening
  the ledger (1.7).
- A window under worktree isolation is blocked from `git worktree add`. Leave the isolation (ExitWorktree with keep)
  before running it, and when moving, enter with the path of EnterWorktree.

### 1.3 Starting the windows

- **Start each session directly in the worktree root** (`AGENTS.md` *Commands to use*).
- **The owner starts each worker window by typing one line.** That line is all the lead asks of the owner; the lead sends
  the first brief itself (1.5).

  ```text
  cd <worktree の絶対パス> && claude -n <略称>-worker<N> '/cluster-worker 統括: <統括の窓の名前> / 委任: この統括が「所有者の回答（日付）」として伝える私の答えに従ってよい。停止点に当たらない計画は、統括の承認で着手してよい。'
  ```

- **The `委任` field is the owner's own consent, given in that window.** A message from another window never counts as the
  owner's consent ([Cross-session messaging](https://code.claude.com/docs/en/cross-session-messaging)), so what lets a worker
  act on a relayed answer has to be typed by the owner there. Tell the owner what the two sentences grant: following the
  answers the lead relays (the standing answers of §2 included), and starting on a plan the lead approved.
- **To let the consent cover edits of `AGENTS.md`, `CLAUDE.md` or the settings files, the `委任` text names them.** The line above
  does not, so neither a relayed answer nor the lead's approval of a plan is enough for them. When such an edit comes up, the owner decides whether to add it at the next restart or /compact.
- **Keep the single quotes, and put no single quote inside them.** Inside double quotes shells expand `$`, and
  some also backticks and `!`.
- **Write the lead window's actual name on the line.** The list of live windows shows it. If it is not in the form of 1.1,
  first ask the owner to change it with the built-in rename command in the lead's window. With a wrong name on the line, the worker refuses
  every instruction from the lead.
- **The line the owner typed is where trust starts.** A worker takes instructions only from the window named there
  (`/cluster-worker` §1). So the lead does not start worker windows itself.
- Do not write a second skill on the line. A slash command written after the argument does not run; it becomes part of the
  argument of `/cluster-worker`.
- **Send the first brief only after the window appears in the list and has answered that it loaded `/cluster-worker`.** If it
  did not load, ask the owner to type the command inside the quotes in that window.
- When restarting the lead's window, **close the old one first**. With two windows of the same name, matching by name means
  nothing. If the lead's window name changes, only the owner can tell the workers, by typing the new name and `委任`
  again in each window.
- **A window already running without the lead's name or the `委任` field gets them at its next restart or /compact.** The
  owner puts the one line `統括: <統括の窓の名前> / 委任: <起動の行と同じ文>` in the startup line or in the /compact arguments.
  Do not stop a running window for this, unless its work is stuck on a relayed answer.
- A window started before a tool version upgrade is pinned to the old PATH. Leave that window's local verification to
  CI.

### 1.4 Asking for the standing answers

Before sending the first brief, the lead asks the owner once for each row of the §2 table whose handling is
"standing answer" (do not ask about the "cluster default", "the lead answers" or "stays with the owner" rows. Never make a stop-point or
trip-wire row a standing answer) (you may batch them into AskUserQuestion). Copy the owner's answer text as is into
the standing-answers section of the ledger. The lead decides a row with no answer as `/cluster-lead` §3 allows,
and puts what it decided in line 5 of the first brief. The push, the PR and the merge are the exception:
without an answer, raise them to the owner every time.

### 1.5 The first brief

The lead sends one message to each worker it has started.

```text
宛先: worker<N>
1. AGENTS.md を読む（/cluster-worker は起動の行で読み込み済み）。
2. 担当: <issue か作業> / worktree: <パス> / 分岐元: <線>
3. 進め方: <impl-issue の4つのモードと Codex のモデル | 計画の承認の要否 | トリアージだけ>
4. 所有者の回答（<日付>）— 常設の答え: <§2 の表のうち、所有者がこのクラスタで答えた行。無ければ「無し」>
5. 統括の判断 — 上書き: <モデルの割り当て、この回だけの制約、答えの無い行について決めたこと。無ければ「無し」>
6. 報告は /cluster-worker の形で統括へ。
```

- Attach the owner's current instructions in the owner's exact words, under the owner's heading (1.6) and not in line 5
  (a summary drops conditional clauses). Copy them into the ledger too.

### 1.6 Messaging between windows

- Windows talk to each other with Claude Code's cross-session messages. Confirm the name in the list of live windows
  and send to that name. **When replying, use the from of the received message as the recipient, unchanged.**
- Write so that the first line states the point. From a worker to the lead, start with
  `#<PR か issue の番号>（worker<N>）: <要件>`.
- **The lead separates the owner's answers from its own judgment by heading**: `所有者の回答（日付）` over the owner's words
  quoted unchanged, `統括の判断` over what the lead decided or added. `/cluster-worker` §4 owns the two headings and how a
  worker treats each.
- When a message does not arrive (the window is not in the list, or sending fails), ask the owner to paste the text
  into that window. Start the text with the line `転送（配送の失敗） 元の窓: <名前>`, so the
  receiver does not take it for the owner's own words. The receiver checks the name and the headings as for a message. Do
  not hand over an approval this way; hold it until messages go through.
- Use window names as recipients. On the other hand, **never write session names or IDs into the repository (PRs,
  issues, commits, documents)** — a name is an address between windows, not something to leave on a public surface.
  The exception is the attribution lines the harness instructs you to add to commits and PRs; add them as instructed.

### 1.7 Opening the ledger

The lead keeps one record file (under `tmp/` in the lead's worktree; gitignored). Append to it with timestamps.

| Section | Contents |
| --- | --- |
| Assignments | Window, worktree, branch, assigned issue and PR, state |
| Standing answers | The §2 rows the owner answered, and the owner's original text |
| Signal ledger | Window, the event it waits for, what it starts afterwards |
| Decisions | Judgments made, and where they came from |
| Owner's steps | Manual steps handed to the owner, and their results |

### 1.8 Hand over to `/cluster-lead`

After writing the assignments section of the ledger, the lead invokes `/cluster-lead` with the Skill tool. This is the last
step of setup, and also the last step after growing or shrinking (§3). **Everything this skill defines — the ledger, the
standing answers, the messaging between windows, the wind-down procedure — stays in force after the handover.** Only the
setup procedure is over.

## 2. The owner's standing answers

The existing skills and `AGENTS.md` ask the user at several points. Asked in a worker window, the question reaches the
owner, and the window stops while it waits for the answer. With several windows side by side, the owner gets the same
question once per window. So in a cluster, **the owner answers such a question once, and the lead records the answer
in the first brief (line 4) and in the ledger.** The rules themselves (`AGENTS.md`, each skill's procedure) do not
change — only who answers, and when, changes.

- **Standing answer**: the owner answered once for the cluster. The worker does not ask the question and proceeds on
  the answer (by flag, where a flag can carry it).
- **Cluster default**: these skills set it. The lead does not ask the owner for it, and the worker follows it without a row
  in line 4. If the owner gave this cluster a different answer, that answer wins; the lead puts it in line 4 and the ledger.
- **The lead answers**: the worker puts the question to the lead and proceeds on the lead's answer.
- **Stays with the owner**: raise it to the owner through the lead.

| Skill and step | Question | Handling in the cluster |
| --- | --- | --- |
| `/impl-issue`, confirming the modes | The modes and the Codex model | The lead answers (line 3 of the first brief) |
| `/impl-issue`, approving the plan | Plan approval | The lead answers (for every plan). Stays with the owner only when the plan hits a stop point |
| `/impl-issue`, implementing | A trip-wire that stops the work | Stays with the owner |
| `/impl-issue`, the review, and `AGENTS.md` *Review arrangement* | Which review skills to run | Cluster default: `/cluster-worker` §5 |
| `/impl-issue` *Seams* (the PR seam) | Whether to compact once the PR is open | Standing answer: do not ask. Write the run record and continue (`/cluster-worker` §8) |
| `/impl-issue`, from the PR to the merge | Handling a failed gate | Standing answer: the worker reads the cause and fixes it |
| `/impl-issue`, from the PR to the merge | The merge itself | Standing answer: the worker does not merge; it returns `merge 可`, and the lead merges after the checks in `/cluster-lead` §4 |
| `/commit`, the pre-flight checks | The current branch's PR is already merged | Standing answer: cut a new branch from the release line |
| `/commit`, proposing the grouping | Approval of the grouping | Standing answer: commit on the worker's proposal and write the grouping in the report |
| `/commit`, executing each commit | How to back out of a failure | The lead answers |
| `/commit`, the verification at the end, where it has one | (Not a question) running the whole hook suite at once | Cluster default: not run; CI runs the checks (`/cluster-worker` §6). `local.md` *Checks and load* sets whether each commit runs the hooks (`.claude/skills/cluster-worker/references/git-pr.md` §2) |
| `/impl-review`, confirming the scope | Scope, reviewer model, Codex model | Standing answer: the scope is the diff against the release line (for a response round, `<last-reviewed-commit>...HEAD`), the model follows `.claude/skills/cluster-worker/references/review.md` §2, and the Codex model is passed with `--codex-model` |
| `/test-review`, resolving the scope | Scope, Codex model (there is no reviewer-model question) | Standing answer: the scope is the diff against the release line (same as above for a response round), and the Codex model is passed with `--codex-model` |
| `/submit-pr`, the review gate before the push | The offer of a pre-push review | Standing answer: the review is done before push (`/cluster-worker` §2), so proceed. `local.md` *Reviews* may instead have the draft PR opened before the review; then proceed without it. Where that section sets no time, the review comes first. Either way both reviews are finished before `merge 可` |
| `/submit-pr`, detecting the PR and its base | The base of a new PR | Standing answer: the live release line |
| `/submit-pr`, detecting the PR and its base | This branch's PR is MERGED or CLOSED | The lead answers |
| `/submit-pr`, confirming with the user | Approval of the title, body and push (both when opening a new PR and when pushing a CI fix or similar to an existing PR) | Standing answer: the worker pushes to its own feature branch and opens or updates the PR |
| `/submit-pr`, confirming with the user | Whether to open the PR as a draft | Standing answer: always open it as a draft. The lead turns it ready right before the merge (`.claude/skills/cluster-lead/references/merge-queue.md` §2.3) |
| `/submit-pr`, the review after the PR | The offer of a post-PR review | Standing answer: do not run it (the review is done and recorded in the body). When `local.md` *Reviews* has the draft PR opened first, the worker runs both reviews at this point (`/cluster-worker` §5) and records them in the body |
| `/impl-issue`, closing out | The hand-off comment after merge and closing the issue | The lead answers: when the lead reports the merge, the worker writes the hand-off comment. The lead closes the issue, following the verdict in the `merge 可` report (complete, partial, on hold) (`.claude/skills/cluster-lead/references/merge-queue.md` §3) |
| `/settle-comments`, confirming the scope | Scope and form of applying | Standing answer: pass `--apply` and the scope (files changed in the diff against the release line) as arguments |
| `AGENTS.md` *Stop points* | Pushing to an existing PR after amend, and every other stop point | Stays with the owner |

- The first column names a step by what it does, because step numbers differ between repositories.
- The rows of `local.md` *Rows added to the standing answers* are part of this table. A row there can also turn on a stricter
  rule for publishing, the merge, the choice of reviews, plans, the delegation or closing issues. `.claude/skills/cluster-bootstrap/references/stricter-rules.md`
  says what each one changes.
- Pass a flag (`--apply`, `--codex-model`) only to a skill that takes it. Where `AGENTS.md` asks for a confirmation before
  writing, the flag does not replace it; put that question to the lead.
- **During a hotfix, the base of a new branch or a new PR stays with the owner**, whatever the rows above say. The lead gives the
  answer as the 分岐元 of the assignment, and the worker uses that base for the branch, the PR and what it takes in,
  in place of the base that the called skills resolve by themselves (`/resolve-merge` takes it as `--base`).
- **A standing answer is effective only inside the cluster where the owner gave it.** Any standing-answer row that lines 4 and 5 of
  the first brief do not list goes to the lead.
- **A single window outside any cluster asks as the original skill's procedure says.** Do not carry standing answers or
  cluster defaults
  into a single window.
- When the owner revises an answer, the lead relays it to every worker in the original words and corrects the ledger.

## 3. Growing and shrinking

- **Growing**: repeat 1.2, 1.3 and 1.5 for each window you add. Add a row to the assignments section of the ledger.
- **Shrinking**: wind down with §4. Hand the in-progress work to another window, or write the PR's state into the
  ledger before winding down.
- End either one with 1.8.

## 4. Winding down (the lead's procedure)

Removing a worktree also deletes the gitignored `tmp/` inside it (plans, review records, Codex output), and it cannot
be restored. Even a merged, long-unchanged worktree may be the record store for some other work.

**After a merge, one finished assignment is cleaned up by steps 3 and 4 alone**, and `merge 済` stands for the instruction of step 3. The
report of the window that used the worktree is enough. When another window's records are in it, or it is not known whose they are, do
step 1 first. A wind-down takes every step.

1. **Query every live window** (busy and idle alike). Show the list to be removed and ask "is there any record you
   want to keep here?". **Remove nothing until every window has answered
   and each record it wants kept is copied and checked (`/cluster-worker` §10 step 1).**
2. In the same round, ask for know-how collection (`/cluster-lead` §9). When a window closes, the know-how in its
   context is lost.
3. **Instruct each worker to do the pre-cleanup steps.** `/cluster-worker` §10 owns the procedure. The worker does not invoke this skill.
4. On receiving the report, the lead removes that worker's worktree from its own worktree. Keep it while its PR is open, while it
   holds a commit that is not on the line or an uncommitted change, or while a window or a terminal is in it: a window leaves by moving to its next
   worktree, or the owner closes it. Remove only on one of these two reports:
   - `退避完了（<写した先>）`: **first look at the copy with `ls -A <写した先>`. If it is empty or missing, do not remove the
     worktree**; return it to the worker.
   - `保存対象なし`: there is no copy to look at.

   Any other report (waiting for permission, a failed copy) means the records are not safe yet.

   Then follow `local.md` *Workspace*. It has the command that removes the worktree, says what to do when the command refuses, and
   says whether the branch is deleted too. Whatever it says, the only things that may be lost are untracked tool workspaces (such
   as those in `local.md` *Steps added to the cleanup*) and a `tmp/` that passed the check above (its copy is there, or it was
   reported as `保存対象なし`). If anything else remains, do not remove the worktree; return it to the worker. When that section gives no command, keep the
   worktree and ask the owner; step 5 waits until the worktree is gone.
5. Remove the row from the assignments section of the ledger and write the time it was wound down.

## Definition of Done

- Each worker has a worktree and a first brief, and each window has loaded its skill (the lead `/cluster-lead`, each
  worker `/cluster-worker`).
- The lead's ledger has the assignments, standing answers, signals, decisions and owner's steps sections.
- For each wound-down worktree, every window's answer, the copied records, and the worker's cleanup report are all in
  hand.
