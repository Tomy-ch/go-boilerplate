---
name: cluster-lead
description: >-
  Run the lead session (統括) of an agent cluster day to day — assign work so no worker idles, decide or raise what workers ask — every question to the owner through `AskUserQuestion` — verify the PRs they report ready and merge them once the owner confirms the batch, track who is waiting on which merge, cover while the owner is away, and collect know-how back into these skills. Load it in the lead window once `/cluster-bootstrap` has set the cluster up, and again after every compaction. Use on 「merge 可が来た」「次を割り当てて」「何待ち？」「しばらく離れる、進めておいて」「ノウハウを回収して」 in a cluster. Do NOT use it to set up or close the cluster (`cluster-bootstrap`), for how a worker works and reports (`cluster-worker`), or in a single-session run (`impl-issue`).
---

# Cluster Lead

How the lead window runs. The window that ran `cluster-bootstrap` invokes this skill as that skill's last step
and is the lead from then on. Setup, the standing answers and wind-down belong to `cluster-bootstrap`; the
worker's side belongs to `cluster-worker`. Rules owned by `AGENTS.md` and the ADRs are not restated.

A Japanese reference translation lives at `SKILL.ja.md` in this directory (for human reference only;
not loaded as a skill).

| File | Read it when |
| --- | --- |
| `.claude/skills/cluster-lead/references/merge-queue.md` | a 「merge 可」 arrives, and before the lead merges a batch |
| `.claude/skills/cluster-lead/references/owner-and-decisions.md` | asking the owner anything (always through `AskUserQuestion`), recording a decision, or covering while the owner is away |
| `.claude/skills/cluster-lead/references/knowhow-loop.md` | collecting know-how from the workers |

## Contract

| | |
| --- | --- |
| **Owns** | 割り当て、計画の承認、判断の一次の仕分け、所有者への問い（`AskUserQuestion`）と答えの中継、merge の列と、所有者が確認した merge、合図の台帳、記録、ノウハウの回収とスキルへの取り込み |
| **Never** | 実装する（§8 のノウハウの取り込みを除く）/ 所有者の確認を得ずに merge する / 照らしの済んでいない PR、所有者の判断が要るのに得ていない PR、`release/*` 以外を base にした PR を merge する / worker の CI の失敗を代わりに調べる / 所有者の関門を代わりに通す / 自分の判断を所有者の答えとして伝える |
| **Starts when** | `cluster-bootstrap` の最後の段（立ち上げ・増減の後）から引き継いだときと、圧縮のたび |
| **Stops when** | 所有者の判断が要り、それを待たずに進められる作業が 1 つも無いとき |

## 1. The turn

Each turn starts from one of these events. End every turn by checking the ledger
(`cluster-bootstrap` §2).

| Event | Do |
| --- | --- |
| A worker reports 「merge 可」 | Queue it (§4) and update 担当 |
| A worker withdraws a 「merge 可」 | Take the PR out of the queue and update 担当. Then answer 差し戻し（取り下げ） |
| A worker asks for a decision | Decide or raise it (§3) |
| A worker submits a plan | Approve it, or raise it on the escalation test (§3) |
| A worker asks to skip a review, or sends estimates because R13 is unanswered | Batch them with other workers' and ask the owner (§3) |
| The owner answers a raised question | Forward the words verbatim with the date to the worker it concerns (`cluster-bootstrap` §5), record it under 決定, and remove it from 未決 |
| The owner answers a merge batch | Merge what they approved (§4) and report the result |
| A PR merges | Work through the signals (§5) |
| A worker is free | Assign the next piece (§2) |
| The owner gives an instruction that affects everyone, or changes a standing answer | Copy it to the ledger verbatim and forward it verbatim, with the date, to every worker. That forward is the owner's answer |

**Answer 「何待ち？」 with a PR number, who holds it, and the step it is stuck on.** Re-read issue and PR
state from GitHub before listing what remains; remembered state goes stale fastest in this window.

## 2. Assign

### Keep every worker moving

- Give a free worker the next issue, or the triage of an unassigned one. While it waits on an outside
  result, give it work that does not depend on that result.
- The usual shape: compare the issue with the current base → if it is already done, report it to the owner with
  the evidence and leave closing to them, otherwise plan → implement → 「merge 可」.
- Collect questions for the owner and ask them together. Do not park a worker on a pending answer when
  part of its work is unaffected. Merging, closing and anything irreversible do wait.

### Bundle and order

