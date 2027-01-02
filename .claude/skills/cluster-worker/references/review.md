# Reviews (worker)

This is the detail of `/cluster-worker` §5. The three subjects (`/impl-review`, `/test-review`, `/settle-comments`) and
the discipline for responding to reviews are owned by `AGENTS.md` *Review arrangement*. The procedure for running Codex
(a model from another company) as an additional finder is in `local.md` *Reviews*
(`local.md` is `.claude/skills/cluster-bootstrap/references/local.md`).
What is written here is how reviews are run in a cluster, and what was learned over repeated rounds.

## 1. What to run

- `AGENTS.md` *Review arrangement* requires asking which skills to run. The cluster default and the rule for skipping
  are owned by `/cluster-worker` §5. A single window asks as `AGENTS.md`
  says.
- `/settle-comments` is not subject to the estimate; run it unconditionally at the end of implementing (before commit
  and review). Apply only deletions and shortenings, and
  do not apply a shortening that contains an unverified factual claim. If you find an error in a comment outside the
  scope, do not fix it in that PR; write it in the body and the report (fix it in the next PR that touches the file).

## 2. Difficulty and model

When in doubt, take the higher difficulty. Always add the one-line "難易度とモデル" to the report and the PR body, and the
lead checks it before approving.

| Difficulty | Changes it covers |
| --- | --- |
| `低` | docs, comments, naming only |
| `通常` | everything else |
| `高` | permissions, check verdicts or exemptions, crossing the boundaries that `local.md` *Reviews* names, changes to ADR decisions, large diffs |

- The Codex model recommendation is in `local.md` *Reviews*. If the lead's first
  instruction overrides the model assignment, follow it. Without an override, leave the reviewer model to
  `/impl-review`'s automatic selection (a model different from the implementer's).
- While Codex is unavailable due to its usage limit, ask the lead whether you may proceed with a substitute review. If
  you substitute, write "別の会社のモデルで見ていない" in the body. For `高`, wait for it to resume unless there is a reason
  to hurry.

## 3. Scope

- A response round declares `<last-reviewed-commit>...HEAD` as a new scope (`AGENTS.md`).
- On a branch that has merged in the release line, do not start from the parent of the first commit (other PRs' work
  gets in). When unreviewed commits exist both before and after the merge-in, view
  `<last-reviewed-head>..<head-before-merge>` as one scope, and view the fixes after the merge-in (including how
  the conflicts were resolved) as a separate scope.
- When you want to show only your own fixes, excluding the merged-in code of the new line, build a patch with
  `git diff --no-index` that sets only the before and after of the fixes side by side, and pass that.
- Pass Codex a SHA (the value of `git rev-parse`, not a ref name).
- Commit the target before passing it for confirmation.

## 4. What to pass Codex

- **Do not put any value that `local.md` *Public-text patterns* forbids there in the input to Codex (instructions, diffs, drafts, logs)** (the scan form is `/cluster-worker`
  §7). Fixture IDs and lockfile hashes count too. Scan and mask before passing. Exclude lockfiles from the diff and pass
  only the shape of their head.
- Do not write credential-shaped values (user:pass embedded in a URL, key shapes) in test fixtures. Do not line up
  token, key or secret with long words in case names (they hit the generic rules of the secret scan).
- Codex's tree has neither .git nor gh. For fact-checking documents (release notes and the like), create files that
  copy the issue list, PR merges and commit subjects, and have it read them.
- Codex's output lands under `tmp/` of the worktree that called it. Copy it before cleanup.
- When Codex drafts an impl-issue plan, it tends to miss constraints outside the tree (the test policy, the editable
  scope). Put into the plan review instructions the viewpoint of checking against the test policy
  (`local.md` *Reviews*) and the editable scope.

## 5. Handling findings

- **Confirm Codex's findings one by one in the tree before applying them** (classify them as CONFIRMED, PLAUSIBLE or
  REFUTED with `review-verifier`). Most are real, but errors such as calling something that already existed an
  "addition" are mixed in.
- Pass the verifier only the claim and the location, not the finder's reasoning. If you ask "did this commit introduce
  it", also pass the verifier the start of the scope.
- Write the reason for each finding you do not adopt in the PR body. **In a run of `/impl-issue`, when not adopting a finding, or
  fixing it differently, hits one of its trip-wires, that trip-wire comes first**; this section and §6 do not replace it.
- For findings whose classification is decided by approved ADR wording, do not adopt them, and give the wording as the reason;
  write a reason for each one in the impl review section of the body. If you want to change it, raise it separately as
  an ADR revision.
- If review finds a sentence broader than or conflicting with approved ADR wording, raise a fix proposal to the lead
  before the commit (it is a stop point even when it narrows).
- When handing a fix to a subagent, send it to the agent that implemented it. Sent to a read-only auditor, it comes back
  having been unable to do anything.

## 6. Where to stop the rounds

**Stop on content, not on count.**

- Re-review response commits only when they change a feature, the meaning of a test, or the facts a document states. Do
  not re-review wording-only or comment-only fixes. If a round's findings bring no improvement, finish, and write the
  rest in the body with grounds. For each round, record in one line why you continued or stopped.
- When you write a check (lint) or a new defense, Codex keeps naming new boundary inputs every round (heredocs,
  continuation lines, aliases, URL edges). Adopt only findings that reduce false negatives, stop once it comes down to
  edge differences that do not change the meaning of the feature, and list the forms you did not adopt in the body.
- If the side that checks a deliberately broken form is code on the PR side, it could be passed by rewriting the check.
  You may write it under "保証しないこと" and stop the rounds.
- Write the findings left after stopping in the PR body, with the reason for each. In a cluster, a fourth re-review needs
  the lead's answer (`/cluster-worker` §5).
- When findings keep hitting the same spot, changing the design takes fewer rounds.
- Behavior-preserving fixes in response to findings from Sonar and the like (splitting a function, replacing with a
  constant) get one review at low reasoning effort. Do not re-review comment-only fixes.

## 7. What worked from the test viewpoint

- When a matched value consists of several parts (module name, index, output name, and so on), place negative cases
  that change one part at a time. If the positive and negative cases pass even with the return value fixed to a
  constant, that part is not effective in the match.
- For a condition that does not fail when removed by mutation, either add a test or write in the body that it is a
  redundant guard under the input contract. Decide which by whether the input schema can produce that shape.
- Load tests that wait for contention can have runs where the contention does not overlap, and pass even if the child
  does not start. Make them deterministic by creating the problem state directly, and confirm by mutation that the
  pre-fix form fails every time.
- Removing a section of a test that reads a real declaration also removes the negative cases inside it, which stays
  invisible as green both on CI and locally. Ask `/test-review` by name "do the remaining cases cover the negative cases
  the removed cases held".
- When you remove a declaration field from a match, confirm whether that match was also stopping a broken shape in the
  neighboring field, and if you remove it, check the neighboring field's shape directly.

## 8. Records

- In the PR body, write impl and test separately: scope, model, finding counts and their handling (fixed CONFIRMED, the
  reasons for not adopting).
- When you fix a skill (`.claude/skills/`), go through `/manage-skill`, complete the checks
  it owns (by exit code; their names are in `local.md` *Reviews*) and the cross-check of the
  description against the body,
  and write that in the body. If it is not Claude-only, port it to the Codex side with `/sync-ai`. Port improvements
  added by the receiving Codex back to the Claude side. Do not run the handoff while another agent is editing the same
  worktree.
- A new role added in a worktree (a definition under `.claude/agents/`) does not appear among the running session's agent
  types (they are read at session start). To try it, have general-purpose read the role file and act as it says.
