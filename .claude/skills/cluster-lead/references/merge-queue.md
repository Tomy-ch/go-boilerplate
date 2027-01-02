# The merge queue (lead)

Details for `/cluster-lead` §4. The rules of merge themselves (never merge a PR whose verification failed) are owned by
`AGENTS.md` *Git conventions*. This file holds the procedure for when the lead runs several PRs through together. How to call
the repository's checks is in `local.md` *Checks and load*, and promotion is in the file `local.md` *Promotion* names
(`local.md` is `.claude/skills/cluster-bootstrap/references/local.md`).

The lead may keep helper scripts that automate this procedure outside the repository (under `tmp/` in its own
worktree, for example). Even when relying on a script, do not drop the checks below.

## 1. Checks before putting `merge 可` in the queue

Do not arm an automatic merge before the worker's `merge 可` arrives: a review finding can still come after CI is green. Do not
queue on the strength of the report either. Re-read.

```sh
gh pr view <PR> --json headRefOid,headRefName,mergeStateStatus,baseRefName,body,closingIssuesReferences,isDraft,mergeable
gh pr checks <PR> --json name,state,link
```

- **The head SHA matches the report.** If it differs, the worker pushed afterwards. Have it report again with the new
  head.
- **The base is the live release line** (`local.md` *Names* has the command that returns it). If it is not, do not queue the
  PR. A PR left on the old line right after the next line was cut is retargeted as `local.md` *Promotion* says. Raise it to the
  owner when that section leaves retargeting to the owner or does not say, and raise any other base to the owner. Queue
  such a PR only on an answer that names its base, and in a queue of its own: §2.2 and §2.3 then run with that base in place of
  the live release line, in the checks' inputs too. This item does not apply to promotion PRs.
- **Read CI from a freshly fetched list.** How to count green (including handling cancelled sibling runs) is owned by
  `/cluster-worker` §3.
- **The declared required checks reported on that PR.** If the PR's base is old, checks added since then have not run.
  Match the declared check names on the current line (`local.md` *Checks and load*) against the PR's check names. Separate
  those skipped because the path did not select them from those that do not exist. If any are missing, have the worker
  take in the release line.
- **Closing and reopening a PR can leave the merge ref on the old base** (`gh run rerun --failed` also uses the same
  SHA). If you are counting on a fix on the base side, have the worker push a new head that takes it in, and confirm it
  from the checkout line in the job log (`Merge <head> into <current-line-head>`). Use reopening only to start CI on a
  head that has no run.
- **Review records.** The body has the impl and test review records (scope, model, handling of findings) separately.
  Check that each of the two meets the conditions of `/cluster-worker` §5. Accept a skipped one only in the form of the `省略と見積もり` (skipped, with estimate) section (`/cluster-worker` §5). Commits added
  after the last review (CI fixes and conflict resolutions included) have been reviewed. If a take-in or conflict
  resolution added a fix that changes the meaning of functionality or tests, have just that fix reviewed before merge.
  Without records, do not queue it. Send a merged PR with no records to post-hoc review.
- **A PR opened by automation (Dependabot and the like) has no worker to write those records or send `merge 可`.** The lead reads the whole
  diff at its head and writes the record as a comment on the PR headed `省略と見積もり`: the head SHA, what changed, what was
  checked, each skipped skill, the reason and the expected return. The automation can rewrite the body, so the comment is
  the copy that lasts. Where `AGENTS.md` requires the record in the body, write it there too, and before the merge check that it is
  still there and that a CI run the edit started, if any, is green. When the stricter rule *Choice of reviews* is on, its §3 applies here too. The comment stands in for the review records and the report only when all of
  these hold; the other items of this section apply unchanged.
  - The PR and every commit on it come from the automation. The commands print `Bot` and its login, then the author, the committer and
    the signature check of each commit: the same bot, `web-flow` or that bot, `true`. With anything else, the PR goes through both reviews first.

    ```sh
    gh api "repos/{owner}/{repo}/pulls/<PR>" --jq '"\(.user.type) \(.user.login)"'
    gh api --paginate "repos/{owner}/{repo}/pulls/<PR>/commits" --jq '.[] | "\(.author.login) \(.committer.login) \(.commit.verification.verified)"'
    ```

  - The change is small in the sense of `/cluster-worker` §5. For any other, `AGENTS.md` *Review arrangement* asks the owner
    before a review is skipped: put the question with what the lead read, and queue it only on an answer that names the PR
    and its head. Otherwise have a worker run both reviews.
  - The head is still the one that was read. When the automation rebuilds the PR, read it and write the record again.
