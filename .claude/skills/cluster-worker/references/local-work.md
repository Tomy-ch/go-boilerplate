# Working in this repository (worker)

What `/cluster-worker` leaves to this repository. `local.md` is `.claude/skills/cluster-bootstrap/references/local.md`.

## 1. Continuing an existing PR

- Confirm with `git branch --show-current` that this worktree is on the PR's branch. If another worktree holds it, tell the lead:
  the window has to be started there.
- Take the base from the PR's `baseRefName`. Enter at the first step of `/impl-issue` whose result is missing from the PR or its
  records.
- After a compaction or a restart, read the run record before touching anything, as `/impl-issue` says for resuming. Do not lease
  the slot again only because the session resumed.

## 2. An assignment with no issue

It does not go through `/impl-issue`, so what *AI Modification Scope* of `AGENTS.md` permits by default is its whole surface
unless the owner approved more. The order is: a written plan if the first instruction asks for one, implementation,
`/settle-comments`, `/commit`, the reviews, `/submit-pr`, runtime verification when an HTTP path changed, then `merge 可`. Clean up temporary
databases and files as `/impl-issue` Step 9 says.

## 3. A second assignment in the same worktree

- The slot's databases still hold the first assignment's migrations. Lease again as `local.md` *Workspace* says.
- Confirm that the post-checkout hook synced `vendor/`.
- Copy the previous assignment's records out of the way. Do not overwrite them.

## 4. When to open the PR

Once the branch has a commit worth showing, the worker may push it and open the draft early, so that CI runs the tests that do not
run locally. Write the PR into the run record as soon as it exists, and tell the lead its number. The reviews, and
runtime verification when an HTTP path changed, still come before `merge 可`.

**Report every start of CI at once**, a new PR and each push alike, because the lead limits how many PRs run CI (`local.md` *Checks and
load*):

```text
#<PR>（worker<N>）: CI 開始 head <SHA>
```

- **Do not wait for a free place before you open the draft or push.** The limit is on the PRs of this cluster that run CI at the same time, not on how
  many PRs are open. The lead stops what exceeds it.
- The lead may stop the checks of your PR and resume them later. Stopped checks show as cancelled, and `make ci-verdict` does not pass while a check it counts is cancelled. That is
  not a failure: do not run them again yourself, and do not push only to start them.
- Put the fixes you have into one push. When you know that you will push again, tell the lead, who can stop the current run.

## 5. What an override cannot do

No override from the lead lets a worker merge a PR or mark it ready, and none beats `AGENTS.md` or `local.md`. When they conflict,
stop that item and tell the lead.
