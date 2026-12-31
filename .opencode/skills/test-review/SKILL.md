---
name: test-review
description: >-
  Independently review Go tests for structure, layer viewpoints, assertion
  quality, branch and meaning coverage, and missing subject tests. Use after
  changing tests or when asked whether the tests are sufficient.
---

# Test review

Use the [canonical test-review procedure](../../../.claude/skills/test-review/SKILL.md)
for scope, source context, lens criteria, severity, and the Japanese report
format. Read it directly instead of loading the same skill ID. Replace its
Claude dispatch and argument/confirmation mechanisms as follows.

1. Confirm scope and reviewer model in OpenCode. Resolve an existing PR's base
   before falling back to `make base-branch` when there is no PR. Freeze the
   changed paths and diff, including requested untracked tests. Include the
   subject files needed by the two subject-driven lenses, even when no test
   file changed. Give the workers the applicable layer test strategies and
   `docs/testing-conventions.md`.
2. Identify the implementer model and ask the user to select or approve an
   available, different model. Pass the exact selected model explicitly at
   launch. If the client cannot bind that model to `workflow-reader`, report
   the blocker instead of running a same-model pass.
3. Dispatch five independent `workflow-reader` assignments concurrently:
   structural compliance, viewpoint coverage, semantic quality, branch and
   meaning completeness, and subject symbol completeness. Point each worker
   to its section in the canonical workflow; the implementation-review
   security and correctness rubrics do not replace the test lenses.
4. Deduplicate findings and dispatch a fresh `workflow-reader` with
   `.claude/agents/review-verifier.md` per surviving claim. Apply the canonical
   test-review verification rules, including checked-but-unverified gaps in
   the report. Never treat a failed worker as a clean lens.
5. Report in Japanese using the canonical report sections. Source and tests
   remain read-only. Do not run test suites, post to GitHub, or invoke another
   review skill.
