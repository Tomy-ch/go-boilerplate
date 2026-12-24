# The merge queue (lead)

Detail for `cluster-lead` §4. How to read CI is owned by `submit-pr` (*Check CI before waiting*), and how
to regenerate and resolve by `resolve-merge`. This file holds only what arises when several PRs are
merged together.

## 1. Before a PR enters the queue

Read it again yourself; the worker's report is a claim.

```bash
gh pr view <PR> --json state,isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,closingIssuesReferences,body
gh pr view <PR> --json comments,reviews
gh pr diff <PR> --name-only
```

| Check | Send it back when |
| --- | --- |
| Whose it is | It is not in the ledger's 担当. **Do not queue it**; ask the owner. The author does not tell you, since every window uses the same account |
| Files | It touches a path the approved plan does not list, or one outside `internal/`, `pkg/`, `database/` and `openapi/` under a plan the owner did not approve themselves |
| State | It is a draft, or conflicts with its base |
| Head | The SHA differs from the report: something was pushed afterwards |
| Base | It is not the line the cluster is working on. Do not retarget it; that is the owner's call |
| CI | An expected check failed, is still running, was cancelled, or never appeared. Judge by the checks the diff should have triggered, not by the count of green ones |
| Review | The PR does not say what `impl-review` and `test-review` covered, or which was declined and by whom |
| Commits after the last review | They change behaviour, a test's meaning, or how a conflict was resolved, and nobody reviewed them |
| Runtime verification | The PR says none of these: which requests were made, which of the two alternatives in `impl-issue` Step 8 was taken, or that no HTTP path changed — and in the last case the file list agrees |
| Issue links | An issue reported as 完了 is absent from `closingIssuesReferences`, and the link is not reported as pending |
| Bot comments | A finding is unanswered. Some scanners comment without failing a check. A notice that a bot could not run is not a finding |
| Local gates | Those left to CI are not named |

`mergeStateStatus` often reads `UNKNOWN` just after a push. Wait briefly and read again.

## 2. Stack the queue

Each PR's CI proves it against the base it ran on, not against the other PRs in the queue. Taking the
base into each PR in turn costs one CI run per PR, in series. Stacking them locally finds most
combination failures without that.

1. Create a disposable detached worktree at the tip of the release line. Never push from it, and do not
   lease a slot for it.
2. Merge each queued head in order. On a conflict, `git merge --abort`, drop that PR from the queue, and
   ask its worker to run `resolve-merge`.
3. Run the regeneration in `resolve-merge` Step 4 and the pin and migration checks in its Step 5.
4. `git status --short` must be empty. **A diff here means the release line would carry a stale artifact
   after a clean merge**: take the later PR out, merge the earlier one, and have the later worker take
   the base in and regenerate.
5. `git restore .`, then `git worktree remove` it from the lead's worktree. If git refuses because untracked
   files remain, put it under 所有者の段. An abandoned one counts as a window in the load band.

Judge each command by its exit code. `check | tail && merge` takes `tail`'s exit code, so the merge runs
after a failed check. A single queued PR whose base has not moved needs no stack.

Stacking does not run the full lint and test suite. After the batch, read the release line's own CI, and
treat a failure there as the first item in the queue.

## 3. Hand the batch to the owner

Agents do not merge: `gh pr merge` is denied. Do not run it through a script, `gh api` or another session either;
that is the same action by another path.

1. Read each `headRefOid` again. If one moved, go back to §1 for that PR.
2. Give the owner the batch in merge order. For each PR: one line on what it changes, anything they should look at
   first — files outside the four default directories, a decision marked 不在中の判断（要確認）, a check that did not
   run — and its command, pinned to the SHA that was checked:

   ```bash
   gh pr merge <PR> --merge --match-head-commit <照らした SHA>
   ```

   The pin makes GitHub refuse the merge if the branch has moved since. Order the PRs as they state.
3. When the owner says they are done, confirm each with `gh pr view <PR> --json state,mergeCommit`. A refused one goes
   back to §1. One that has become `DIRTY` goes back to its worker for the next batch.

Send a batch when it unblocks someone or when several PRs are ready, not one message per PR.

## 4. After each merge

- **Read the state of every issue the PR claimed.** Closing keywords act only when the base is the
  default branch. Close by hand only under D6 and on a 完了 verdict, and comment the evidence. On 一部 or 保留, leave it
  open; if a keyword closed it anyway, reopen it and say why.
- Tell the worker, who then writes the handover comment (`impl-issue` Step 9).
- Release the serialized resource the PR held, and notify the next holder. A worker that was waiting to
  add a migration takes the base in first, then picks its number.
- When a definition of the shared infrastructure changed — an image pin, a mounted configuration file —
  it does not take effect by itself. Restarting it interrupts every checkout, so propose a time to the
  owner.
- Automated PRs against the release line are not a worker's. Mention them to the owner; do not queue them.

## 5. Releases

Tags, new release lines, release notes and promotion to environment branches are the owner's. The lead
can report what has merged since the last tag and what is open. Once the owner starts a release:

- Hand over no more PRs for that line until they say it is done. A change merged after the notes were written
  ships unannounced.
- When a new line opens, list the open PRs still pointing at the old one and ask which move. After the
  owner decides, each worker merges the new line into its branch; changing the base alone does not
  re-test the PR against it.

## 6. Waiting

- Wait for CI in a background command, tied to a head SHA. When the head moves, start a new wait.
- Keep one chain of waits. Before replacing it, stop the old one and check that it has not already acted.
- Before handing over a PR that waited, repeat §1: what was true when the wait started may not be now.
