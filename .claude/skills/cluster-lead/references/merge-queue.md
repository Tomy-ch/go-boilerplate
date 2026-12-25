# The merge queue (lead)

Detail for `cluster-lead` §4. How to read CI is owned by `submit-pr` (*Check CI before waiting*), and how
to regenerate and resolve by `resolve-merge`. This file holds only what arises when several PRs are
merged together.

## 1. Before a PR enters the queue

Read it again yourself; the worker's report is a claim.

```bash
gh pr view <PR> --json state,isDraft,headRefOid,headRefName,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,closingIssuesReferences,body
gh pr view <PR> --json comments,reviews
gh pr diff <PR> --name-only
```

| Check | Send it back when |
| --- | --- |
| Whose it is | It is not in the ledger's 担当 (the lead's own know-how PR included). **Do not queue it**; ask the owner. The author does not tell you, since every window uses the same account. Automated PRs: below |
| Files | It touches a path the approved plan does not list, or one outside the default *AI Modification Scope* of `AGENTS.md` under a plan whose approval 担当 does not record as 所有者の決定（日付）. For the lead's know-how PR, the plan is the owner's approval of the items and file list (`knowhow-loop.md` §3) |
| State | It conflicts with its base. A draft is expected: the PR stays one until §3 |
| Merge state | `mergeStateStatus` is `BLOCKED`. Find out why before queueing: a failed or missing check is the CI row, an unresolved review thread is below |
| Head | The SHA differs from the report: something was pushed afterwards |
| Base | It is not the `release/*` line the cluster is working on. Do not retarget it; that is the owner's call |
| CI | An expected check failed, is still running, was cancelled, or never appeared. Judge by the checks the diff should have triggered (compare the changed files with each workflow's `paths`), not by the count of green ones: `ci-gate` aggregates only the runs that started, so a missing one does not turn it red. After one workflow is rerun, CI Gate has to be rerun too |
| Review | The PR does not say what `impl-review` and `test-review` covered, or, for one not run, why: 「対象なし」, a small change with its reason and estimated return, or the owner's answer (所有者の決定（日付）) and the estimate it was given |
| Commits after the last review | They change behaviour, a test's meaning, or how a conflict was resolved, and nobody reviewed them |
| Runtime verification | The PR says none of these: which requests were made, which of the two alternatives in `impl-issue` Step 8 was taken, or that no HTTP path changed — and in the last case the file list agrees |
| Issue links | An issue reported as 完了 is absent from `closingIssuesReferences`, and the link is not reported as pending |
| Bot comments | A finding is unanswered. Some scanners comment without failing a check. A notice that a bot could not run is not a finding |
| Local gates | Those left to CI are not named |
| Body | It does not describe this head: a condition already met, or a gate still called pending |

`mergeStateStatus` often reads `UNKNOWN` just after a push. Wait briefly and read again.

**Automated PRs** (Dependabot and the like) have no 担当, plan or worker report. Accept these in their place, and
keep every other row — CI, files, head, state, base, bot comments, open threads:

| Row | Evidence instead |
| --- | --- |
| Whose it is | `gh pr view <PR> --json author` names the automation's app account, and the head branch is the one it creates |
| Files | Only the manifests and lockfiles that ecosystem's update touches (`go.mod` / `go.sum`, a package lockfile, a workflow or image pin). Anything else goes to the owner as it is |
| Head | The SHA the lead read during this check. It is the one pinned in the command |
| Review | Not required. Instead state the version change, whether it crosses a major, and what the changelog says breaks |
| Runtime verification, local gates | Not required; CI is the evidence |

An automated PR has no worker to send it back to. Wherever this file says "back to the worker" — a failed
check, an unanswered thread, a conflict in the stack, `DIRTY` after a refusal — ask the bot to regenerate it
(for Dependabot, a `@dependabot rebase` or `@dependabot recreate` comment). If that does not clear it, close
the PR and report it to the owner. The lead still does not fix it itself.

**An unresolved review thread blocks the merge even after someone has answered it**, for the owner too, where the
ruleset declared in `.github/settings/branch-protection.json` is applied. Those files declare intent, not the live
state, so do not rely on GitHub to refuse a bad merge either: this reading may be the only guard. List the open
threads:

```bash
gh api graphql -f query='{repository(owner:"<owner>",name:"<repo>"){pullRequest(number:<PR>){reviewThreads(first:100){pageInfo{hasNextPage} nodes{id isResolved path comments(first:1){totalCount nodes{url}}}}}}}' \
  --jq '.data.repository.pullRequest.reviewThreads|{more:.pageInfo.hasNextPage,open:[.nodes[]|select(.isResolved|not)|"\(.id) \(.path) replies=\(.comments.totalCount-1) \(.comments.nodes[0].url)"]}'
```

An unanswered thread goes back to the worker (an automated PR's, to its bot, above). An answered one is resolved by the worker, or by the lead while
verifying, once the answer settles it; the PR is queued once none is open:

```bash
gh api graphql -f query='mutation{resolveReviewThread(input:{threadId:"<id>"}){thread{isResolved}}}'
```

## 2. Stack the queue

Each PR's CI proves it against the base it ran on, not against the other PRs in the queue. Taking the
base into each PR in turn costs one CI run per PR, in series. Stacking them locally finds most
combination failures without that.

1. Create a disposable detached worktree at the tip of the release line. Never push from it, and do not
   lease a slot for it.
2. Merge each queued head in order. On a conflict, `git merge --abort`, drop that PR from the queue, and
   ask its worker to run `resolve-merge` (an automated PR: its bot, §1). The push that follows is under R12.
3. Run what matches the queue's contents:

   | The queue contains | Run |
   | --- | --- |
   | Migrations | `make ai-check-migration-up-version ai-check-migration-down-version ai-check-migration-up-gap ai-check-migration-down-gap` |
   | DML, `openapi/`, interfaces with mocks, `mise.toml` | The regeneration in `resolve-merge` Step 4 |
   | Workflow or image pins | `make ai-pin-actions-check ai-pin-images-check`, and `make ai-egress-check` for workflows |
   | Markdown, skills, ADRs | `make ai-md-doc-ref-lint ai-md-skill-lint` |
   | Go in the same packages | `go build` and `go vet` on those packages |

4. `git status --short` must be empty. **A diff here means the release line would carry a stale artifact
   after a clean merge**: take the later PR out and merge the earlier one (§3). Once it has
   merged, the later worker takes the base in and regenerates; that push is under R12.
5. `git restore .`, then `git worktree remove` it from the lead's worktree. If git refuses because untracked
   files remain, put it under 所有者の段. An abandoned one counts as a window in the load band.

Judge each command by its exit code. `check | tail && merge` takes `tail`'s exit code, so the merge runs
after a failed check. A single queued PR whose base has not moved needs no stack.

Stacking does not run the full lint and test suite. After the batch, read the release line's own CI, and
treat a failure there as the first item in the queue.

## 3. Merge the batch

**The lead merges; no other window does.** A worker never runs `gh pr merge`, nor gets it run through a script,
`gh api` or another session — that is the same action by another path.

**As a rule, the lead merges only after the owner says yes to the batch.** An exception is the owner's to make, in
their own words, for what they name; the lead never infers one.

**Never merge, and raise to the owner instead,** a PR that:

- needed a decision from the owner that is not recorded — a plan that met the escalation test (`cluster-lead`
  §3) without 所有者の決定（日付） under 担当, or anything under *Never a standing answer* without the owner's
  forwarded answer;
- targets anything but a `release/*` line, or is itself a release line, a tag or an environment branch.

Keep those out of the batch and raise each on its own: the owner's yes to a batch does not clear them. A plan the
owner approved goes into the batch like any other PR, and the lead still runs the merge.

1. **Put the batch to the owner** with one `AskUserQuestion` question (`owner-and-decisions.md` §1). The question
   stands on its own: each PR in merge order — number, title, short head SHA, what it changes in one line — and
   what the owner should look at: files outside the default scope, a decision marked 不在中の判断（要確認）, a check
   that did not run, an automated PR (§4). Options, recommendation first: merge all in this order (Recommended) /
   merge only some (they name which) / merge none now. Merge nothing before the answer, and only what it approves.
   When the owner approves only some, run §2 again on the approved set alone — a PR left out may be one a later PR
   depends on — and put the set to the owner again if that changes the order or drops another PR.
2. Immediately before each merge, read `gh pr view <PR> --json headRefOid,headRefName,baseRefName` again and
   re-apply the list above to what it returns: a base or head branch that now falls under it is not merged. If
   `baseRefName` or `headRefName` differs from what §1 checked — another `release/*` line included — go back to
   §1 for that PR, since the stacked tree was built on the old base. If `headRefOid` moved, the worker pushed after its report: have it report again at the new head, and go back to
   §1 for that PR. Drop any whose report was withdrawn. A PR that goes back to §1 is no longer what the owner
   approved: after it passes again, put it to the owner again.
3. Merge in the order the PRs state, each pinned to the SHA that was checked. Workers' PRs stay drafts until this
   step, so mark one ready first, but only when `gh pr view <PR> --json isDraft` reads `true` — an automated PR or
   one already marked ready needs no change:

   ```bash
   gh pr ready <PR>   # isDraft が true のときだけ
   gh pr merge <PR> --merge --match-head-commit <照らした SHA>
   ```

   The pin makes GitHub refuse the merge if the branch has moved since.
4. Confirm each with `gh pr view <PR> --json state,mergeCommit`. For a refused one, read the reason `gh` printed
   before going back to §1; the same head passes the same checks again. One that has become `DIRTY` goes back to
   its worker for the next batch.
5. Report the result to the owner: what merged, in what order, and what did not, with the reason.

## 4. After each merge

- **Read the state of every issue the PR claimed.** Closing keywords act only when the base is the
  default branch. Close by hand on a 完了 verdict, and comment the evidence. On 一部 or 保留, leave it
  open; if a keyword closed it anyway, reopen it and say why.
- Tell the worker, who then writes the handover comment (`impl-issue` Step 9).
- Release the serialized resource the PR held, and notify the next holder. A worker that was waiting to
  add a migration takes the base in first, then picks its number.
- When a definition of the shared infrastructure changed — an image pin, a mounted configuration file —
  it does not take effect by itself. Restarting it interrupts every checkout, so propose a time to the
  owner.
- Automated PRs against the release line (Dependabot and the like) are not a worker's. Check each under §1,
  *Automated PRs*, first, then put it in the next batch question (§3), with the result, and merge it once the
  owner approves.

## 5. Releases

Tags, new release lines, release notes and promotion to environment branches are the owner's. The lead
can report what has merged since the last tag and what is open. Once the owner starts a release:

- Merge no more PRs until the owner says it is done and the next line exists; `make base-branch` then names it. A change merged after the notes were written
  ships unannounced.
- When a new line opens, list the open PRs still pointing at the old one and ask which move. After the
  owner decides, each worker merges the new line into its branch; changing the base alone does not
  re-test the PR against it.

## 6. Waiting

- Wait for CI in a background command, tied to a head SHA. When the head moves, start a new wait.
  Do not detach with `&` inside a background command: its completion is then never reported.
- Keep one chain of waits. Before replacing it, stop the old one and check whether it has already reported.
- Before merging a PR that waited, repeat §1: what was true when the wait started may not be now.
