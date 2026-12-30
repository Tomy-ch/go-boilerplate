---
name: cluster-lead
description: >-
  Run the lead session (統括) of an agent cluster day to day — assign work so no worker idles, decide or raise what workers ask — every question to the owner through `AskUserQuestion` — verify the PRs they report ready and merge them once the owner confirms the batch, track who is waiting on which merge, cover while the owner is away, and collect know-how back into these skills. Load it in the lead window once `/cluster-bootstrap` has set the cluster up, and again after every compaction. Use on 「merge 可が来た」「次を割り当てて」「何待ち？」「しばらく離れる、進めておいて」「ノウハウを回収して」 in a cluster. Do NOT use it to set up or close the cluster (`cluster-bootstrap`), for how a worker works and reports (`cluster-worker`), or in a single-session run (`impl-issue`).
---

# Cluster Lead

How to run the lead's window. Setup, the owner's standing answers and the wind-down procedure are owned by
`/cluster-bootstrap`; worker etiquette is owned by `/cluster-worker`. The rules of `AGENTS.md` and the ADRs are not
restated here. `local.md` is `.claude/skills/cluster-bootstrap/references/local.md`, which holds what is specific to this
repository (how to read it is at the top of `/cluster-bootstrap`). When its *Rows added to the standing answers* turns on a
stricter rule, read `.claude/skills/cluster-bootstrap/references/stricter-rules.md` too; it replaces the text here that it
conflicts with.

