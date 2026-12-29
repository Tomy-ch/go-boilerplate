# scripts/agent

Tools that support AI-assisted development.

A test whose subject is a shell script or a configuration file, not a Go tool, sits directly in this folder.

|Script|Description|Invoked By|
|---|---|---|
|`load-band/`|Resolve the host load band (`full` / `low` / `ci-first`) and the per-window CPU share from the number of `git worktree`s, emitting them as `KEY=VALUE` for a recipe to `eval` (`env`) or as a human-readable summary (`status`). Resolution happens inside the recipe rather than at make's parse time, so targets that run nothing heavy pay nothing for it. The shell it replaced counted windows with `git worktree list \| grep -c . \|\| echo 1`, which emits `0` *and* `1` when git cannot answer — the comparisons then failed with `integer expression expected` and the band silently degraded to `full`.|`make load-status` / `gate-fix` / the Go lint and test targets|
|`plan-stage-usage/`|Check the planning-stage records of `impl-issue` and count the runs, dispatch attempts, models, and efforts of each stage. A `jq` program; the record format is in [`plan-stage-usage.md`](plan-stage-usage/plan-stage-usage.md)|by hand|
|`rtk-diagnose.sh`|Diagnose the local `rtk` setup and its hook|by hand ([`.claude/README.md`](../../.claude/README.md))|

## Knowledge Graph (`graphify-*`)

|Script|Description|Invoked By|
|---|---|---|
|`graphify-share/`|Resolve the worktree's public Graphify source branch. Fetch the latest successful compatible graph or regeneration seed, and package graphs with their Actions provenance and the Graphify version that built them. The download reports the runs it skipped and the freshness against HEAD. The consumer stores downloads separately from locally generated files. Ask a graph with the pinned Graphify version.|`make graphify-source-branch` / `make graphify-fetch` / `make graphify-query` / Graphify Sync and Extract|
|`graphify-export/`|Convert the `graphify-out/graph.json` node-link graph into the deterministic `nodes.json` / `edges.json` / `metadata.json` triple: nodes and edges sorted by a stable key, a schema version stamped on each document, and every attribute the upstream format carries preserved rather than dropped. Consumers read the triple instead of the upstream shape, so an upstream format change lands in one place.|`make graphify-export`|
|`graphify-pending/`|Report outstanding semantic extraction from the manifest by comparing each document's current hash with its stored `semantic_hash`. The shared workflow measures changed lines against the semantic baseline recorded in artifact provenance. When the baseline is unknown, the changed-line count is reported as unknown. Exclusions come from `.graphifyignore`.|Graphify Sync and Extract / `make graphify-pending`|
|`graphify-check/`|Reject Git-tracked Graphify output. Its artifact mode checks JSON, the published file list, the semantic cache namespace, and machine-local paths. The optional spec check compares the extraction prompt to its pin.|Graphify Check and Graphify publication workflows|
|`graphify-coverage/`|Compare the lines each extracting subagent received from its Read calls with the target documents, and fail unless one subagent received every line of each. Input is the trace that `claude-code-action` writes; output is limited to paths, line numbers, counts, and cost, because the trace holds document text and model output.|`graphify-extract.yaml` / `graphify-smoke.yaml`|

## AI Feedback Loop (`closed-loop/`)

