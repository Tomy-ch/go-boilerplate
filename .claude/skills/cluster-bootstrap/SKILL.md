---
name: cluster-bootstrap
description: >-
  Set up, resize and wind down an agent cluster for this repository — one lead session (統括) plus several worker sessions, each a separate Claude Code window in its own git worktree, splitting work that would otherwise queue up in one window. Use it when the user wants to start, grow, shrink or close a cluster — 「クラスタを立ち上げて」「worker を増やして」「worker を畳んで」「窓を片付けて」. It hands each window the skill to load next. Do NOT use it for the lead's day-to-day running (`cluster-lead`), for how a worker implements and reports (`cluster-worker`), or for one session working one issue (`impl-issue`).
---

# Cluster Bootstrap

The entrance to running several sessions as one cluster: it sets the cluster up, tells each window
which skill to load next, and closes the cluster at the end. The daily running lives elsewhere — the
lead's in `/cluster-lead`, a worker's in `/cluster-worker`. Rules owned by `AGENTS.md`, the ADRs and
the other skills are pointed at, not restated.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

Everything shown to the user is written in Japanese, and so is every message between windows.

## Contract

| | |
| --- | --- |
| **Owns** | Number and names of workers, their worktrees, the first brief, the owner's standing answers, how windows talk, opening the lead's ledger, the wind-down |
| **Never** | Assigns work beyond the first round (`/cluster-lead`) / implements (`/cluster-worker`) / switches branches in the owner's main checkout |
| **Starts when** | The user asks to start, grow, shrink or close a cluster |
| **Stops when** | A window has not answered during wind-down — nothing is removed until every one has |

## Who holds what

| Role | Holds |
| --- | --- |
| Owner (the human) | Policy, architecture and domain decisions; everything under `permissions.deny` (tags, release and hotfix lines, branch deletion, repository settings); the manual Development sidebar link; the standing answers (§2) |
| Lead | Assignment, plan approval within what the owner delegated, the first cut on whether a decision goes to the owner, the merge queue, the ledger, collecting know-how |
| Worker | Implementation, tests, arranging reviews, commits, its own feature branch and PR, runtime verification, chasing CI, taking the base in |

## Which window loads what, and when

| Window | First | Afterwards |
| --- | --- | --- |
| Lead | This skill | `/cluster-lead` once setup is done, and again after every `/compact` |
| Worker | `/cluster-worker`, before any work | The skill that owns each step (`/impl-issue`, `/commit`, `/submit-pr`, …), inside the flow `/cluster-worker` describes. Reload `/cluster-worker` after every `/compact` |

A window that starts without its skill falls back to the single-session defaults — ask the owner,
carry on to the merge — and in a cluster both are wrong.

## 1. Setup

### 1.1 Number and names

- **Count the streams of work that can really move in parallel**, and bundle work that touches the
  same files or mechanism into one window (`cluster-lead` §2). Extra windows idle; too few serialize.
- **DB slots cap it.** Every worker that touches a database holds one; the pool size and the leases
  in use are in `docs/maintenance/db-worktree-pool.md` and `make ai-slot-status` (read its log).
- **Load bands shift with it.** The band is derived from the number of worktrees on the host, not of
  active windows (`repo-ops` §19). Read `make load-status` before promising anyone local gates.
- The lead's own attention — the merge queue and the signals — is a limit too.
- Names are 「統括」 and 「worker1」, 「worker2」, …; a worktree is named after its window.
- **Settle the first assignment here**, by `cluster-lead` §2, because the brief needs it. When the work is
  existing PRs or issues, show the owner the list first, and ask whether PRs opened by automation
  (`auto/*`, Dependabot) are included.

### 1.2 Worktrees

The lead works in a worktree of its own as well; the main checkout is the owner's desk. If this window is
not in one, create it first, have the owner start the lead window there with `/cluster-bootstrap`, and do
the rest of the setup in that window — answers collected here would stay behind. Each worker's
worktree starts detached at the tip of the active release line, and the worker cuts its branch when it
receives an assignment (`cluster-worker` §2).

```sh
ROOT=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git fetch origin "$BASE"
git worktree add --detach "$ROOT.worktrees/<name>" "origin/$BASE"
```

- **During a hotfix, ask the owner for the base** — the resolver does not name a hotfix line
  (`AGENTS.md`, *Git Rules for AI Agents*).
- **Work that continues an existing PR does not get a fresh detached worktree.** Look for the branch in
  `git worktree list`: git refuses to check one branch out twice, and the plan and run record are in the
  `tmp/` of the worktree that holds it. If one holds it, that is the worker's worktree; if that is the main
  checkout or a worktree another session is using, ask the owner to free the branch. If none does, add
  one on the branch: `git fetch origin <branch>`, then `git worktree add "$ROOT.worktrees/<name>" <branch>`.
