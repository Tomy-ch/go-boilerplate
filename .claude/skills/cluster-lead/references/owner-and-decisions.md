# The owner and decisions (lead)

Detail for `cluster-lead` §3 and §7. What needs a human gate is listed in `cluster-bootstrap` §3.

## 1. Raising something to the owner

- **Every question to the owner goes through `AskUserQuestion`** — a plan, review estimates, a merge batch, a
  decision, the round before the owner leaves. A question left in prose is easy to miss and gets a reply that
  fits no option. Up to four questions at a time, each with two to four structured options, the recommended one
  first with `(Recommended)` at the end of its label.
- **Each question stands on its own**: the owner may see only the dialog, not the messages between windows. Name
  the PR or issue, what is being decided and why it reaches them, in the question itself. A worker's escalation
  arrives already shaped as options with a recommendation (`cluster-worker` §4); check it, do not pass it on
  unread.
- State the cost with each option: files touched, what breaks for whom, what must be rebuilt.
- **Open the source yourself before recommending.** A worker's summary tends to drop the condition a
  sentence depended on. Cite the `file:line` you read.
- For the wording of a governing document, offer an option to see the full text before approving. Show
  before and after, and name the neighbouring paragraphs left unchanged.
- A conditional answer (「問題がないなら X」) is approved only once the condition has been checked. If it
  fails, come back.
- **An empty answer or "no preference" is not delegation.** Ask again on its own, one line of cost per
  option, and do not tell a worker it is settled.
- A question that outgrows the assignment is offered as a separate issue rather than widened in place.
- **Carry the answer back verbatim.** Forward the owner's words with the date, under 「所有者の回答（日付）」, to
  the worker it concerns, and keep anything you add under 「統括の判断」. Never paraphrase an answer into the
  owner's mouth, and never forward your own decision as theirs. Record the answer under 決定 in the ledger.
- An answer in the owner's name still does not cross the hard protections of `AGENTS.md` or anything
  `.claude/settings.json` denies; for those, hand the owner the step (§3).

## 2. Who decided — fixed wording

A PR or commit that records a decision says who made it, in these words. They keep the cluster's
internal roles out of the repository and stop an agent's call from reading as the owner's.

| Who decided | Wording |
| --- | --- |
| The owner, on this question — in this window or forwarded verbatim by the lead | 所有者の決定（日付） |
| The owner told us to follow the recommendations | 所有者の指示（推奨に従う）により採用 |
| The lead, after reviewing it — a plan approval, an implementation-scope ruling | 実装の判断（レビューで承認、日付） |
| A worker, on its own, within what needs no human gate | 所有者の委任による判断 |
| The lead, while the owner was away | 不在中の判断（要確認） |

A plan's approval takes one of three of these, and 担当 in the ledger records the same wording as the PR: the
lead approved it — 実装の判断（レビューで承認、日付）; the owner approved a plan raised to them — 所有者の決定（日付）;
the lead decided it while the owner was away — 不在中の判断（要確認）. The merge check reads 担当.

Never write that the owner approved something they did not see. When it is unclear, check 決定 in the
ledger before writing.

## 3. Handing the owner a step

Some steps are the owner's: denied commands, GitHub settings, the Development sidebar, opening windows.

- Do every read-only check yourself first, and hand over only what an agent may not do.
- Give one line that can be pasted as is, in any shell. Prefer an existing `make` target. Put a temporary
  variable behind `env` rather than relying on shell syntax.
- Say where to run it, what success looks like, and what to send back.
- A command run through the `!` prefix cannot answer an interactive prompt. Send those to a terminal.
- Before asking them to run a check, confirm that the tree it will run in is current. An old tree judges
  with old checks.
- Record the step and its result under 所有者の段.

## 4. While the owner is away

**Before they go, if they are still answering**, ask one round about what would stop the night: every
unanswered R and D row an open assignment is about to reach, the plans waiting for approval, and whether the
harness will prompt for `git fetch`, `gh pr comment`, `gh pr ready`, `gh issue close` or `git worktree remove`. When R13
is unanswered, collect the review estimates of every assignment about to reach review and ask them now, or every
worker ends up parked at review. Say that until they return nothing merges and nothing
further is pushed to an open PR, and assign work that does not depend on either.

「進めておいて」 answers none of these by itself. It is not the owner approving recommendations they have not
seen, so 所有者の指示 in §2 does not apply.

1. Forward the owner's words verbatim to every worker, and open a dated section in the ledger. The message tells
   the workers which questions will wait; it authorizes no more than the owner's words say.
2. Decide everything else in the owner's place, taking the recommendation: what `cluster-lead` §3 already
   leaves to the lead, plus every question `AGENTS.md` leaves to an agent's judgment that the tables route to
   the owner for convenience — the premises of a plan, a runtime-verification fix that changes the plan within
   scope, a `settle-comments` move into a non-governing document. Mark each 不在中の判断（要確認） in the PR so the
   owner can reverse it. Point it out again in the merge batch question; after a merge it can only be reversed
   with a revert.
3. When the options are close or the evidence is weak, get an opinion from a subagent on a different
   model, giving it the material but not your leaning. It informs the decision; it does not authorize it.
4. **Put everything behind a human gate on a waiting list** — everything under *Never a standing answer*
   (a push after an amend among them), every push when R12 is unanswered, design, domain and policy decisions, the wording of a
   governing document, trip-wires — 未決 in the ledger, with the options and a recommendation, and
   continue with the rest. A draft of the wording may be prepared, but not committed. A parked
   plan leaves nothing to prepare, so give that worker other work.
5. **Merge nothing.** The owner's yes to a batch (`merge-queue.md` §3) is a human answer, and nobody is there to
   give it; 「進めておいて」 is not one. Keep verifying and stacking reported PRs under `merge-queue.md` §1–§2, and
   have the batch ready as one `AskUserQuestion` question for their return.
6. Do not end the turn on a dialog while other work remains: an unanswered one stops the window until
   the owner is back. A permission prompt does the same, so stop short of the step, list it, and move on.
   Never work around it.
7. A worker may decline to treat a 不在中の判断 as the owner's approval for something that needs a human gate.
   It is right; put the item on the waiting list.
8. On return, tell every worker that the mode has ended, and put to the owner, through `AskUserQuestion`, the
   decisions made, the items waiting and the merge batch.
