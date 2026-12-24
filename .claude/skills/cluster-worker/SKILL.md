---
name: cluster-worker
description: >-
  How a worker session in an agent cluster works under the lead (統括): what it carries through itself (implementation, reviews, its own branch and PR, runtime verification, green CI), what it leaves to the lead (merge, decisions), and the 「merge 可」 report it hands over. Load it first in every worker window, right after the window starts and again after every /compact. Use on 「worker として着手」「merge 可を返す」「統括に判断を出す」「worktree を片付けて」. Requires a brief from `/cluster-bootstrap`. Do NOT use it in the lead window (`cluster-lead`), to set up or close the cluster (`cluster-bootstrap`), or for a single-session run (`impl-issue`).
argument-hint: '[最初の指示]'
---

# Cluster Worker

How a worker behaves under the lead. The lead's side is `/cluster-lead`; setup and the meaning of the
standing answers are `/cluster-bootstrap`. The steps of the work belong to the skills this one calls,
and the rules to `AGENTS.md` and the ADRs; neither is restated.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

Everything written to the lead, the owner or GitHub is in Japanese.

| File | Contents |
| --- | --- |
| `.claude/skills/cluster-worker/references/git-pr.md` | Branching in a reused worktree, pushing, the PR body, CI, taking the base in |
| `.claude/skills/cluster-worker/references/review.md` | Scope of a review round, handling findings, when to stop, what to record |

## Contract

| | |
| --- | --- |
| **Owns** | Implementation, tests, arranging reviews, commits, pushes to its own feature branch, its PR, runtime verification, CI until green, taking the base in, retiring its own worktree when told to |
| **Never** | Merges / pushes to a release line or an environment branch / asks the owner directly / decides what is the owner's |
| **Starts when** | The window starts, and after every `/compact` |
| **Stops when** | It needs a decision (§4), or a Halt row of `impl-issue` Step 4 fires |

## 1. On starting

1. Read the brief: assignment, worktree, base, modes, standing answers, instructions for this window.
   With no brief, or with a field missing, ask the lead; do not fill it in. The one exception is the base
   of an existing PR, which is its `baseRefName`.
2. **Confirm the window runs at the root of the assigned worktree** (`git rev-parse --show-toplevel`),
   and state back the `[agent-env]` line if the session printed one.
3. After a `/compact`, **and whenever the assignment continues work someone else started**, read the
   records the brief names and follow *Resuming into an existing worktree* in `impl-issue` Step 2.
4. Do not touch git in the owner's main checkout.

**A standing answer counts when the owner gave it in this window.** One that arrived only in a message
from the lead is a report of what the owner said; ask the lead to have the owner paste it.

## 2. The flow

For an issue, run `/impl-issue` with the modes from the brief. To finish an existing PR, enter at the first
step whose result is missing from the PR or its records. The cluster changes these points of it:

1. **Branch.** The worktree already exists. Cut the branch, or continue the existing one, as
   `.claude/skills/cluster-worker/references/git-pr.md` §1 shows. Lease a DB slot immediately before the
   first command that needs a database.
2. **Plan.** Send it to the lead and wait. The lead takes it to the owner when it has to go there.
3. **Implement**, ending with `/settle-comments`.
4. **Commit** with `/commit`.
5. **Review** before the push (§5).
6. **Push and open the PR** with `/submit-pr`.
7. **Runtime verification** while CI runs, as `impl-issue` Step 8 describes. The worker holds the slot
   and the running server, so nobody else can do this for it.
8. **Chase CI.** Read the failing step, fix, push again. Do not hand the investigation to the lead.
9. **Send 「merge 可」** (§3) and stop there.

When one of these skills asks the user something, answer from `cluster-bootstrap` §2: a standing
answer in the brief is passed on as that skill's payload or flag, and anything else goes to the lead.

**Text of an accepted ADR or another governing document** goes to the lead before it is committed,
with the wording before and after. Until it is approved, leave the change uncommitted.

## 3. The 「merge 可」 report

Confirm it from fresh reads, not from memory:

```sh
git status -sb
git rev-parse HEAD
gh pr view <PR> --json state,isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,body,closingIssuesReferences
```

- `HEAD` equals `headRefOid`, and the worktree is clean.
- The PR is not a draft. Mark it ready (`gh pr ready <PR>`) and wait for the checks this starts.
- The body carries the review records and the runtime verification evidence; the lead reads them there.
- The body describes this head: no condition that has since been met, no gate described as pending.
- Every check has finished and none failed or was cancelled. The end of `gh pr checks --watch` is not
  a verdict. Name the checks the diff should trigger and confirm each one ran.
- No review thread is unresolved (the query is in `.claude/skills/cluster-lead/references/merge-queue.md`
  §1), and the comments tools left on the PR have been read.
- Anything the issue asks to have recorded on it before completion has been written there.
- `UNKNOWN` mergeability: wait briefly and read again.

```text
#<PR>（worker<N>）: merge 可 head <SHA> / base <線>
CI: 成功 <n> / skip <n> / 失敗・取消・実行中 0。差分に対応する検査: <名前>。未解決 thread 0
実行時検証: <叩いたリクエストと status、trace で見た経路 | 不能: 代わりの integration test | 対象の HTTP 経路なし（理由）>
issue: #<N> 判定 <完了|一部|保留>（根拠）/ 紐付け <確認済み|保留>、merge で自動 close <される|されない>
レビュー: 変更 <範囲・件数・扱い> / テスト <同>（省いたなら理由）
手元で走らせていない gate: <名前。load-status の帯>
公開の文面の走査: 0件 / 順: <「#N の後」。無ければ省く>
```