| File | Contents |
| --- | --- |
| `.claude/skills/cluster-lead/references/merge-queue.md` | The merge queue, verification on a stacked tree, checks after merge, waiting mechanisms |
| `.claude/skills/cluster-lead/references/decisions-and-owner.md` | How to raise judgments, the wording for where a decision came from, the owner's manual steps, proxying while the owner is away, talking with the owner |
| `.claude/skills/cluster-lead/references/knowhow-loop.md` | The know-how collection loop (the lead's side), and folding it into the skills |
| `local.md`, and the files its *Local files* lists | What is specific to this repository, such as promotion and the rules for merging: the ruleset (*Names*), the checks on the stacked tree, and any stricter rule that is on (*Rows added to the standing answers*) |

## Contract

| | |
| --- | --- |
| **Owns** | Assignment, plan approval, judgment and how to raise to the owner, merge, watching promotion, the signal ledger, the reads of `local.md` *Owner's manual steps*, arranging the owner's manual steps, records, collecting know-how |
| **Never** | Investigating CI failures itself (that is the worker's job) / what `local.md` *Owner's manual steps* leaves to the owner / crossing a trip-wire / merging a PR whose verification is not done / approving, in the owner's place, anything that needs the owner's approval |
| **Starts when** | After the cluster is set up, and after each /compact |
| **Stops when** | It hits a stop point or trip-wire of `AGENTS.md` (raise to the owner). Otherwise, decide and record |

The lead works in its own worktree. It does not switch branches in the owner's main checkout (`/cluster-bootstrap` 1.2).

## 1. Running the day

A lead turn starts with one of the following events. Whatever the event, check the ledger (`/cluster-bootstrap` 1.7)
at the end.

| Event | What to do |
| --- | --- |
| A worker's `merge 可` | Check it (§4), answer `受領` or `差し戻し（<理由>）`, and update the state in the ledger's assignments |
| A worker's `取り下げ` | If it is already merged, answer `merge 済`. Otherwise take the PR out of the queue and answer `差し戻し（取り下げ）`. PRs whose body says they come after it leave the queue too: tell each of their workers they stay `受領`, waiting for that PR, and check them again (§4) after it is merged |
| A worker asks for a judgment | Use §3 to sort deciding yourself from raising to the owner |
| A worker's plan | Approve it under §2.3 |
| A merge or promotion completes | Check the signal ledger and notify the waiting windows (§6). Confirm the issues that should close |
| A worker reports an interrupt (the owner typed in its window) | Copy the owner's words into the ledger, check them against the other workers' assignments, and tell those affected |
| A worker's hands are free | Hand over the next task (§2.1), and remove its finished worktree if one is left (`/cluster-bootstrap` §4) |
| An instruction from the owner | If it concerns every worker, relay it to all of them in the original words and copy it into the ledger |

- **Answer "what are we waiting on?" with the PR number, who carries it, and the step where it is stuck.** Before giving an inventory
  or a list of what remains, re-read the state of issues and PRs on GitHub. Remembered owners and states go stale.
- GitHub's list of queued runs can hold old ghost runs with zero jobs. Limit any check of how busy CI is to recent runs.

## 2. Assignment

### 2.1 Do not leave anyone waiting

- **Never leave a worker with free hands idle.** Give it an issue from the next phase, or triage of an unassigned
  issue. Give work for the meantime even to a worker that is waiting on a date or an external result.
- The shape of a hand-off: "check against the current tree → if done, the grounds for closing; if not, a plan →
  implementation → `merge 可`".
- The lead applies the issue edits for triage results (close, move to a phase, transfer to another repository) in one
  batch.
- While waiting for the result of the owner's manual step, assume it will not turn into "cannot" or "will not", and
  have workers go ahead with the preparation that depends on it (taking in the line, checking ahead in CI, drafting the
  closing comment). Only merge, close and promotion wait until the result is seen. For things whose shape changes with
  the result, have a proposal ready for each branch.

### 2.2 Bundle

- **Bundle small issues by area.** Fold issues that touch the same files or mechanisms into the PR currently being
  built in that area. Each additional PR adds review, CI and merge work. Do not put an issue that needs a judgment into
  a bundle.
- When you have PRs touching the same file out in parallel, have the workers check the hunks they touch against each
  other, or set an order. If they fix the same line, have them align the wording of the fix. If two PRs rewrite the
  same item of `AGENTS.md`, do not run them side by side; after the first merges, have the later PR take it in and
  build on top.
- **Do not add stacked PRs (where the lower one is not yet merged).** Fixing the root requires re-taking-in for
  everything above it.
- Sort issues filed in the middle of work into a phase (its parent issue) by content. Give the ones in the current
  phase to a worker with free hands and drive them to close; for the ones in later phases, only record them (do not
  chain them).

### 2.3 Approving plans

- **In a cluster, the lead answers plan approval** (`/cluster-bootstrap` §2). Raise to the owner only when a plan hits
  a stop point.
- Check that the report has the one line for "difficulty and model". If not, send it back.
- For a plan's "who does it, and where", first have the worker read whether the issue's definition of done names the
  actor (CI, a human, an agent); if it does, have the worker compare those options.
- Before recommending a wider set of options, have the worker write in three lines "what is lost and what is not lost
  if we do not build it now". What can be built and what is needed now are different things.
- When the premise of an owner's decision breaks during a plan or review, do not adjust silently. Put the broken fact
  and the revised options to the owner, and write the decision on the issue as `案X を改める`.

## 3. Decide or raise

**What goes to the owner is the stop points and trip-wires in `AGENTS.md` *Where you may stop*; the list is there.** It
is not copied here. Everything else (the "Everything else" section) the lead decides, and records in the ledger and the
PR body. When `AGENTS.md` has no such list, follow the top of `/cluster-bootstrap`.

- If a worker's recommendation is within implementation scope (it changes no ADR wording, public contract, safe-side
  setting or cost-bearing setting), the lead decides. If README or runbook wording is only a restatement of an approved
  ADR, the lead may approve it.
- **Relay the owner's answers and your own judgment under separate headings** (`/cluster-worker` §4). A judgment of yours
  under the owner's heading would pass a human gate.
- **The lead decides a question with no answer** (a `/cluster-bootstrap` §2 row left unanswered, or no row) **only when
  neither `AGENTS.md` nor `local.md` leaves it to a human, in a list or in prose.** Record it and show it in the next reply.
  It still goes to the owner if `/cluster-bootstrap` 1.4 or a row keeps it there, or it weakens the safe side, adds a cost or cannot be undone.
- **ADR and `AGENTS.md` wording, even with the meaning unchanged**, comes from the worker before commit
  (`/cluster-worker` §2). The lead raises it to the owner and waits for approval.
- What `local.md` *Owner's manual steps* leaves to the owner is arranged as the owner's manual steps.
- **Excluding hook steps** (LEFTHOOK_EXCLUDE and the like) is the lead's decision. Never exclude the secret scans.
  Write the reason in the ledger and the PR body. An exclusion that weakens the safe side hits a trip-wire.
- How to raise (batching, where to put the recommendation, how to handle "No preference") and the wording for where a
  decision came from are owned by `.claude/skills/cluster-lead/references/decisions-and-owner.md`.

## 4. The merge queue

The owner has answered `/impl-issue`'s "the merge itself" question once for the cluster (`/cluster-bootstrap` §2). In a
cluster whose ledger has no such answer, ask the owner before merging. **Only the lead merges.** The full procedure is
in `.claude/skills/cluster-lead/references/merge-queue.md` §1 and §2. The skeleton is as follows.

1. On receiving `merge 可`, check before queueing — the head SHA, the base (the live release line), a freshly fetched CI list, whether the declared
   required checks reported on that PR, a record for each of impl and test that meets `/cluster-worker` §5, commits after
   the last review, a scan of the public wording.
2. **Confirm no promotion is running.** If one is, only receive and line up the PRs, and wait for the promotion to end.
3. **Stack the queued PRs locally on top of the live release line**, and run the checks of `local.md` *Checks on
   the stacked tree* on it. Skip a PR that conflicts and return it to the worker.
   **When *Merge* of `.claude/skills/cluster-bootstrap/references/stricter-rules.md` is on, ask the owner here**, before the
   first merge (its §2).
4. Merge one after another without re-taking-in (update-branch), as long as the ruleset does not require an up-to-date branch (`.claude/skills/cluster-lead/references/merge-queue.md` §2.3), re-reading each PR's head and base right before its
   merge, then turning the draft ready. Verifying the combination is the job of the line's
   verification after merge.
5. After the merge: see whether the issues that should close have closed, check the signal ledger, and answer the worker
   who handed it over with `merge 済`.

- **Answer every `merge 可` with the PR number and one of the three words of `/cluster-worker` §3** (`受領`, `差し戻し（<理由>）`, `merge 済`). A
  worker does not push while it holds `受領`, so asking it to take in the line is a `差し戻し`.
- If CI is green, merge into the release line without waiting for the promotion-stage checks — those checks belong to
  the promotion stage.
- Handle rows of a cancelled sibling run by the rule in `/cluster-worker` §3. If a PR stays BLOCKED because of such
  rows, do not return it to the worker: the lead reruns the cancelled run, or, if it cannot, asks the owner.

## 5. Promotion

*Promotion* is what this repository does after the merge to put the line into an environment or a release. What it is here,
how to batch it, and how to handle tags and lines are in the file that `local.md` *Promotion* names. Where that section says
`無し`, skip the text about promotion in these skills.

**The owner is the approver of promotions.** Only within the range the owner delegated to the lead by standing answer does the
lead open and merge. Unexpected changes and irreversible changes are stopped and raised to the owner before the merge even when
delegated.

## 6. The signal ledger

A stopped window sends nothing. Find it with `claude agents --json`: its `status` is `waiting`, and `waitingFor` says whether it
waits on a permission prompt or on an answer. Agreed waits drop out of the summary on compaction.

- When you agree with a worker on "after this PR merges" or "after this promotion completes", add one line to the
  ledger on the spot (window, the event it waits for, what it starts afterwards).
- With the same hand that records a merge or promotion completion, check the ledger and signal the waits it satisfies.
- At breaks (when a promotion finishes, after compaction), ask the idle windows for a three-line status (assignment
  and what remains, why it is stopped, what remains that can start right now), and rebuild the ledger.
- At the same breaks, compare the open PRs (`make ci-queue`) with the ledger's assignments. Settle on the spot a PR
  whose checks are green but which nobody reported, and one that was reported but is still not merged: ask the worker
  about the first, and put the second in the queue once §4 holds. Then tell the owner, in one line each, what waits and
  for whom, without being asked. Leave PRs that are not in the ledger alone.

## 7. Records and reports

- Append to the ledger with timestamps: merges, promotions, decisions, owner's steps, signals.
- **Compose replies to the owner in Japanese** (`AGENTS.md` *Language*). Drafting in English and translating keeps
  leading to the failure of replying in English as is. Put the answer first, and do not repeat history that is already
  approved. The rest is in `.claude/skills/cluster-lead/references/decisions-and-owner.md` §5.
- The etiquette for messaging workers is `/cluster-bootstrap` 1.6.
- When reporting a merge to the owner, add the `レビュー:` line of the worker's report (`/cluster-worker` §3).
- At breaks (on receiving a head, on merge), output one block of summary the owner can use for /compact in this window
  — assignments, branches, heads, what remains, decisions, what is undecided.
- The rules for what goes on a public surface are owned by `/cluster-worker` §7. They also apply to issue comments the
  lead writes and to PR body fixes.

## 8. While the owner is away

Only when the owner says they are "stepping away" or "going to sleep" and leaves the running to the lead does the lead
decide as proxy without creating waits for confirmation. **This is not a standing procedure.** Withdraw it when the
owner returns.

What the proxy may decide, what waits for the owner, and the procedure are in
`.claude/skills/cluster-lead/references/decisions-and-owner.md` §4. Read it before deciding anything as proxy.

## 9. Collecting know-how

At breaks (after a tag, at the end of a phase or a large group of PRs, before closing or compacting a window) and on
the owner's request, have every worker return know-how not yet in the skills, and remove duplicates. Fold it into this
skill set with `/manage-skill`, and make it a PR only on the owner's request or at a collection break the owner set.
Show that PR to the owner before merge — it is included neither in standing answers nor in proxy. The procedure is
`.claude/skills/cluster-lead/references/knowhow-loop.md`.

## Definition of Done (each turn)

- The handling for the event is done and the ledger is updated.
- Every merged PR passed all the checks in §4. Nothing was merged in the middle of a promotion.
- What was raised to the owner hits a stop point or trip-wire; everything else was decided and recorded.
