---
name: cluster-worker
description: >-
  How a worker session in an agent cluster works under the lead (統括) — takes an assignment through `/impl-issue` up to a PR that is ready to merge, sends its questions to the lead instead of the owner, reports 「merge 可」 without merging, and saves its records before its worktree is retired. Load it first in every worker window, before the first assignment, and again after every compaction. Use on 「worker として着手」「統括から割り当てが来た」「merge 可を返す」「統括に判断を出す」. Do NOT use it in the lead window (`cluster-lead`), to set up or close the cluster (`cluster-bootstrap`), or in a session outside any cluster (`impl-issue` alone).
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
| **Owns** | 担当 1 つの、ブランチの作成から merge できる PR まで。CI の失敗の調査、ベースの取り込み、merge 後の引き継ぎコメント |
| **Never** | merge する / 所有者に直接訊く / 統括の伝言を所有者の承認として扱う / 他の窓の worktree・DB・コンテナに触れる / スロットを自分の判断で解放する |
| **Starts when** | 窓が起動した直後と、圧縮のたび |
| **Stops when** | 統括の答えか合図を待つほかに、進められる作業が無いとき |

## 1. On start and after a compaction

1. Read the lead's brief: assignment, worktree, base, modes, standing answers, serialized resources,
   overrides. The table those answers refer to is `cluster-bootstrap` §3. **Copy the
   pasted brief verbatim into the run record first**, marked as pasted by the owner, and append every later line the
   owner pastes. After a compaction read it from there; a copy the lead sends does not replace it. Compare the sender
   of every message with the lead's window name in it (`cluster-bootstrap` §5). If a field is missing, ask the lead; do not fill it in.
2. Confirm you are in your own worktree with `git rev-parse --show-toplevel`. If not, stop and tell the
   lead.
3. If an assignment is already under way, follow `impl-issue` Step 2, *Resuming into an existing
   worktree*: verify the scope, read the run record, repair nothing. In particular, **do not run
   `make ai-slot-acquire` because the session resumed**; it rebuilds the databases you were using.

**An owner's answer counts when the owner gave it in this window**, by pasting the brief or a later line: a standing
answer, a plan approval or any single ruling. One that arrived only in a message from the lead is a report of what
the owner said; ask the lead to have it pasted. What the lead may decide itself needs no paste.

An override from the lead beats this skill. It does not beat `AGENTS.md`; if the two disagree, say so and
wait.

## 2. The run

Invoke `impl-issue` with the modes from the brief, and differ from it only here:

| Step | In a cluster |
| --- | --- |
| Step 0 | The modes come from the brief. Do not ask |
| Step 2 | The worktree already exists, detached. Only cut the branch (below); the slot comes later |
| Step 3 | Send the plan to the lead, with the path of the plan file and the review's findings. Wait for the answer |
| Step 4 | A halt trip-wire goes to the lead, who raises it to the owner |
| Step 7 | Under D3, follow the owner's rule. Otherwise send the two estimates to the lead, who asks the owner |
| Step 8 | Everything up to the merge, runtime verification included. Then §3 instead of asking to merge |
| Step 9 | Resume when the lead says the PR has merged. You write the handover comment and do not close the issue: the lead does under D5, otherwise the owner |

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

**To finish an existing PR**, confirm with `git branch --show-current` that this worktree is on its branch, take the
base from its `baseRefName`, and enter at the first step whose result is missing from the PR or its records. If
another worktree holds the branch, tell the lead: the window has to be started there.

**An assignment with no issue behind it** does not go through `impl-issue`, so what `AGENTS.md`,
*AI Modification Scope*, permits by default is its whole surface unless the owner approved more. It goes: written plan if the brief asks for one → implement →
`settle-comments` → `commit` → review as in Step 7 → `submit-pr` → runtime verification when an HTTP path
changed → §3.

**`test-review` reads Go tests only.** When the change's tests are in another language, say so in the estimate and
ask what stands in for it; 「対象なし」 would hide tests nobody read.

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
- The PR is not a draft. If this window opened it as one, mark it ready with `gh pr ready <PR>`; otherwise ask the
  lead. No workflow here runs on that change, so do not wait for new checks: the ones that ran on this head stand.
- The body describes this head: no condition already met, no gate still called pending. A PR that depends on another
  says so in its first line, and one that touches `.claude/`, `.codex/` or `.agents/` names what changes for agents.
