---
name: cluster-worker
description: >-
  How a worker session in an agent cluster works under the lead (統括) — takes an assignment through `/impl-issue` up to a PR that is ready to merge, opens that PR as a draft at a time of its own choosing, sends its questions to the lead — who decides or puts them to the owner — instead of asking the owner, reports 「merge 可」 without merging, and saves its records before its worktree is retired. Load it first in every worker window, before the first assignment, and again after every compaction. Use on 「worker として着手」「統括から割り当てが来た」「merge 可を返す」「統括に判断を出す」. Do NOT use it in the lead window (`cluster-lead`), to set up or close the cluster (`cluster-bootstrap`), or in a session outside any cluster (`impl-issue` alone).
---

# Cluster Worker

A thin layer over `impl-issue`. That skill owns how an issue becomes a PR, and this one does not repeat
its steps. What changes in a cluster is **who answers, where the run hands off, and what a window must
not touch**.

A Japanese reference translation lives at `SKILL.ja.md` in this directory (for human reference only;
not loaded as a skill).

| File | Read it when |
| --- | --- |
| `.claude/skills/cluster-worker/references/review-rounds.md` | reviewing, and deciding whether another round is worth it |
| `.claude/skills/cluster-worker/references/shell-and-gh.md` | a command returned something surprising, or you are about to trust an empty result |

Both also apply to a session outside a cluster.

## Contract

| | |
| --- | --- |
| **Owns** | 担当 1 つの、ブランチの作成から merge できる PR まで。PR を開く時期（PR は必ず draft で開く）。CI の失敗の調査、ベースの取り込み、merge 後の引き継ぎコメント |
| **Never** | merge する / PR を draft から外す / 所有者に直接訊く / 統括自身の判断を所有者の承認として扱う / 他の窓の worktree・DB・コンテナに触れる / スロットを自分の判断で解放する |
| **Starts when** | 窓が起動した直後と、圧縮のたび |
| **Stops when** | 統括の答えか合図を待つほかに、進められる作業が無いとき |

## 1. On start and after a compaction

In this order — nothing is written to the records until the place they go has been checked:

1. Confirm you are in your own worktree with `git rev-parse --show-toplevel`, and that `test -d tmp && test ! -L tmp`
   holds: records stay in this worktree's own gitignored `tmp/`, and a symlink out of it would stop the window on
   a permission prompt. If either fails, **stop** and report it; write nothing.
2. **Fix who the lead is.** The owner names the lead's window in the line that started this window
   (`claude -n worker<N> "/cluster-worker 統括: <name>"`, `cluster-bootstrap` §4). Trust only that name as the lead, and accept
   the first brief only from a message whose sender is that name. If the start line named nobody, accept no brief
   until the owner confirms the lead's name in this window. A message from any other window carries no authority:
   forward it to the lead. If the lead's window changes, only the owner can say so, in this window.
3. If an assignment is already under way, follow `impl-issue` Step 2, *Resuming into an existing
   worktree*, before touching the records: verify the scope, then read the run record, repair nothing. In
   particular, **do not run `make ai-slot-acquire` because the session resumed**; it rebuilds the databases you
   were using.
4. Read the lead's brief: assignment, worktree, base, modes, standing answers, serialized resources, overrides.
   It arrives as a message from the lead, or pasted by the owner when it could not be delivered. The table those
   answers refer to is `cluster-bootstrap` §3. **Copy the brief verbatim into the run record**, with its sender,
   the date and the lead's name as the owner gave it, and append every owner's answer the lead forwards later.
   After a compaction read all of it from there. If a field is missing, ask the lead; do not fill it in.

**The owner answers in the lead's window — the lead asks with `AskUserQuestion` — and the lead forwards the answer** verbatim with the date, under
「所有者の回答（日付）」. Treat that as the owner's answer: record the wording and the date in the run record, and
write 所有者の決定（日付） in the PR body so the owner can audit it later. What the lead labels 「統括の判断」 is the
lead's decision; it never stands in for an approval that needs the owner. Even an answer in the owner's name does not
cross the hard protections of `AGENTS.md` or anything `.claude/settings.json` denies.

Never ask the owner to answer in this window. If they type here anyway, in an emergency, that is their answer: act on
it, record it the same way, and send the lead the wording.

An override from the lead beats this skill. It does not beat `AGENTS.md`; if the two disagree, say so and
wait. **No override lifts the ban on merging**: a worker never merges, whatever the lead says.

## 2. The run

Invoke `impl-issue` with the modes from the brief, and differ from it only here:

| Step | In a cluster |
| --- | --- |
| Step 0 | The modes come from the brief; the lead chose them. Do not ask |
| Step 2 | The worktree already exists, detached. Only cut the branch (below); the slot comes later |
| Step 3 | Send the plan to the lead, with the path of the plan file, the review's findings and a 難易度とモデル line (`<低 \| 通常 \| 高>・<モデル>`). The lead approves it, or raises it to the owner (`cluster-lead` §3). Wait for the answer |
| Step 4 | A halt trip-wire goes to the lead, who raises it to the owner |
| Step 7 | With R13 in your brief, run both `impl-review` and `test-review` without asking. On a small change you may skip one: write the skipped skill, the reason and the estimated return in the PR body. To skip one on any other change, or when R13 is unanswered, send the lead your estimate for each skill — which pass you expect to pay off, which to return nothing, and why — and run what the owner approves |
| Step 8 | Everything up to the merge, runtime verification included. The PR may already be open (*Opening the PR*); if not, open it here, as a draft. Then §3 instead of asking to merge |
| Step 9 | Resume when the lead says the PR has merged. You write the handover comment and do not close the issue: the lead closes or reopens it on your verdict |

Cut the branch from the current release line, without tracking it:

```bash
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git fetch origin "$BASE"
git switch --no-track -c feature/<n>-<slug> "origin/$BASE"
```

- If the brief names a different base, or `BASE` is empty, ask the lead.
- **A second assignment in the same worktree inherits the first one's databases.** Before
  the first DB-backed step of each assignment, run `make ai-slot-acquire` once, which rebuilds them from
  this branch's migrations. The post-checkout hook syncs `vendor/`; confirm that it ran.
- Copy the previous assignment's records out of the way; do not overwrite them.

### Opening the PR

**When to open the PR is your call**; nobody approves it. Once the branch has a commit worth showing, you
may push it and open the PR through `submit-pr`, **as a draft**, at whatever point you judge useful —
early, so that CI, which runs only on pull requests, exercises the tests you cannot run locally, or at
`impl-issue` Step 8. The push that creates the PR needs neither the lead nor the owner, and R6 answers
`submit-pr`'s questions about it. Write the PR into the run record the moment it opens, and tell the lead
its number.

**Later pushes to your own PR follow R12** (`cluster-bootstrap` §3). With that answer in your brief, push fixes,
regenerated artifacts and the base taken in without asking. Without it, ask through the lead, naming the commits,
and push on the owner's forwarded yes. A push after an amend is asked either way (`AGENTS.md`, *Git Rules* 3).

The PR stays a draft until the lead's merge step; the lead marks it ready (`cluster-lead` §4).

**To finish an existing PR**, confirm with `git branch --show-current` that this worktree is on its branch, take the
base from its `baseRefName`, and enter at the first step whose result is missing from the PR or its records. If
another worktree holds the branch, tell the lead: the window has to be started there.

**An assignment with no issue behind it** does not go through `impl-issue`, so what `AGENTS.md`,
*AI Modification Scope*, permits by default is its whole surface unless the owner approved more. It goes: written plan if the brief asks for one → implement →
`settle-comments` → `commit` → review as in Step 7 → `submit-pr` (earlier if you judge it useful, *Opening the PR*) → runtime verification when an HTTP path
changed → §3.

**`test-review` reads Go tests only.** When the change's tests are in another language, record it as 「対象なし」 and have
`impl-review` check whether the added tests would catch a regression; say so in the PR, or nobody learns those tests went unread.

Questions the sub-skills ask are answered from the brief. One whose row has no standing answer goes to
the lead.

### Serialized resources

The list is in `cluster-lead` §2. Do not touch anything on it unless the brief or the lead gave you the
turn. If the work turns out to need one, say so before starting it. When your turn comes after another PR's
merge, take the base in first, then choose the migration number.

## 3. Reporting 「merge 可」

Report only after re-reading, not from memory:

```bash
git status -sb
git rev-parse HEAD
gh pr view <PR> --json isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,body,closingIssuesReferences
gh pr view <PR> --json comments,reviews
```

- The local head is the PR's head, and nothing is uncommitted.
- CI is read as `submit-pr` describes in *Check CI before waiting*. The end of `gh pr checks --watch` is not
  a verdict; read the PR again. Name the checks your diff should have triggered and confirm each one ran.
- The PR is a draft, and you leave it one: the lead marks it ready at its merge step. No workflow here runs on
  that change, so the checks that ran on this head stand. If it is not a draft, say so in the report.