- **Read the bot comments on the PR.** Tools sometimes put findings only in comments, not in checks (`local.md` *Checks and load*).
- **Public wording** (`/cluster-worker` §7). The wording for where a decision came from
  (`.claude/skills/cluster-lead/references/decisions-and-owner.md` §2).
- **Avoid misreading the state.**
  - A worker's PR is a draft until the lead turns it ready for the merge (§2.3). Read `isDraft` to tell. A draft can report BLOCKED while its checks run, and
    CLEAN once they are green. BLOCKED alone does not say why: look at the checks, a cancelled run's rows and a missing
    approval one by one. Do not return a PR only
    because it is a draft. Judge a draft by its checks and conflicts, and read the state again after turning it ready
    (§2.3).
  - A PR that waits for an approval does not become CLEAN without it. `local.md` *Names* says which PRs can wait and who
    approves. When the PR does wait, ask that approver after the checks pass, also when you see it only after turning the
    PR ready. The lead does not approve in the approver's place.
  - **An unresolved review thread can keep a PR BLOCKED while every check is green**, when the ruleset requires threads to be
    resolved. The command prints the ID of each unresolved thread; none exist only when it prints nothing and exits 0. A PR that
    has any goes back to the worker, who answers each thread and resolves it.

    ```sh
    Q='query($owner:String!,$repo:String!,$pr:Int!,$endCursor:String){repository(owner:$owner,name:$repo){pullRequest(number:$pr){reviewThreads(first:100,after:$endCursor){pageInfo{hasNextPage endCursor} nodes{id isResolved}}}}}'
    gh api graphql --paginate -F owner='{owner}' -F repo='{repo}' -F pr=<PR> -f query="$Q" --jq '.data.repository.pullRequest.reviewThreads.nodes[] | select(.isResolved | not) | .id'
    ```

  - Right after a push, `mergeStateStatus` can return UNKNOWN. Wait a moment and read it again.

## 2. Running the queue

### 2.1 Is a promotion running?

Merging into the line in the middle of a promotion can stop the running promotion. **Before merging, see whether a promotion
is running** (`local.md` *Promotion* names how to look). If one is, only receive the `merge 可` reports and line them up, and
wait for the promotion to end.

### 2.2 Run on a stacked tree

Re-taking-in one PR at a time and waiting for CI piles up one CI wait per PR, serially. Instead, stack the queued PRs
locally and find what breaks in combination before merging.

1. From the head of the live release line, make a throwaway tree (a detached worktree under the lead's worktree, or a
   clone). The next step merges in it, so a copy without its own git data does not do. Never push from this tree.
2. Merge the heads of the queued PRs in order. Take a PR that conflicts out of the queue and ask its worker to take in
   the line. **Whenever a PR leaves the queue, for whatever reason, take out the PRs whose body
   says they come after it, and rebuild the stacked tree from the rest** — the checks can pass on a dependent PR alone, so
   they do not catch a wrong order.
3. On the stacked tree, run every check that `local.md` *Checks on the stacked tree* lists. GitHub's `pull/<N>/merge` can
   stay on an old base, so do not use it as the tree to check.
4. **Read the verdict from the exit code.** Write the output to a file, look at rc, then proceed to merge. The form
   `check | tail -2 && merge` looks at tail's exit code when pipefail is off, so the merge runs even when the check
   fails.

### 2.3 Merge one after another

- **Before each merge, read the line's own verification, where it has one: the last run that finished, leaving out cancelled ones.** While it is red, merge only its fix: a red line stops
  the promotion and hides what the next merge breaks.
- Merge one after another without re-taking-in, as long as the ruleset does not require an up-to-date branch (`local.md`
  *Names*). Wait for PRs whose CI has not
  finished; skip PRs that fail or conflict, and return them to the worker. A conflict is
  `mergeable` CONFLICTING. For a draft, judge CLEAN or UNSTABLE only after turning it ready (below); a PR that is then
  neither is skipped and returned too.
  However, a PR that waits only for an approval goes to the approver (§1), and a cancelled sibling run is the lead's
  (`/cluster-lead` §4).
