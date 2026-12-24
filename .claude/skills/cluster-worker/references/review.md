# Reviews (worker)

Details of `cluster-worker` §5. What each review looks at, and how, belongs to `/impl-review` and
`/test-review`. This is about running them in rounds.

## 1. Scope

- First round: the diff against the PR's base. For an existing PR with no review on record, that is the
  whole PR.
- A round that answers findings: `<last reviewed commit>...HEAD`, declared as a new scope together with
  the findings it answers. Run only the skill whose subject the answer touched.
- After taking the base in, do not start the range before the merge; other people's changes would be
  reviewed as this PR's. Take the commits before the merge as one range, and what came after it,
  including the conflict resolution, as another.
- Commit before starting a review, so that the reviewer and the record name the same SHA.

## 2. Findings

- Verify each finding in the code before applying it. When delegating that, pass the claim and the
  location, not the finder's reasoning.
- Ask whether this change introduced it. A defect that was already there is reported to the lead and
  routed by the issue mode, not folded in silently.
- A finding that contradicts an accepted ADR is not settled by quoting the ADR, nor by changing it. It
  goes to the lead with both sides.
- Send accepted fixes to an agent that can write; the reviewers are read-only.

## 3. When to stop

**Stop on content, not on a count.**

- Run another round only if the answering commits changed behavior, a test's meaning or a documented
  fact. Wording and comments do not reopen a review.
- When a round yields nothing that improves the change, stop, and record what was left and why.
- Repeated findings at one place mean the design there is wrong. Raise that instead of patching again.
- A new check attracts an endless supply of edge inputs. Take those that let a real violation through;
  list the forms it deliberately does not cover.

## 4. Record

In the PR body, separately for the change and for the tests: the range, the number of findings, what
was fixed, and what was not and why. State a skipped review and its reason in the same place.