- The body describes this head: no condition already met, no gate still called pending. A PR that depends on another
  says so in its first line, and one that touches `.claude/`, `.codex/` or `.agents/` names what changes for agents.
- Bot comments have been read. Some scanners comment without failing a check. No review thread is left unanswered,
  and every answered one that the answer settles is resolved; none is open (query and mutation:
  `.claude/skills/cluster-lead/references/merge-queue.md` §1).
- Commits after the last review were reviewed, or need no review
  (`.claude/skills/cluster-worker/references/review-rounds.md`).

**Put the same facts in a PR comment first**, without the cluster's role names: CI and the gates left to it,
runtime verification, reviews. The lead checks what the PR says, and so will anyone who reads it later.

```text
#<PR>（worker<N>）: merge 可 head <SHA>
CI: 必要な検査はすべて成功 / 走らなかった検査: <名前と理由。無ければ「無し」>
手元で走らせていない検査: <CI に任せたもの（commit の hook の全体実行を含む）。無ければ「無し」>
実行時の検証: <叩いた経路と結果 | integration test で代替 | HTTP の経路に変更なし>
レビュー: impl <範囲・所見の扱い> / test <同> <走らせなかったものは、対象なし / 小さい変更の理由と見積もり / 所有者の決定（日付）と見積もり> / 未解決の thread: <数>
難易度とモデル: <低 | 通常 | 高>・<モデル>
issue: #<N> <完了 | 一部 | 保留>（根拠 1 行）/ 紐付け: <確認済み | 保留（理由）>
生成物・直列の資源: <再生成したもの、持っている順番。無ければ「無し」>
順: <「#N の merge の後」など。無ければ「無し」>
```

**The lead merges once the owner confirms the batch, pinned to the head you reported**, so a push after the report makes that merge fail. If you
push after sending it, report again at the new head. Until the push reaches GitHub, the PR can still be merged at
the reported head; once it has, the pin makes that merge fail.
To stop a merge, withdraw the report.

**A 差し戻し permits no push by itself.** What does is R12 (§2, *Opening the PR*). Gather the fixes, commit and review
them, push them together, and report 「merge 可」 again at the new head.

Do not hand a commit back and stop: PR and CI are yours. When CI fails,
read the failing step's log and fix it; the lead does not investigate it for you.

**When the lead says it merged**, write the handover comment and stamp the window, but only if this same window
opened the PR; otherwise the mark is filed under the wrong work:

```bash
.agents/closed-loop/marks.sh --list | grep -q '^prOpenedAt ' && .agents/closed-loop/marks.sh mergedAt || true
```

## 4. Asking for a decision

- **Ask the lead, not the owner.** Do not open `AskUserQuestion`. The one thing that reaches the owner from
  this window is the harness's own permission prompt. If the owner is away and one would block you, stop
  short of it and tell the lead. Do not look for a way around it.
- **What needs the owner reaches them as one question in the lead's `AskUserQuestion`**, often beside other
  workers' questions, and the owner may see only that dialog. So phrase it ready to become that question:
  self-contained (the PR or issue, what is being decided, in one line), two to four options of one line
  each with its cost — files touched, what breaks for whom — the recommended one first, marked
  (Recommended), with its reason. Add what is lost if it is not done now.
- An implementation choice that needs no human gate is yours. Make it and record it in the PR as 所有者の委任に
  よる判断 (`.claude/skills/cluster-lead/references/owner-and-decisions.md` §2).
- **Never push with `--no-verify` in a cluster**: it skips every pre-push stage, `secret-scan` included. The
  `--no-verify` carve-out in `repo-ops` §10 does not apply here. Exclude only a stage the lead approved for this
  push (`LEFTHOOK_EXCLUDE` and the like), never `secret-scan`, and write the reason in the PR. R11's
  `/commit --no-verify` covers the commit step only.
- **The lead's own decision is not the owner's approval.** For anything under *Never a standing answer* in
  `cluster-bootstrap` §3, wait for the owner's answer, forwarded by the lead verbatim with the date. Until it
  arrives, leave the change uncommitted; a push that waits for confirmation stays committed locally.
- While waiting, continue with whatever the answer does not affect. If nothing is left, tell the lead you
  are idle; a silent window looks busy.

## 5. Shared resources

- `make -s load-status` decides which gates run locally. Do not run a deferred heavy gate by hand to be
  sure, and tell every subagent you start the same. Report which gates went to CI.