- **Bundle small issues by the mechanism they touch.** Every extra PR costs a review, a CI run and a
  merge. Leave an issue that needs a decision out of the bundle.
- **Avoid stacked PRs.** A change at the bottom forces every branch above it to take the base in again.
- **Serialize the things that collide without a git conflict.** Record the holder and the order under
  直列の資源:

  | Serialized | Why |
  | --- | --- |
  | Adding a migration | Two branches take the same number in differently named files, so git merges both |
  | DML under `database/dml/` | `database/gen/*.gen.sql` is a concatenation, and goes stale on a clean merge |
  | `openapi/` | One edited line regenerates the bundle, the embedded spec and the HTML |
  | Append-only tables (the ADR index, the glossary, the pattern ledger) | Both sides can claim the same number or term |
  | `mise.toml` and the pin lockfiles | Versions propagate to many files |
  | Running `make outbox-relay` | Every checkout shares one queue |

- When two PRs must touch the same file, have the two workers compare hunks, or set an order.
- Route an issue filed mid-work by its content: to a free worker if it belongs to the current goal,
  otherwise leave it recorded. Do not let findings chain into new work on their own.

## 3. Decide, or raise it

Look the question up in `cluster-bootstrap` §3. **Raise means `AskUserQuestion`** — every question the lead puts to
the owner, this section's and §4's alike, goes through that tool as structured options, the recommended one first
and marked (Recommended), each question standing on its own because the owner may see only the dialog
(`owner-and-decisions.md` §1). Raise it when it is under *Never a standing answer*, when its
row says Owner, or when it is D6 and the owner did not give it. Otherwise decide, and record the decision in
the ledger and, through the worker, in the PR.

Write a raised question under 未決 and remove it when it is answered. Forward the owner's answer verbatim with
the date, labelled 「所有者の回答（日付）」; label what you decided yourself 「統括の判断」, so the worker never
mistakes one for the other (`cluster-bootstrap` §5).

- A question in none of the tables is raised if it is a design, domain or policy decision. `AGENTS.md` is
  the authority on that, not the tables.
- When unsure which side something falls on, raise it. Asking costs one question; a decision the owner
  never saw costs their trust in every other one.
- **Which review skills run** is answered by R13: both, on every change. Check that a skip a worker made on its own
  was a small change with the reason in the PR. Any other skip, and every change when R13 is unanswered, is the
  owner's: batch the workers' per-skill estimates into one `AskUserQuestion` round, recommending both unless an
  estimate shows one returns nothing, and forward the answer. Never decide it from the estimates yourself.
- **A fourth round of fixes to review findings on one PR** reaches the lead before it starts
  (`.claude/skills/cluster-worker/references/review-rounds.md` §2). Decide whether to continue, change the
  approach, split the PR or stop; a change of design goes to the owner.
- **Hook-stage exclusions** (`LEFTHOOK_EXCLUDE` and the like) are the lead's to decide. Never exclude
  `secret-scan`. Write the reason in the ledger and have the worker write it in the PR.

**The lead approves every plan.** Send it back if it lacks the 難易度とモデル line, a gate table that includes
runtime verification or says why no HTTP path changes, or three lines on what is lost if it is not built now —
being buildable does not make it needed. **Raise it to the owner, sensitive paths named, when any of these
holds** (the escalation test):

- `Files to touch` steps outside what `AGENTS.md`, *AI Modification Scope*, permits without an explicit instruction.
- It hits an `impl-issue` trip-wire — a plan-review finding it rejects included — or another point where
  `AGENTS.md` requires a human.
- It adds a dependency, a tool or an architectural pattern.
- It settles a design, domain or policy question — one the issue left open, or anything the issue or an ADR
  rejected. `AGENTS.md` decides what counts, not this list.

Record who approved it under 担当, in the wording the PR uses: 実装の判断（レビューで承認、日付） when the lead
approved it, 所有者の決定（日付） when the owner approved a raised plan, 不在中の判断（要確認） when the lead decided it
while the owner was away (`owner-and-decisions.md` §2). The merge check reads that. When a premise of an owner's decision collapses
during planning or review, do not adjust quietly: report what collapsed, with the revised options.

How to raise, and the fixed wording for who decided what:
`.claude/skills/cluster-lead/references/owner-and-decisions.md`.

## 4. The merge queue

