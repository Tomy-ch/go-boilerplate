# Merging in this repository (lead)

What `.claude/skills/cluster-lead/references/merge-queue.md` leaves to this repository. `local.md` is
`.claude/skills/cluster-bootstrap/references/local.md`.

**Between §2.2 and §2.3 of that file, ask the owner for the batch**: the rule *Merge* is in force. Act only on messages from windows
in the ledger's assignments, and raise anything else with the owner.
While this repository itself is being developed, read *While this repository itself is developed* in `local.md` first: it replaces the batch question. <!-- boilerplate-only:line -->

## 1. More checks before a PR enters the queue

| Check | Do not queue it when |
| --- | --- |
| Whose it is | It is not in the ledger's assignments. Ask the owner. The author does not tell you, because every window uses the same account. For automated PRs, see §2. The lead's own know-how PR is entered under the lead, which fixes it inside the same `/manage-skill` run |
| Files (`gh pr diff <PR> --name-only`) | It touches a path the approved plan does not list, or one outside *AI Modification Scope* of `AGENTS.md` without the owner's recorded approval |
| The owner's decision | It needed one that the ledger does not hold. Raise it on its own: a yes to the batch does not cover it |
| Runtime verification | The PR says none of the three things `local.md` *Checks and load* names, or says no HTTP path changed and the file list disagrees |
| Bot comments (`gh pr view <PR> --json comments,reviews`) | A finding is unanswered. A notice that a bot could not run is not a finding |
| Issue links | An issue reported as 完了 is absent from `closingIssuesReferences`, and the link is not reported as pending |
| Body | It does not describe this head: a condition already met, or a check still called pending |

**Right before each merge, run `make ci-verdict PR=<PR>`** from a checkout of the release line, because the command runs the code of
the checkout. Merge only when it passes and the head it prints is the head you checked above, with that head in
`--match-head-commit`. If the head differs, go back to the checks above. A green `ci-gate` or a CLEAN state is not enough: the gate may have passed without reading the other checks. The command
does not look at review threads, reviews, or findings outside GitHub Actions, so the checks above still apply.

Ask the batch question in the form `.claude/skills/cluster-lead/references/decisions-and-owner.md` §1 sets for that moment: `AskUserQuestion` when the owner has just written or nothing else can move, otherwise one question at the end of the reply. While the owner is away, open no dialog. Give each PR in merge order with its number, title, short head SHA, one line on what it changes, and the issues that the merge or the lead will close. The yes covers closing only the issues it was shown. Name
what the owner should look at: files outside the default scope, a `代理の判断`, a check that did not run, an automated PR. When
the owner approves only some, build the stacked tree again from those alone.

## 2. Automated PRs

Dependabot's PRs and the like have no holder, plan or report. Read this evidence in their place, and keep every other check.

| Check | Evidence |
| --- | --- |
| Whose it is | `gh pr view <PR> --json author` names the automation's app account, and the head branch is one it creates |
| Files | Only the manifests and lockfiles that ecosystem's update touches. Anything else goes to the owner |
| Head | The SHA the lead read during this check |
| Review | The owner's answer to the batch question, which names this PR as unreviewed. State the version change, whether it crosses a major version, and what the changelog says breaks |
| Runtime verification | The same answer. CI is the evidence |

Where the common text returns a PR to its worker, follow the Dependabot line of `local.md` *Files to regenerate*. The lead does
not fix the PR.

- A small one (`/cluster-worker` §5) may enter the queue on the record that `merge-queue.md` §1 describes. Any other needs, before it is queued, the owner's
  answer that names the PR and its head, or both reviews. Either way it merges only on the owner's answer above.
- Read each open thread. When it needs no change, the lead answers with the reason and resolves it. When it needs one, raise it to
  the owner.
- While the owner is away, leave a PR that the bot cannot fix open, and list it instead of closing it.

## 3. After the stacked tree and after a merge

- Remove the throwaway tree with `git restore .`, then `git worktree remove`, from the lead's worktree. When git refuses because
  untracked files remain, give the step to the owner. A tree left behind counts in the load band.