|Script|Description|Invoked By|
|---|---|---|
|`closed-loop/`|Read the phase marks the clone's windows left under `gbp-closed-loop/marks/` in the Git common directory and report each window's phase intervals, repeated stamps, and the states that must be looked at before the numbers are used (no opening mark, never closed, marks out of order). Given `--transcripts` / `--codex` it also folds the session records for a period into deterministic counts — prompts, tool calls, failures, interruptions, skill invocations — and lists the skills that went uncalled, with the warning that a count alone is not grounds to retire one. What a window is, and why the order comes from a declaration rather than from the timestamps, is [ADR-0010 (development-window-as-feedback-unit)](../../docs/adr/0010-development-window-as-feedback-unit.md).|`make closed-loop-report`|
|`closed-loop/send/`|Send deterministic observations for the closed windows of this clone using the window's recorded branch and any verifiable pull request, with a summary and classification read by the local Claude CLI. A window without a summary records why in `summary_state`. `--no-summary` skips the model. The destination is always the repository this checkout's `origin` points to; an `upstream` remote, the default repository of `gh` and `GH_REPO` do not change it. The URL is read as written in this repository's own Git configuration, so a `url.<base>.insteadOf` in the user's configuration does not change it either, and an `origin` that is an SSH alias or an `insteadOf` shorthand is refused. `--dry-run` previews the destination and the observations without calling the model or writing. The explicit `send.sh --preview-summary <window-id> <session-id>` sends selected excerpts from one verified Claude or Codex session to the configured external model and displays the result locally. The hook prints nothing; what it did, including that the sender could not be built, is added to `gbp-closed-loop/send.log` in the Git common directory, which keeps about the latest 200 lines.|`make closed-loop-send` / SessionStart hook|
|`closed-loop/weekly/`|Collect the feedback issues created in a period, cluster them by the classification labels they carry, and score each cluster on frequency / impact / human intervention / recurrence so a retrospective has an order to work through, printing each issue's `Suggested Improvement` under its cluster so the agenda does not require opening every issue. Recurrence weighs heaviest: a problem that reappears across windows is a foundation problem rather than one person's slip. An issue with several classifications counts under each of them. Also names the windows whose merge wait, read from the pull request's times on GitHub, exceeded their implementation time, since working faster does not shorten those, and — taking a completed feedback or integration issue as the signal that an improvement landed — reports whether the same classification came back within 14 days of the latest landing, and separately after that. Issues closed for any other reason are counted apart, and a closed issue without a close reason fails the report. It reports the recurrence and never the verdict: keep, simplify or revert is decided in the retrospective. It reads, and with `--consolidate` writes, only the repository `origin` points to.|`make closed-loop-weekly FROM=<date> TO=<date>` / weekly workflow|

### Manual feedback consolidation

Closed Loop Weekly also prepares integration issues on its scheduled runs. It collects open,
classified Feedback Issues with an improvement and no existing integration reference. The model
job has read-only repository access. A separate publisher validates the proposed evidence and
classifications against the current Feedback Issues and creates the integration issues. The original
Feedback Issues remain open for a maintainer to review and close.

A partial publication can resume by re-running the failed publication job with the original proposal.
The markers on created issues identify writes that already succeeded and reserve that proposal's
source issues. Subsequent runs can process unrelated feedback. Close a source as a duplicate after
review and confirmation of its integration links. Manual workflow dispatch creates integration issues only when
`create_drafts` is selected. The report still runs when the model credential is absent.

From the repository root, run `go run ./scripts/agent/closed-loop weekly --consolidate`. This is the mode that
creates `feedback-integration` issues, posts destination links, and closes source issues as duplicates.
Each integration issue gets at least one classification its sources carry. Observations without a
classification stay open and are listed; add a `feedback/*` label and run the command again. If the
model proposes a concern without a supported classification, the run stops before writing anything.
It stops the same way when a `##` heading in the answer has no `sources:` line, names no source issue it was
given, or has more than one `sources:` or `kinds:` line; the error names the heading by its position. Run the command again to get a new answer.
It also stops when a proposed title or description cannot be published: the error names the concern by
its position in the answer and its source issues, and says whether the text looks like a secret, is
empty, or becomes empty once made publishable. The text itself is not shown. The secret check goes by shape, so text
without a secret can be refused too. Run the command again to
get a new answer; if it stops at the same place, edit the sections of those source issues. A saved plan is checked the
same way when it resumes: if any destination still marked `pending` cannot be published, neither GitHub
nor the plan is changed; edit its `concern` in `consolidation-v1.json`.
Run the same command again to resume an incomplete plan. A plan saved before classifications were
recorded stops at every destination still marked `pending`: add the classification, without the
`feedback/` prefix, to that destination's `concern.kinds` in `consolidation-v1.json`, then run the
command again. The regular weekly report stays read-only.

Run `go run ./scripts/agent/closed-loop weekly --consolidation-status` to see the saved
progress without writing to GitHub. The plan and lock live under `gbp-closed-loop/` in the Git common
directory, shared by linked worktrees in the same clone. Run consolidation from that clone until the
plan completes.

If an interrupted command leaves a lock, the status shows its path and PID. Verify that the recorded
process and its GitHub command have stopped before removing that lock file and resuming. Keep the
plan file so completed writes can be recognized.

When a GitHub write is uncertain, check the reported destination or source before retrying manually.
An uncertain creation or comment can be reconciled on resume when a single result matches the
operation marker and the planned content.
The status displays the marker and the plan stores the intended destination title, body, and sources.
An uncertain close is reconciled when the source is closed and its reference comment is present.
If it is still open, verify the destination links in its reference comment. If they are correct,
close the source as a duplicate and run the command again to record completion.
Older integration issues without a marker are reported as candidates for manual reconciliation.