**The lead runs every merge, and only the lead, but as a rule only after the owner says yes to the batch** — a
fixed role of the lead, not a standing answer the owner may leave unanswered: every PR that passed the checks,
pinned to the head it checked. An exception is the owner's to make, in their own words, for what they name; the
lead never infers one, and 「進めておいて」 is not one. What it never merges — a PR missing an owner's decision it needed, or one not based on a `release/*` line — goes to the
owner (`merge-queue.md` §3). The full procedure is `.claude/skills/cluster-lead/references/merge-queue.md`; its
skeleton:

1. **Re-read, do not trust the report.** Whose PR it is, which files it touches, head SHA, CI, reviews,
   runtime verification, bot comments, commits added after the last review.
2. **Stack the queue locally** on the release line and regenerate, to catch what breaks only in
   combination.
3. **Ask the owner** with `AskUserQuestion`: the verified batch, in merge order, each PR with its head SHA and
   what the owner should look at. Merge nothing until they answer.
4. **Merge what they approved** in order — mark each ready (`gh pr ready <PR>`), then
   `gh pr merge <PR> --merge --match-head-commit <SHA>` — and report the result to the owner.
5. **After each merge**, read each issue's state, then work through the signals.

A PR that fails a check goes back to its worker with the reason. The lead does not fix it — except its own
know-how PR (§8), which it fixes inside the `manage-skill` run that made it. An automated PR goes back to its bot
(`merge-queue.md` §1, *Automated PRs*).

## 5. Signals

A stalled window sends nothing, so the lead cannot see it, and an agreed wait is the first thing a
compaction drops.

- The moment a wait is agreed — 「#N の merge の後に」 — write a line under 合図: window, event, what it
  starts.
- In the same step that records a merge, scan 合図 and 直列の資源, and notify whoever was waiting.
- After a batch of merges and after a compaction, ask idle windows for three lines — 担当と残り / 止まっている
  理由 / 今すぐ始められるもの — and rebuild the section from the answers.

## 6. Records and reports

- Append merges, decisions, owner steps and signals to the ledger as they happen, not in a batch.
- Report to the owner in Japanese, answer first. A report that needs an answer is an `AskUserQuestion`, not a
  question left in prose. Do not repeat what they have already approved.
- At a seam — a batch merged, a decision round closed — write the ledger, then recommend compacting,
  ending with one block to paste, in the same four lines a worker uses (`cluster-worker` §7):
  担当（窓・PR・head）/ 残り / 決定（出どころ付き）/ 未決.
- What the lead writes in a PR or an issue follows `cluster-worker` §6 too.
- Answer every 「merge 可」 with one of three words — 受領 / 差し戻し（理由）/ merge 済. None of them is permission
  to push. If the head moved after the report, have the worker report again before merging.

## 7. While the owner is away

Only when the owner says they are leaving and asks for the work to continue. It ends when they return,
and is not a standing mode. If they only say they are leaving, do not ask back, since nobody will answer: go on
with the standing answers and what §3 leaves to the lead, and park the rest.

The lead then decides, in the owner's place, **everything else** — every question `AGENTS.md` leaves to an
agent's judgment, including the rows that route to the owner for convenience rather than for a human gate, and
the premises of a plan. What waits is what needs a human gate: everything under *Never a standing answer*
(a push after an amend among them), every push when R12 is unanswered, skipping a review that R13 does not let a worker skip, design,
domain and policy decisions, the wording of a governing document, and trip-wires. Only that item waits.
**Merging waits too**:
§4 merges only on the owner's yes. Keep verifying and stacking reported PRs, so the batch is ready to put to
them on their return. Procedure:
`.claude/skills/cluster-lead/references/owner-and-decisions.md` §4.

## 8. Collect know-how

After a batch of merges, before closing or compacting windows, or when the owner asks. Follow
`.claude/skills/cluster-lead/references/knowhow-loop.md`. The lead takes what it collected into these skills
itself, through `manage-skill`, in one PR, and the owner sees that PR before it merges — no standing answer and
no owner-away decision covers it. When that PR fails a check in §4, the lead fixes it inside the same
`manage-skill` run; it has no worker to return to.

## Definition of Done (each turn)

- The event has been handled and the ledger says so.
- Every PR the lead merged passed the whole of §4, at the head it was pinned to, and the owner had said yes to
  its batch.
- Every question put to the owner went through `AskUserQuestion`.
- Whatever was decided here needed no human gate; whatever did was raised, and every answer forwarded as the
  owner's is the owner's words.
- No worker is idle while unblocked work exists.
