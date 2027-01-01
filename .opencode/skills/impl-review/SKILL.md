---
name: impl-review
description: >-
  Review the implementation in a diff using a different model from its author,
  read-only finders, independent verifiers, and live checks for changed endpoints.
  Use for implementation correctness, security, architecture, DDD modeling,
  domain type design, or runtime gaps before committing or submitting a PR.
  Supports inline PR findings after approval; --no-comment keeps findings local.
  Test quality and source comments have separate workflows.
---

# Implementation review

Execute the complete [Claude implementation review](../../../.claude/skills/impl-review/SKILL.md)
as the default, including its precedence rules, report, posting procedure, and
checklist. Read it directly rather than loading the same skill ID. Replace
Claude's confirmation, invocation, and agent mechanics as described below.
Review source without editing it. Do not invoke peer reviews or the comment pass.

If a caller explicitly requests the Codex workflow or supplies its resolved
difficulty and profiles, execute the complete
[Codex implementation review](../../../.codex/skills/impl-review/SKILL.md)
instead. Apply its [model routing](../../../.codex/skills/impl-issue/references/model-routing.md),
including both finder families when required and the separate verifier profile.
Record requested and actual profiles as that procedure requires. Do not apply
the default Claude model selection to a Codex-profile run.

## Confirm scope and model

1. Ask in one question round for scope (branch versus base, uncommitted changes,
   specific paths, or cancel) and reviewer model. For branch comparison use the
   existing PR's base; use `make base-branch` only if there is no PR. Distinguish
   that case from a GitHub lookup failure. Never substitute the default branch.
   Confirm the comparison basis for specific paths.
2. For the default Claude procedure, identify the actual implementer model
   from context or ask the user when unclear. List available models, recommend
   a different one, and have the user
   choose or approve the exact `provider/model` ID. Resolve the ID against the
   available models and compare model identities without variants.
3. Launch the `impl-review-worker` OpenCode subagent with the selected model
   explicitly set for each assignment. Omitting it would inherit the current
   session's model. If this client cannot select the agent and model together,
   or cannot establish that the reviewer differs from the implementer, report
   the blocker before dispatching. Do not use the orchestrator as a substitute.

## Find and verify

Record `reviewStartedAt` with `.agents/closed-loop/marks.sh` when the review begins.
Capture the agreed diff and changed-file list. For uncommitted scope, include
staged, unstaged, and in-scope untracked files; do not double-count changes.
Give each worker only the relevant diff (in batches if needed), the exact scope
and base/head or working-tree basis, and pointers to applicable package READMEs,
specs, or migrations. Exclude credentials and unrelated content from dispatch.

Launch the applicable finders independently and concurrently:

| Tier | Lens | When |
| --- | --- | --- |
| 1 | Architecture | Always |
| 1 | DDD modeling | Domain or usecase changes |
| 2 | Security | Always |
| 2 | Correctness | Always |
| 3 | Runtime gap | Controller, DI, OpenAPI, or database changes |
| 3 | Type design | Domain type changes |

Deduplicate by underlying claim and location. Keep the highest tier's framing
and fold lower-tier evidence into it. Verify each remaining claim in a **fresh**
`impl-review-worker` session using the chosen model and the same scope. Send one
claim per verifier and give it the evidence needed to seek a counterexample.
If a critical or high-severity verdict is in doubt, use additional fresh
verifiers and keep the majority verdict. If a worker fails or the reviewed
snapshot changes, re-run the affected assignment or report the gap. Keep
`CONFIRMED` and `PLAUSIBLE`; count but omit `REFUTED`. Keep unverified claims
separate from verified findings.

## Runtime checks

For a changed handler or OpenAPI operation, the main session verifies the
running local app. Use
[Phase 7 of scaffold-endpoint](../../../.claude/skills/scaffold-endpoint/SKILL.md#phase-7-integration-verification-runtime-curl--o11y)
as a reference, without invoking that skill. Follow the worktree and DB-slot
requirements in `AGENTS.md`. Verify readiness and use seeded disposable records.
Use this checkout's configured local mock provider for authentication; see the
[runtime helper](../../../.codex/scripts/runtime-check.sh) for the worktree
read-only requests and trace lookup.

Check success, applicable validation/not-found cases, and anonymous rejection
for protected operations. For an ownership finding, use a second seeded local
subject to verify that it cannot access the first subject's resource, as the
source procedure requires. A changed shared schema requires testing every
consuming operation. For approved mutations, verify the resulting state and
clean up the fixtures. Ask before any destructive DB setup or request that
cannot be restored without rebuilding the database. Correlate at least one
request with its trace and check the controller, usecase, and infrastructure
path and SQL where applicable. If a prerequisite is missing, report exactly
which checks could not run. Record runtime evidence with confirmed defects.

## Report and optionally post

Report in Japanese. Include the scope, implementer/reviewer model IDs, lenses
actually run, runtime coverage, and the required `未監査の観点:` line naming
`test-review` and `settle-comments`. Group `CONFIRMED` before `PLAUSIBLE`; within
each group order by tier, then severity, with `path:line`, impact, evidence, and
suggested fix. State the refuted count. Mark lower-tier items waiting on a
higher-tier decision `保留` and name the dependency. Ask the user before
prioritizing a critical lower-tier issue over an unresolved higher-tier one.

Skip posting when the user sets `--no-comment` or declines, when there is no
open PR, or when there are no verified findings to post. Only findings on the
reviewed, pushed PR snapshot can be submitted. Read the current PR head SHA
and diff; ensure the findings still describe that snapshot. A local-only
review or a changed PR head requires a review of the pushed snapshot first.

Show the target PR and count of findings and ask for approval. Recheck the
head and diff before submitting. Submit one GitHub pull request review with
`event: COMMENT`; anchor added/context lines on `RIGHT`, removed lines on
`LEFT`, and put off-diff findings in the review body. Use the reviewed PR
head as `commit_id`. Mark the text as findings from `impl-review`. If GitHub
rejects a line anchor, move it into the summary and retry only after confirming
no review was posted and that the snapshot is unchanged. Report what was
posted inline or in the summary, or why posting could not proceed.
