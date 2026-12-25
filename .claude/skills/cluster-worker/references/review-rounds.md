# Review rounds

Detail for `cluster-worker` §2 (Step 7) and §3. Which skills run is settled by R13 (`cluster-bootstrap` §3), and each review skill owns its own procedure. This file covers what comes after the first
round: the fixes made in response to a review are themselves unreviewed.

## 1. Scope of a later round

- Declare the new range explicitly: `<最後にレビューした commit>...HEAD`. Commit before reviewing; a reviewer
  cannot name a moving tree.
- When the base was merged in between, the range from the branch's first commit includes other people's PRs.
  Review the part before the merge and the part after it as two ranges, and count the conflict resolution
  in the second.

## 2. Whether to run another round

Decide by content, not by count. The count only decides who decides: **before a fourth round of fixes to review
findings on the same PR, stop and send the lead** what each round found, what is still open, and your proposal.

| Since the last review | Another round |
| --- | --- |
| Behaviour, a test's meaning, or a fact a document states has changed | Yes, over that range |
| A conflict was resolved by choosing or combining implementation code | Yes, over the resolution |
| Wording, comments, formatting, or a mechanical split with the same behaviour | No |

Stop when a round produces nothing that improves the change. Record in one line why you continued or
stopped. When findings keep landing on the same spot, the design is usually the problem; raise that instead
of patching again.

A new check or guard attracts an endless series of boundary inputs. Take the ones that reveal a real miss,
and list in the PR the forms it deliberately does not cover.

## 3. Handling findings

- Verify each finding against the code before applying it, with the `review-verifier` agent or by hand. Give
  the verifier the claim and the location, not the finder's reasoning. To ask whether this change introduced
  it, give the base as well.
- Ask whether this change introduced it. A defect that was already there goes to the lead and is routed by the issue
  mode, not folded in silently.
- Rejecting a finding, or fixing it differently, is trip-wire 4 of `impl-issue`: send it to the lead with the
  reviewer's claim, the reason and the `file:line`. The owner rules on it; record the outcome in the PR.
- When a finding shows that a governing document disagrees with the code, change neither. Send the
  disagreement to the lead.
- Send a fix to an agent that can write. The auditors and reviewers here are read-only.

## 4. What to record in the PR

Separately for the change and for the tests: the range, the reviewer's model, the number of findings and what
was done with them, and what was left unfixed and why. If one was not run, write why: 「対象なし」, the
reason and the estimated return for a small change, or the owner's answer as 所有者の決定（日付） with the estimate it
was given (`cluster-bootstrap` §3).