- **When the ruleset does require an up-to-date branch, merge one PR at a time.** Each merge leaves the next PR behind its base.
  Answer a PR that is behind, the first one included, `差し戻し（base の取り込み）`; its worker takes in the base, waits for CI and reports the new head, and it goes
  through §1 again. The stacked tree is still worth building first: it shows which PRs break together before the waiting starts.
- **If repository settings or an environment were changed temporarily since the last merge**, do the check of `local.md`
  *Environment* before this merge.
- **Re-read the PR right before merging it, then pin the merge to the checked head.** `--match-head-commit` pins only the
  head; it does not stop a base that was switched after the check. The merge method is merge (`local.md` *Names* has
  the ruleset that allows it).

  ```sh
  gh pr view <PR> --json headRefOid,headRefName,baseRefName,isDraft
  ```

  Compare the head, the head branch name and the base with those from §1. Only when all three match, turn the draft ready
  (skip this for a PR that is not a draft) and read the state again.

  ```sh
  gh pr ready <PR>
  gh pr view <PR> --json headRefOid,mergeStateStatus
  ```

  Right after `gh pr ready` it can be UNKNOWN; wait a few seconds and read it again. When it is CLEAN or UNSTABLE, run the merge as a separate command.

  ```sh
  gh pr merge <PR> --merge --match-head-commit <照らした SHA>
  ```

  - If the base or the head branch name differs from what you checked, go back to §1, even when the new base is another
    release line. The stacked tree was built on the old base.
  - If `headRefOid` moved, have the worker report again with the new head.
  - If the PR does not merge after it was turned ready, turn it back into a draft (`gh pr ready <PR> --undo`) before
    returning it to the worker. A PR that waits only for an approval stays ready; once it is approved, start again from the
    re-read right before the merge.
- **Do not add `ready_for_review` to the triggers of the checks for PRs to the release line.** Turning a draft ready right
  before the merge would start every check again and hold the merge until they finish.
- **PRs that delete neighbouring lines of the same declaration always conflict with each other.** Do not put them in one
  batch. Merge one, have the worker of the next one take in the line, then merge that one.
- For a PR that went DIRTY by conflicting with a PR merged before it, ask the worker to take in the line, and put it in
  the next batch.
- Put a PR skipped by a transient GitHub GraphQL failure back into the next batch.
- Place a PR that presupposes another PR's merge later, following the order in its body. When a new decision removes
  the reason for the ordering constraint, review the order.

## 3. After the merge

- **The lead closes issues** (the closing-out row of `/impl-issue` in `/cluster-bootstrap` §2). Closing keywords work only when
  the base is the default branch. After the merge, read the issue's state; if the verdict in the `merge 可` report is
  complete and the issue is still open, close it as completed and comment with the grounds. If the verdict is partial
  or on hold, do not close it. The worker who was told of the merge writes the hand-off comment.
- If an umbrella issue, or an issue with follow-up work left, was closed by `Fix: #N` in a title or `Closes #N` in a
  commit body, reopen it and comment.
- Check the signal ledger, and answer the worker who handed the PR over with `merge 済` as soon as it is merged: the worker
  stamps the merge time on that answer, and starts the cleanup of its worktree. Say there whether its next assignment goes on in the same worktree. On its report, remove the worktree
  (`/cluster-bootstrap` §4). Tell it the result of a promotion separately.

## 4. Waiting mechanisms

Pitfalls when waiting for a merge or promotion to end with a background command. Shell quirks themselves are owned by
`.claude/skills/cluster-worker/references/shell.md`.

- **Keep waits in one serial chain.** Do not tie a wait to an argument of another wait's command line. When reordering,
  stop all the later waits first, then start them again. Before stopping one, confirm with `gh pr view --json state`
  that it has not already merged.
- Do not write the name you match with `pgrep -f` in the wait's command line itself. It matches itself and keeps
  waiting with the condition never satisfied. Put the name to match only inside the script file, and look at the PR's
  state with `gh pr view --json state`.
- Do not use `&` inside a background Bash. The mechanism is detached, and the completion notice never comes.
- Stop a mechanism that waits for CI on the head SHA. When a push moves the head, rebuild it on the new head.
