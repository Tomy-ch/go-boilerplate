# The owner and decisions (lead)

Detail for `cluster-lead` §3 and §7. What needs a human gate is listed in `cluster-bootstrap` §3.

## 1. Raising something to the owner

- Use `AskUserQuestion`, recommendation first, up to four questions at a time. Each question stands on
  its own: the owner may not have read the messages between windows.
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

## 2. Who decided — fixed wording

A PR or commit that records a decision says who made it, in these words. They keep the cluster's
internal roles out of the repository and stop an agent's call from reading as the owner's.

| Who decided | Wording |
| --- | --- |
| The owner, on this question | 所有者の決定（日付） |
| The owner told us to follow the recommendations | 所有者の指示（推奨に従う）により採用 |
| The lead or a worker, within what needs no human gate | 実装の判断 |
| The lead, while the owner was away | 不在中の判断（要確認） |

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
harness will prompt for `git fetch`, `gh pr comment`, `gh pr ready`, `gh issue close` or `git worktree remove`. Without D3,
collect the review estimates and ask now, or every worker ends up parked at review. Say that until they return
nothing will be merged and nothing further pushed to an open PR, and assign work that depends on neither.

「進めておいて」 answers none of these by itself. It is not the owner approving recommendations they have not
seen, so 所有者の指示 in §2 does not apply.

1. Forward the owner's words verbatim to every worker, and open a dated section in the ledger. The message informs
   the workers which questions will wait; it authorizes nothing.
2. Decide what `cluster-lead` §3 lets the lead decide, taking the recommendation. Mark each 不在中の判断
   （要確認） in the PR so the owner can reverse it. Point
   it out again when handing the PR over; after a merge it can only be reversed with a revert.
3. When the options are close or the evidence is weak, get an opinion from a subagent on a different
   model, giving it the material but not your leaning. It informs the decision; it does not authorize it.
4. **Put everything behind a human gate on a waiting list**, 未決 in the ledger, with the options and a recommendation, and
   continue with the rest. A draft of the wording may be prepared, but not committed. A parked
   plan leaves nothing to prepare, so give that worker other work.
5. Keep verified PRs queued, and have the batch ready for their return.
6. Do not end the turn on a dialog while other work remains: an unanswered one stops the window until
   the owner is back. A permission prompt does the same, so stop short of the step, list it, and move on.
   Never work around it.
7. A worker may decline to treat the lead's message as the owner's approval. It is right; put the item on
   the waiting list.
8. On return, tell every worker that the mode has ended, and show the owner the decisions made and the
   items waiting.