- After the batch, read the release line's own CI. A failure there comes before the next PR in the queue.
- Release the serial resource the PR held and notify the next holder.

## 4. Before the owner leaves

If the owner is still answering, ask one round with `AskUserQuestion` on what would stop the work: standing answers an open
assignment is about to need, plans that wait for approval, and whether the harness will prompt for `git fetch`, `gh pr comment`,
`gh pr ready`, `gh issue close` or `git worktree remove`. Say that nothing merges until they return unless their own words name what may, and give the workers work
that does not depend on a merge. Have the verified batch ready as one question for their return.

## 5. Noticing a window that waits for a person

A window stopped on a permission prompt or a question sends nothing. Keep this running as one background command, so that nothing
is spent until a window has waited for about a minute:

```sh
.claude/skills/cluster-lead/scripts/watch-waiting.sh <略称>-worker
```

When it ends with 0, tell the owner which window waits and for what, in one line. The lead does not answer the prompt. Start the
command again at once, and name the reported windows after the interval, so that it goes on watching the others:

```sh
.claude/skills/cluster-lead/scripts/watch-waiting.sh <略称>-worker 60 <報告済みの窓の名前>
```

A named window is reported again only after it has run and then waits again. When the command ends with 2, it could not read the list,
so nobody knows whether a window waits: read `claude agents --json` once by hand, and start it again. Do not poll otherwise.

## 6. Limiting how many PRs run CI

`local.md` *Checks and load* sets the limit. `make ci-queue` shows every open PR, whatever its base, in the order its CI started, with how many of its
checks run, wait, succeeded, failed or were stopped. It only reads. Run it at each event below, instead of keeping the state in memory or
polling.

**The limit is on the PRs of this cluster that run CI at the same time, not on how many PRs are open.** Never make a worker wait for a place before it
opens a draft PR or pushes. Let it go ahead, and stop what exceeds the limit at once.

| Event | What to do |
| --- | --- |
| A worker reports `CI 開始` (a new PR, or a push) | Run `make ci-queue` at once. While the PRs that run or wait are more than the limit, stop the one that started last: `make ci-hold PR=<PR>` |
| A PR's CI finishes, green or red, or the PR is merged or closed | Resume the next stopped PR: `make ci-resume PR=<PR>`. Do not wait for the merge: a PR whose CI has ended uses no place |
| A merge makes a running PR conflict, or its worker is about to push a fix | Stop it. Its results would be thrown away. It takes its place again with the new push |

- **How many.** The number of workers in the ledger's assignments, but never below 3 or above 5: up to 3 workers give 3, 4 give 4, and 5 or more
  give 5. Work it out again when the cluster grows or shrinks.
- **Which one resumes first.** The one that other work waits for, then the one that started first. Record the order under 直列の資源 as
  `CI の枠`.
- **Before you resume a PR, check whether it conflicts with its base now.** If it does, do not resume it: its worker takes the base in and pushes.
  Resumed checks test the merge commit of the original run, so when the base has changed in a way that matters to the PR, have the worker
  take it in and push instead of resuming.
- Nothing resumes by itself. Run `make ci-queue` after each of these events, and resume a PR whenever a place is free.
- Do not stop a PR that has only a few checks left, even when it started last: stop the next one instead. This chooses which PR to stop. It never
  allows more PRs than the limit.
- Stop and resume only PRs in the ledger's assignments. Leave the runs of the release line, automated PRs and other people's PRs alone,
  and count them only as load.
- **A stopped PR can still show a green `ci-gate`**, because the gate may have finished before the stop. `make ci-verdict` rejects it
  while a check it counts is cancelled. Resuming runs only the
  stopped checks again, and `ci-gate` after them if it was stopped too, also when it had ended in failure because of the stop. The checks that had already succeeded keep their result.
- A push to a stopped PR starts all its checks again. Stop it again unless a place is free.
- Tell the worker in one line when you stop or resume its PR. Without it, the worker reads the cancelled checks as failures.
