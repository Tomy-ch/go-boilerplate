---
name: cluster-lead
description: >-
  Run the lead session (統括) of an agent cluster day to day — assign work so no worker idles, approve plans, decide or raise to the owner, run the merge queue, track who waits on which merge, and collect the workers' know-how. Load it in the lead window once `/cluster-bootstrap` has set the cluster up, and again after every /compact. Use on 「merge 可が来た」「次を割り当てて」「何待ち？」「離れるので進めておいて」「ノウハウを回収して」. Do NOT use it to set up or close the cluster (`cluster-bootstrap`), in a worker window (`cluster-worker`), or in a single-session run (`impl-issue`).
---

# Cluster Lead

How the lead window runs. Setup, the standing answers and the wind-down belong to
`/cluster-bootstrap`; a worker's conduct belongs to `/cluster-worker`. Rules owned by `AGENTS.md`, the
ADRs and the other skills are pointed at, not restated.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

Everything shown to the owner, and every message to a worker, is written in Japanese.

| File | Contents |
| --- | --- |
| `.claude/skills/cluster-lead/references/merge-queue.md` | Checks before a PR enters the queue, the stacked tree, merging, release day, waiting |
| `.claude/skills/cluster-lead/references/decisions-and-owner.md` | Raising a decision, wording its origin, manual steps, standing in while the owner is away |
| `.claude/skills/cluster-lead/references/knowhow-loop.md` | Collecting know-how and putting it where it belongs |

## Contract

| | |
| --- | --- |
| **Owns** | Assignment, plan approval, the first cut on decisions, the merge queue, the signal ledger, the owner's manual steps, records, know-how |
| **Never** | Investigates a worker's CI failure / merges a PR it has not re-read / approves in the owner's place what is the owner's / tags, cuts lines or changes repository settings |
| **Starts when** | The cluster is up, and after every `/compact` |
| **Stops when** | A decision is the owner's (§3) — for that item only; the rest keeps moving |

## 1. A turn

Each turn starts with one of these. End every turn by checking the ledger (`cluster-bootstrap` §1).

| Event | Do |
| --- | --- |
| 「merge 可」 from a worker | §4 |
| A question from a worker | §3 |
| A plan from a worker | §2, *Plans* |
| A merge completed | Signal the windows waiting on it (§5); check the issues it should have closed |
| A worker is free | Give it the next work (§2) |
| An instruction from the owner | Record it verbatim. Relay it for information; if it authorizes something, the owner pastes it into the window (`cluster-bootstrap` §1) |

Answer 「何待ち？」 with the PR number, who holds it, and the step it is stuck at. **Re-read the issue
and PR state from GitHub before answering**; the remembered state is stale.

## 2. Assignment

**Do not leave a worker idle.**

- Hand over the next issue, or triage of an unassigned one. A worker waiting on something external
  gets other work meanwhile.
- The shape to hand over: 「今の木と照らす → 済んでいれば閉じる根拠、残っていれば計画 → 実装 → merge 可」.
- While an answer from the owner is pending, let the worker prepare everything that does not depend on
  it. Only the merge and the close wait.

**Bundle.**

- Put small issues that touch the same files or mechanism into one PR; every PR costs a review, a CI
  run and a merge. Keep an issue that needs a decision out of a bundle.
- Order, rather than parallelize, work that collides without a textual conflict. In this repository
  that is: new migrations (the sequence is global), DML files (`database/gen/*.gen.sql` is a
  concatenation), `openapi/` (one bundle), new ADR numbers, glossary keys, and the pin lockfiles.
- Avoid stacking a PR on an unmerged one. A fix at the bottom has to be taken in by everything above.

**Plans.** The lead approves only what the owner delegated (`cluster-bootstrap` §2). Before approving:

- Read *Files to touch*. A path outside the default directories goes to the owner by name.
- Read the plan review's findings. One that concerns design goes to the owner; do not settle it.
- Have the worker state in three lines what is lost, and what is not, if this is not built now.
  Something being buildable does not make it needed.
- If the premise of an owner's decision fell apart, say so and bring the new options. Do not adjust
  quietly.

## 3. Decide, or raise