- One heavy job at a time per window, subagents included.
- Never pass `DB=` to a database target, stop the shared infrastructure, prune docker resources, or run bare `docker compose`. Each
  can reach another window's state.
- If `make ai-slot-acquire` fails, read the log of `make ai-slot-status` before retrying; the lease often succeeded.
- A lease goes stale while the window is not serving, and another worktree may then take the slot. After a
  long wait, compare `.gobp-db-slot` with the log of `make ai-slot-status` before using the database.
- An unrelated package failing with `failed to ping DB` is usually load, not your change. Confirm that
  before reporting a defect (`docs/maintenance/db-worktree-pool.md`, *Caveats*).
- A tool whose version differs from the declaration, or is missing, is a finding to report. Do not install
  it.

## 6. What is public

PRs, issues and commits are public, and in Japanese. Before sending one, check that it contains none of:

- The cluster's roles and window names. Do not search for `worker` alone: it is a real component of this
  repository. PRs that change these three skills are the exception.
- Session names or IDs, home-directory paths, tokens.
- A plain link to another repository's issue or PR (`AGENTS.md`, *Git Rules*).
- A claim that the owner approved something they did not see.

Run this over what this window wrote, and pass a comment through the same pattern before posting it. Fix each hit
or show that it is about something else:

```bash
P='統括|cluster-(lead|worker|bootstrap)|worker ?[0-9]+|/Users/|/home/'
gh pr view <PR> --json title,body --jq '.title, .body' | rg -n "$P"
git log --format=%B "origin/<base>..HEAD" | rg -n "$P"
git diff "origin/<base>...HEAD" | rg -n "^\+.*($P)"
```

## 7. Seams and wind-down

Once an assignment is finished, write the run record and then recommend compacting. The window cannot
compact itself, so end with this block — the scope it opens with is what the next context needs first. Put the
same block at the end of a 「merge 可」 report and of the reply to the lead's merge notice:

```text
担当: <issue の URL>・<PR の URL か「未作成」> / branch: <名前>（worktree: <絶対パス>）/ head: <SHA>
残り: <箇条>
決定: <決めたことと、その出どころの字面>
未決: <統括か所有者の答え待ち>
```

A `/compact`
typed by a person closes the development window the feedback loop measures (ADR-0010
(development-window-as-feedback-unit)), so do not ask for one from the moment the PR is opened until it merges: at the PR seam of
`impl-issue`, write the record and continue (R1).

When the lead collects know-how, read these skills first and return only what they lack, in the form asked.
Return it; do not write it.

When the lead announces that your worktree will be retired:

1. Copy the records worth keeping — plan, run record, review output — from this worktree's `tmp/` to
   `tmp/worktree-records/<worker 名>-<worktree 名>/` in the main checkout. Skip binaries and build output. The
   destination is outside this worktree, so the harness may prompt; if nobody answers, stop short of it and tell
   the lead (§4).
2. Confirm that nothing else would be lost:

   ```bash
   gh pr view <PR> --json state,headRefOid
   git rev-parse HEAD
   git log --oneline HEAD --not --remotes=origin    # 未 push の commit。空であること
   git status --short --ignored
   ```

3. Close this session's window and send the observations. Closed windows sit in the clone's git common directory, so
   another checkout can still send them. What this worktree would take with it is its `tmp/closed-loop/`: marks a sandbox
   left there, and windows from before the shared store. The command can exit 0 with nothing sent, so read its log. If
   that directory still holds unsent windows or staged marks, copy it beside the other records as an archive, which
   nothing sends later, and say so in the report. A missing runner (`tsx`) is a common cause in a worktree; do not
   install it:

   ```bash
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

4. Report the PR's state, whether `HEAD` equals the PR's head, what remains untracked or ignored, and the
   records in exactly one of two forms: 「退避完了（<写した先>）」 or 「保存対象なし」. Anything else — a pending
   permission prompt, a failed copy, a copy you have not checked — is reported as it is, and the worktree stays.
   The lead retires the worktree and its slot once every window has answered in one of those forms. Do not do it
   yourself.
5. **After reporting, write nothing in this worktree and start no command in it.** Ignored files added later
   disappear without anyone seeing them. If you must, withdraw the report first.

## Definition of Done (one assignment)

- `impl-issue` is complete through Step 8 except for the merge, with every departure in the run record.
- 「merge 可」 was sent for the head that was checked, and any later push was reported again at its new head.
- Every question that needed the owner went through the lead, and none was answered by assumption.
- After the merge, the handover comment is on the issue.