- Do not lease a DB slot here. The worker leases one immediately before its first DB-backed command
  (`impl-issue`, Step 2).

### 1.3 Open the ledger

The lead keeps one file, `tmp/cluster/ledger.md` in its own worktree, and appends with timestamps.
Per-run state belongs in the ignored `tmp/` (ADR-0009 (long-running-agent-state)).

| Section | Contents |
| --- | --- |
| 担当 | Window, worktree, branch, issue and PR, state |
| 常設の答え | Each §2 row the owner answered, verbatim |
| 合図 | Window, the event it waits for, what it starts afterwards |
| 決定 | Each decision and where it came from |
| 未決 | Each question waiting for the owner, and what it blocks |
| 所有者の段 | Manual steps handed to the owner, and their outcome |

### 1.4 Ask for the standing answers

Ask the owner about each §2 row marked **standing answer**, with `AskUserQuestion`. Do not ask about the
other rows. A call holds four questions, so group the rows by subject — plan, reviews, merge and close;
branch and commits; the PR; review scopes, comments, base merges, release — and list in each question
exactly which rows it covers. The options are the table's candidate, 「毎回聞く」, and an alternative where
the table names one. Record **the row together with the full text of the chosen option**, plus anything
the owner added; "recommended" alone means nothing once pasted into another window. A row left
unanswered is not a standing answer: that question goes up to the owner each time it comes up.

### 1.5 Start the windows and hand over the first brief

**The owner starts each window at the root of its worktree, names it with `/rename`, and pastes
the brief.** This is not a courtesy. A message from another session carries no user authority, so a standing answer that only
the lead relayed would not authorize anything; pasted by the owner, it is the owner's own instruction.
The lead prepares one block per worker, with the worktree path above it:

```text
/cluster-worker
宛先: worker<N>
担当: <issue の URL か作業> / worktree: <パス> / ベース: <線>
前の作業の記録: <計画と run record のパスと、承認済みかどうか。新規なら「無し」>
進め方: <impl-issue の review / issue / flow / plan の各モード | 既存 PR の仕上げ（review / issue / flow のモード） | トリアージだけ>
所有者の常設の答え: <§2 のうち所有者が答えた行を原文で。無ければ「無し」>
この窓だけの指示: <無ければ「無し」>
報告先: 統括
```

Later assignments travel as messages from the lead. **A changed or added standing answer does not** —
the owner pastes it into each window it concerns, and the lead updates the ledger.

### 1.6 How windows talk

- Use Claude Code's cross-session messages. Look the name up in the list of live sessions first, and
  address a reply to the `from` of the message received.
- Make the first line carry the point. Worker to lead: 「#<PR か issue>（worker<N>）: <要件>」.
- If a message cannot be delivered, ask the owner to paste it into that window.
- **Never write a session name or ID into a PR, an issue, a commit or a document**, except in the
  attribution lines the harness itself requires.

With setup done, load `/cluster-lead`.

## 2. The owner's standing answers

Several skills, and `AGENTS.md`, ask the user something at a fixed point. Asked in a worker window,
each question reaches the owner separately and the window sleeps until it is answered. In a cluster
the owner answers once and the answer travels in the brief. **The rules do not change; only when the
answer is given does.**

- **Standing answer** — ask the owner at 1.4. The candidate in the table is what to recommend.
- **Lead** — the worker asks the lead and goes on with the lead's answer.
- **Owner** — always raised to the owner through the lead, even if a standing answer seems to fit.