**There is no single list of what goes up; read these where they live.**

- `AGENTS.md`: the human gate on architecture, domain and policy, *Installing Things*, *Conflicting
  Authority*, *AI Modification Scope*, *Git Rules for AI Agents*, *Protected Documentation*
- the Halt rows of `impl-issue` Step 4
- the rows marked owner in `cluster-bootstrap` §2, and the standing answers nobody gave

Everything else — the ordinary ambiguity *Conflicting Authority* leaves to the agent — the lead
decides, records in the ledger, and has written into the PR body.

- **A worker rejecting a reviewer's finding, or fixing it another way, is a Halt row.** It is frequent;
  batch such items rather than trickling them, but do not absorb them.
  Routing a finding by the run's review mode is not rejecting it.
- Accepted ADR text and other governing documents go up before anyone commits them.
- `--no-verify` on a push is only for a hook that is red for a reason outside the change
  (`repo-ops` §10). Have the reason written in the PR.
- How to put the question, and how to word where a decision came from:
  `.claude/skills/cluster-lead/references/decisions-and-owner.md`.

## 4. The merge queue

**Only the lead merges**, and only under the owner's standing answer for merging; without it, ask
before each merge. The steps are in `.claude/skills/cluster-lead/references/merge-queue.md`. In outline:

1. Re-read the PR instead of trusting the report: head SHA, base, every check, unresolved review
   threads, review records, **the runtime verification evidence**, the issue links.
2. Stack the queued PRs on the live release line in a throwaway tree and check what only breaks in
   combination. Return a conflicting PR to its worker.
3. Merge one at a time with `sh .codex/scripts/gh-pr-merge.sh <PR>`, re-reading the head SHA
   immediately before each.
4. Afterwards: check the issues, signal the waiting windows, tell the worker.

**Do not lean on GitHub refusing a bad merge.** The declared rulesets are an intent, not the applied
state (`.github/settings/README.md`), so this reading may be the only thing in the way of a red PR.

## 5. The signal ledger

A window that is waiting sends nothing, so it is invisible from here, and `/compact` drops the
arrangement from the summary.

- When agreeing with a worker on 「この PR の merge の後」, write the line at once: window, event, what
  it starts afterwards.
- In the same step that records a merge, look the ledger up and send the signals that match.
- At a seam, and after a `/compact`, ask idle windows for three lines — what they hold, why they are
  stopped, what they could start now — and rebuild the ledger from the answers.

## 6. Records and reports

- Append merges, decisions, owner steps and signals to the ledger with timestamps.
- To the owner: the answer first, in Japanese, without replaying what was already approved.
- Text on public surfaces follows `cluster-worker` §7, including comments the lead writes.
- At a seam, print one block the owner can use for `/compact` in this window: assignments, open PRs
  and heads, decisions, what is undecided.

## 7. While the owner is away

Only when the owner says they are leaving **and** hands the running over. It ends when they return. If they
only say they are leaving, do not ask back — nobody will answer. Go on with the standing answers and the
rows marked lead, and park the rest.

- The lead may decide only what §3 already leaves to it, and records it so the owner can reverse it.
  **Being away moves no human gate**; those items wait, and the rest continues.
- Merging continues only if the standing answer for merging was given.
- The procedure is in `.claude/skills/cluster-lead/references/decisions-and-owner.md` §4.

## 8. Release day

Promotions, tags and new lines are the owner's, and the make targets for the latter two are denied to
agents. The lead's part is to hold the queue still at the right moments:
`.claude/skills/cluster-lead/references/merge-queue.md` §4.

## 9. Collecting know-how

At a seam — a release, the end of a large group of PRs, before a window closes — and whenever the
owner asks, collect from every worker what is not written down yet, and route each item to the
document that owns it. A PR for it is opened only on the owner's request and is shown to the owner
before the merge; no standing answer covers it. Procedure:
`.claude/skills/cluster-lead/references/knowhow-loop.md`.

## Definition of Done (each turn)

- The event was handled and the ledger is current.
- Every PR merged this turn passed all of §4.
- What went to the owner was theirs to decide; the rest was decided and recorded.
