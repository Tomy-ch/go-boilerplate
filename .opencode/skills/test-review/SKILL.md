---
name: test-review
description: >-
  Independently review Go tests for structure, layer viewpoints, assertion
  quality, branch and meaning coverage, and missing subject tests. Use after
  changing tests or when asked whether the tests are sufficient.
---

# Test review

Execute the complete [canonical test-review procedure](../../../.claude/skills/test-review/SKILL.md),
including Step 5's next-action suggestion and its checklist. Read the file
directly before dispatch rather than loading the same skill ID. The notes
below replace only OpenCode-specific invocation and dispatch.

If the caller explicitly requests the Codex review profile or supplies its
resolved difficulty and profiles, use the complete
[Codex test-review procedure](../../../.codex/skills/test-review/SKILL.md)
instead. Apply its [model routing](../../../.codex/skills/impl-issue/references/model-routing.md),
including both finder families on high difficulty and its separate verifier
profile. Record any unavailable model or effort as required by that procedure;
do not substitute the Claude model rule for the Codex profile.

1. Confirm scope and reviewer model in OpenCode. Resolve an existing PR's base
   before falling back to `make base-branch` when there is no PR. Freeze the
   changed paths and diff, including requested untracked tests. Include the
   subject files needed by the two subject-driven lenses, even when no test
   file changed. Give the workers the applicable layer test strategies and
   `docs/testing-conventions.md`.
2. For the Claude procedure, identify the implementer model and resolve an
   available different reviewer, preserving any caller-supplied selection.
   Pass the exact resolved model explicitly at
   launch. If the client cannot bind that model to `workflow-reader`, report
   the blocker instead of running a same-model pass.
3. Dispatch independent `workflow-reader` assignments concurrently:
   structural compliance, viewpoint coverage, semantic quality, branch and
   meaning completeness, and subject symbol completeness. Point each worker
   to its section in the canonical workflow; the implementation-review
   security and correctness rubrics do not replace the test lenses.
4. Deduplicate findings and dispatch a fresh `workflow-reader` with
   `.claude/agents/review-verifier.md` per surviving claim. Set the verifier
   model from the selected source's verification step, independently of the
   finder model selection. Apply the canonical
   test-review verification rules, including checked-but-unverified gaps in
   the report. Never treat a failed worker as a clean lens.
5. Report in Japanese using the canonical report sections. Source and tests
   remain read-only. Do not run test suites, post to GitHub, or invoke another
   review skill.
