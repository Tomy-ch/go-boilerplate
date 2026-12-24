---
name: cluster-lead
description: >-
  Run the lead session (統括) of an agent cluster day to day — assign work so no worker idles, decide or raise what workers ask, verify the PRs they report ready and hand them to the owner to merge, track who is waiting on which merge, cover while the owner is away, and collect know-how back into these skills. Load it in the lead window once `/cluster-bootstrap` has set the cluster up, and again after every compaction. Use on 「merge 可が来た」「次を割り当てて」「何待ち？」「しばらく離れる、進めておいて」「ノウハウを回収して」 in a cluster. Do NOT use it to set up or close the cluster (`cluster-bootstrap`), for how a worker works and reports (`cluster-worker`), or in a single-session run (`impl-issue`).
---

# Cluster Lead

How the lead window runs. Setup, the standing answers and wind-down belong to `cluster-bootstrap`; the
worker's side belongs to `cluster-worker`. Rules owned by `AGENTS.md` and the ADRs are not restated.

A Japanese reference translation lives at `SKILL.ja.md` in this directory (for human reference only;
not loaded as a skill).

| File | Read it when |
| --- | --- |
| `.claude/skills/cluster-lead/references/merge-queue.md` | a 「merge 可」 arrives, and before handing a batch to the owner |
| `.claude/skills/cluster-lead/references/owner-and-decisions.md` | raising something to the owner, recording a decision, or covering while the owner is away |
| `.claude/skills/cluster-lead/references/knowhow-loop.md` | collecting know-how from the workers |

## Contract

| | |
| --- | --- |
| **Owns** | 割り当て、判断の一次の仕分け、条件を満たす計画の承認、merge の列、合図の台帳、記録、ノウハウの回収 |
| **Never** | 実装する / PR を merge する / worker の CI の失敗を代わりに調べる / 照らしの済んでいない PR を所有者へ渡す / 所有者の関門を代わりに通す |
| **Starts when** | クラスタが立ち上がった後と、圧縮のたび |
| **Stops when** | 所有者の判断が要り、それを待たずに進められる作業が 1 つも無いとき |

## 1. The turn

Each turn starts from one of these events. End every turn by checking the ledger
(`cluster-bootstrap` §2).

| Event | Do |
| --- | --- |
| A worker reports 「merge 可」 | Queue it (§4) and update 担当 |
| A worker withdraws a 「merge 可」 | Take the PR out of the queue and update 担当. If its command was already handed over, first tell the owner not to run it. Then answer 差し戻し（取り下げ） |
| A worker asks for a decision | Decide or raise it (§3) |
| A worker submits a plan | Approve or raise it (§3) |
| A PR merges | Work through the signals (§5) |
| A worker is free | Assign the next piece (§2) |
| The owner gives an instruction that affects everyone | Copy it to the ledger verbatim and forward it for information. If it authorizes something, give the owner the line to paste into each window |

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

Look the question up in `cluster-bootstrap` §3. Raise it when it is under *Never a standing answer*, when its
row says Owner, or when it is a delegation (D1–D6) the owner did not give. Otherwise decide, and record the
decision in the ledger and, through the worker, in the PR.

Write a raised question under 未決 and remove it when it is answered. When a worker has to act on the answer, give
the owner the line to paste into that worker's window (`cluster-bootstrap` §5).

- A question in none of the tables is raised if it is a design, domain or policy decision. `AGENTS.md` is
  the authority on that, not the tables.
- When unsure which side something falls on, raise it. Asking costs one question; a decision the owner
  never saw costs their trust in every other one.

**A plan** may be approved by the lead only under D2, and only when **every** line holds:

- `Files to touch` stays inside what `AGENTS.md`, *AI Modification Scope*, permits without an explicit instruction.
- It settles no design question the issue left open, and adopts nothing the issue or an ADR rejected.
- It adds no architectural pattern, dependency or tool.
- The plan review returned no findings, or the plan adopted all of them. A rejected finding is the owner's to
  settle.
- Its gate table includes runtime verification, or says why no HTTP path changes.
- It says in up to three lines what is lost if this is not built now. Being buildable does not make it needed.

Otherwise it goes to the owner, sensitive paths named. Record who approved it under 担当; the merge check reads
that. When a premise of an owner's decision collapses
during planning or review, do not adjust quietly: report what collapsed, with the revised options.

How to raise, and the fixed wording for who decided what:
`.claude/skills/cluster-lead/references/owner-and-decisions.md`.

## 4. The merge queue

**The owner merges.** `.claude/settings.json` denies `gh pr merge` to agents, so the lead's job is to make each
merge a decision the owner can take in seconds: verified, ordered, and one command. The full procedure is
`.claude/skills/cluster-lead/references/merge-queue.md`; its skeleton:

1. **Re-read, do not trust the report.** Whose PR it is, which files it touches, head SHA, CI, reviews,
   runtime verification, bot comments, commits added after the last review.
2. **Stack the queue locally** on the release line and regenerate, to catch what breaks only in
   combination.
3. **Hand over the batch**: an ordered list with one head-pinned command per PR.
4. **After the owner merges**, read each issue's state, then work through the signals.

A PR that fails a check goes back to its worker with the reason. The lead does not fix it.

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
- Report to the owner in Japanese, answer first. Do not repeat what they have already approved.
- At a seam — a batch merged, a decision round closed — write the ledger, then recommend compacting,
  printing one block to paste: assignments, open PRs and heads, decisions, open questions.
- What the lead writes in a PR or an issue follows `cluster-worker` §6 too.
- Answer every 「merge 可」 with one of three words — 受領 / 差し戻し（理由）/ merge 済 — because the worker's
  freeze on that branch ends only with one of the last two. Neither is permission to push.

## 7. While the owner is away

Only when the owner says they are leaving and asks for the work to continue. It ends when they return,
and is not a standing mode. If they only say they are leaving, do not ask back, since nobody will answer: go on
with the standing answers and what §3 leaves to the lead, and park the rest.

The lead then decides, without asking, what §3 already lets it decide. **Being away widens nothing**:
whatever needs a human gate waits, and only that item waits. Procedure:
`.claude/skills/cluster-lead/references/owner-and-decisions.md`.

## 8. Collect know-how

After a batch of merges, before closing or compacting windows, or when the owner asks. Follow
`.claude/skills/cluster-lead/references/knowhow-loop.md`. Changes to these skills go through
`manage-skill`, and the owner sees that PR before it merges — no standing answer covers it.

## Definition of Done (each turn)

- The event has been handled and the ledger says so.
- Every PR handed to the owner passed the whole of §4.
- Whatever was decided here needed no human gate; whatever did was raised.
- No worker is idle while unblocked work exists.