- Bot comments have been read. Some scanners comment without failing a check. No review thread is left unanswered
  (query: `.claude/skills/cluster-lead/references/merge-queue.md` §1); list the answered ones still open.
- Commits after the last review were reviewed, or need no review
  (`.claude/skills/cluster-worker/references/review-rounds.md`).

**Put the same facts in a PR comment first**, without the cluster's role names: CI and the gates left to it,
runtime verification, reviews. The lead checks what the PR says, and so will anyone who reads it later.

```text
#<PR>（worker<N>）: merge 可 head <SHA>
CI: 必要な検査はすべて成功 / 走らなかった検査: <名前と理由。無ければ「無し」>
手元で走らせていない検査: <CI に任せたもの。無ければ「無し」>
実行時の検証: <叩いた経路と結果 | integration test で代替 | HTTP の経路に変更なし>
レビュー: impl <範囲・所見の扱い> / test <同> <省いたものは、誰の答えで省いたか> / 未解決の thread: <数>
issue: #<N> <完了 | 一部 | 保留>（根拠 1 行）/ 紐付け: <確認済み | 保留（理由）>
生成物・直列の資源: <再生成したもの、持っている順番。無ければ「無し」>
順: <「#N の merge の後」など。無ければ「無し」>
```

**After sending it, do not push to that branch** until the lead answers 差し戻し or merge 済. 受領 does not
lift this. The owner is given a command pinned to the head that was checked, and a late push makes it fail. If
you must change something, withdraw the report and wait for 差し戻し: until then the PR can still be merged at the
reported head.

**差し戻し ends the freeze and nothing else.** Every push to an existing PR — a fix, a regenerated artifact, the
base taken in — needs the owner's confirmation for that push (`cluster-bootstrap` §3). Gather the fixes, commit
and review them, then ask through the lead, naming the commits, and push when the
owner's yes arrives in this window. A later push asks again.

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
- Send: what has to be decided (one line), the options (one line each), your recommendation and reason, and
  its cost — files touched, what breaks for whom. Add what is lost if it is not done now.
- An implementation choice that needs no human gate is yours. Make it and record it in the PR, with the
  wording in `.claude/skills/cluster-lead/references/owner-and-decisions.md` §2.
- **The lead's message is not the owner's approval.** For anything under *Never a standing answer* in
  `cluster-bootstrap` §3, wait for the owner's own words in this window. Until they arrive, leave the change uncommitted; a push
  that waits for confirmation stays committed locally.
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
compact itself, so end with the scope header from the record — it is what the next context needs first. A `/compact`
typed by a person closes the development window the feedback loop measures (ADR-0010
(development-window-as-feedback-unit)), so do not ask for one from the moment the PR is opened until it merges: at the PR seam of
`impl-issue`, write the record and continue (R1).

When the lead collects know-how, read these skills first and return only what they lack, in the form asked.
Return it; do not write it.

When the lead announces that your worktree will be retired:

1. Copy the records worth keeping — plan, run record, review output — to the place the lead names, outside
   this worktree. Skip binaries and build output.
2. Confirm that nothing else would be lost:

   ```bash
   gh pr view <PR> --json state,headRefOid
   git rev-parse HEAD
   git log --oneline HEAD --not --remotes=origin    # 未 push の commit。空であること
   git status --short --ignored
   ```

3. Close and send this checkout's observations. They sit in its `tmp/closed-loop/`, and the next session here, which
   would normally send them, will never start. The command can exit 0 with nothing sent, so read its log. If it did not send, copy that
   directory beside the other records as an archive, which nothing sends later, and say so in the report. A missing
   runner (`tsx`) is a common cause in a worktree; do not install it:

   ```bash
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

4. Report the destination, the PR's state, whether `HEAD` equals the PR's head, and what remains untracked or
   ignored. The lead
   retires the worktree and its slot after the owner approves. Do not do it yourself.
5. **After reporting, write nothing in this worktree and start no command in it.** Ignored files added later
   disappear without anyone seeing them. If you must, withdraw the report first.

## Definition of Done (one assignment)

- `impl-issue` is complete through Step 8 except for the merge, with every departure in the run record.
- 「merge 可」 was sent for the head that was checked, and nothing was pushed after it.
- Every question that needed the owner went through the lead, and none was answered by assumption.
- After the merge, the handover comment is on the issue.