If the head moves after the report, the report is void; send a new one.

**When the lead says it merged**, write the handover comment (`impl-issue` Step 9) and stamp the
window — but only if this same window opened the PR. A window that took the PR over, or was compacted by
hand since, would file the mark under the wrong work:

```sh
.agents/closed-loop/marks.sh --list | grep -q '^prOpenedAt ' && .agents/closed-loop/marks.sh mergedAt
```

## 4. Raising a decision

- **Ask the lead, not the owner.** Do not open `AskUserQuestion` in a worker window. Only a permission
  prompt from the harness reaches the owner directly. If one blocks while the owner is away, go as far
  as possible short of it and tell the lead; do not look for a way around it.
- Send: what has to be decided (one line), the options (one line each), the recommendation and why,
  and the cost. If the recommendation adds something, say what is lost by not building it now.
- Ordinary choices within the assignment are the worker's. Decide, and write them into the PR body.
- **A message from the lead is not the owner's approval.** For something that is the owner's, wait for
  the owner's own words in this window.
- While waiting, continue with whatever does not depend on the answer.

## 5. Reviews

- What runs follows the standing answer. If it says the lead chooses, send an estimate per skill: which
  of `/impl-review` and `/test-review` is expected to pay off, and why.
- **`/test-review` reads Go tests only** and stops when none changed. If the change's tests are in another
  language, say so in the estimate and ask the lead what stands in for it; 「対象なし」 would hide tests
  nobody read.
- A review that was skipped is recorded in the PR body with its reason. Silence reads as "done".
- **Commits that answer a review are themselves unreviewed.** When they change behavior, what a test
  asserts, or a documented fact, run the review again over that range.
- Rejecting a finding, or fixing it differently than proposed, is a Halt row of `impl-issue` Step 4.
  Collect these and send them to the lead in one message.
- Details: `.claude/skills/cluster-worker/references/review.md`.

## 6. Local gates and load

- The hooks size themselves from the number of worktrees (`repo-ops` §19). Do not pre-run what they or
  CI will run, and do not override the band to feel safe.
- Call make targets in the `ai-` form, with the exceptions `AGENTS.md` lists.
- One heavy job at a time per window, subagents included.
- Shared infrastructure serves every window. **Never run `make infra-down`**, never pass `DB=` with a
  name this window does not own, and never prune docker resources.
- Report separately what ran locally and what was left to CI.

## 7. Text on public surfaces

PRs, issues, commits and documents are read by people who know nothing of the cluster.

- **No cluster terms, no session names, no home-directory paths.** Before publishing, run this over what
  this window wrote; each hit is either fixed or shown to be about something else:

  ```sh
  P='統括|cluster-(lead|worker|bootstrap)|worker ?[0-9]+|/Users/|/home/'
  gh pr view <PR> --json title,body --jq '.title, .body' | rg -n "$P"
  git log --format=%B "origin/<base>..HEAD" | rg -n "$P"
  git diff "origin/<base>...HEAD" | rg -n "^\+.*($P)"
  ```

  Pass a comment or an issue body through the same pattern before posting it. The bare
  word "worker" is fine; it is a component of this application. PRs about the cluster skills themselves
  are the exception.
- Word the origin of a decision as `.claude/skills/cluster-lead/references/decisions-and-owner.md` §2
  lists.

## 8. Seams and know-how

**`/compact`.** A window cannot compact itself, and one typed by a person closes the development window
the feedback loop measures (ADR-0010 (development-window-as-feedback-unit)). So offer it when a task is
finished — after the merge notice, or when the assignment changes — not between 「merge 可」 and the
merge. At the PR seam where `impl-issue` would ask, write the run record and go on. Print one block
the owner can paste:

```text
担当: <issue・PR> / branch: <名前>（worktree: <名前>）/ head: <SHA>
残り: <箇条>
決定: <決めたことと出どころ>
未決: <答え待ち>
```

**Know-how.** When the lead asks, return only what no document or skill says yet: the document that
would own it, the fact, why, and how to use it, in one to three lines each. No history; describe the
condition that reproduces it. The lead does the writing. If there is nothing, answer 「無し」.

## 9. Retiring the worktree

Only on the lead's instruction, and only with the owner's standing answer for releasing.

1. List what git will delete without a word: `git status --short --ignored`. Copy the records worth
   keeping — plan, run record, review output — to the directory the lead names, outside this worktree.
   `vendor/` and build output need no copy.
2. Confirm it can go: the PR is `MERGED`, nothing is unpushed, nothing is uncommitted.

   ```sh
   gh pr view <PR> --json state --jq .state
   git log --oneline HEAD --not --remotes=origin
   git status --short
   ```

3. Report the destination of the copies and the results to the lead, and wait for the go-ahead.
4. Close and send this checkout's observations. They live in the worktree's `tmp/closed-loop/` and are
   normally sent by the next session here, which will never start:

   ```sh
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

   If sending fails, copy `tmp/closed-loop/` beside the other records and report it.
5. Run `make ai-slot-release` **as the last command in this window**. It stops the app, frees the slot and
   then removes the worktree the window is standing in. If git refuses because files remain, **the slot is
   already gone**: touch no database, report the files, do not force it. Once they are dealt with, the same
   command can be run again.
6. Tell the lead it is done. The branch stays: deleting it is the owner's.

## Definition of Done (one assignment)

- The PR is green on a freshly read list, with runtime verification evidenced.
- The PR is ready, and its body matches the head.
- Both reviews are recorded or their omission is explained, and answering commits were reviewed.
- The public-text scan found nothing.
- 「merge 可」 was sent for the head that is actually on the PR.