| Where | Question | In a cluster |
| --- | --- | --- |
| `impl-issue` Step 0 | The four modes, and the count shown before filing many issues | Lead (modes in the brief) |
| `impl-issue` Step 2 | Which task an ambiguous resume belongs to | Lead |
| `impl-issue` Step 2 | The instruction names another release line; a hotfix is open | Owner |
| `impl-issue` Step 3 | Plan approval | Standing answer: the lead approves a plan whose files all sit in the default directories of *AI Modification Scope* and which has no open finding about design. Every other plan: owner |
| `impl-issue` Step 4 | A trip-wire marked Halt | Owner |
| `impl-issue` Step 7, `submit-pr` Step 1 | Which reviews to run | Standing answer: both `/impl-review` and `/test-review`, before the push. (Alternative to offer: the lead chooses from the worker's estimate per skill) |
| `impl-issue` Step 7 | A fix that changes the design | Owner |
| `impl-issue` *Seams* | Whether to compact at the PR seam | Not asked. Write the run record and continue (`cluster-worker` §8) |
| `impl-issue` Step 8 | Runtime verification cannot run: hold the merge, or add an integration test | Lead |
| `impl-issue` Step 8 | The merge itself | Standing answer: the worker stops at 「merge 可」 and the lead merges after `cluster-lead` §4 |
| `impl-issue` Step 9 | Closing an issue that is still open after the merge | Standing answer: the lead closes it when the report judged it complete |
| `impl-issue` Step 2 | Releasing the DB slot and the worktree | Standing answer: during wind-down (§4), once the PR is merged and the records are copied out |
| `commit` Step 1 | The branch's PR is already merged | Standing answer: cut a new branch from the active release line |
| `commit` Step 4 | The grouping | Standing answer: commit with the worker's grouping |
| `commit` Step 5, Step 6 | Rolling back a commit; a hook that rewrote tracked files | Lead |
| `submit-pr` Step 2 | The base of a new PR | Standing answer: the active release line, except during a hotfix |
| `submit-pr` Step 2 | This branch's PR is merged or closed | Lead |
| `submit-pr` Step 5 | Title, body, opening the PR, pushing further commits to it | Standing answer: the worker does these on its own feature branch |
| `submit-pr` Step 5 | Draft or not, and marking a draft ready | Standing answer: open it ready; mark a draft ready before 「merge 可」 |
| `submit-pr` Step 5 | An issue link and the automatic close it causes | Standing answer: link an issue whose acceptance conditions are all evidenced; otherwise a plain reference |
| `submit-pr` Step 7 | The scope or the automatic close changed after approval | Lead |
| `submit-pr` Step 7 | The manual Development sidebar link | Owner (there is no API path) |
| `submit-pr` Step 9 | A review after the PR | Standing answer: none, the reviews ran before the push |
| `impl-review` Step 0 | Scope and reviewer model | Standing answer: the diff against the PR's base; the skill's automatic model choice |
| `impl-review` | A lower-tier finding looks more urgent than a higher one | Lead, with both shown |
| `impl-review` Step 4 | A destructive runtime check | Owner |
| `impl-review` Step 6 | Posting findings to the PR | Standing answer: `--no-comment`; the record goes into the PR body |
| `test-review` First Step | Scope | Standing answer: the diff against the PR's base |
| `settle-comments` Step 0 | Scope and apply mode | Standing answer: the files changed against the PR's base, with `--apply`. A relocation it only reports goes to the lead |
| `resolve-merge` Step 6 | Commit and push a fully resolved merge | Standing answer: yes, on the worker's own feature branch |
| `AGENTS.md` *Conflicting Authority* | Two authorities disagree; an override has a precedent | Owner, every time |
| `AGENTS.md` *Git Rules for AI Agents* | Push after an amend; rebase, squash or force push; a plain cross-repository link | Owner, every time |
| `AGENTS.md` *Installing Things* | Any install | Owner |

- A standing answer holds only in the cluster it was given for. **A single session outside a cluster
  asks as the original skill says.**
- A question that is not in the table goes to the lead, who decides whether it goes up
  (`cluster-lead` §3).

## 3. Growing and shrinking

- **Grow**: repeat 1.2 and 1.5 for the new windows and add their ledger rows.
- **Shrink**: hand unfinished work to another window, or write the PR's state into the ledger, then
  follow §4 for that window.

## 4. Winding down

Removing a worktree deletes its ignored `tmp/` as well — plans, run records, review output — and
nothing brings that back. A worktree whose own PR merged long ago may still hold another task's records.

1. **Ask every live window**, busy or idle: show the list of worktrees to be removed and ask whether
   anything in them must be kept. **Remove nothing until all have answered.**
2. Ask for know-how in the same round (`cluster-lead` §9). It is lost when the window closes.
3. Tell each worker to run its cleanup (`cluster-worker` §9). **The worker retires its own worktree**
   with `make ai-slot-release`, because that target must run inside the worktree it removes. A worktree
   whose work was taken over from elsewhere has no window of its own: list it for the owner.
4. If the owner did not give the standing answer for releasing, stop before step 3 and give the owner
   the list instead.
5. Close the ledger row with a timestamp. Deleting the branches and closing the windows are the
   owner's: branch deletion is denied to agents.

The lead's worktree goes last, and only after the owner has the ledger's open items.

## Definition of Done

- Each worker has a worktree and a brief the owner pasted, and each window knows its next skill.
- The ledger holds its sections, with the standing answers verbatim.
- For each retired worktree: every window answered, the records were copied, and the worker reported.
