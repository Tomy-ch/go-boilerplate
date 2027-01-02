# Closed Loop

This document explains how the AI-feedback closed loop actually runs, day to day. It is an
interpretation of [ADR-0008 (agent-environment-alignment)](../adr/0008-agent-environment-alignment.md)
— which decides that the agent environment is improved in a loop rather than only added to — and of
[ADR-0010 (development-window-as-feedback-unit)](../adr/0010-development-window-as-feedback-unit.md),
which decides what the loop counts as one of. It is not a second source of rules.

```mermaid
flowchart TB
    A["Window opens · SessionStart"] --> B["Work · marks and transcript accumulate locally"]
    B --> C["Window closes · /clear · manual compact · SessionEnd"]
    C --> D["Send a finding with evidence and a concrete improvement"]
    D --> E["Weekly · deterministic tally of observations and labels"]
    E --> F["Retro · a human decides what to absorb"]
    F --> G["Improvement lands, with an evaluation date"]
    G --> H["After 14 days · re-measure"]
    H --> I{"Improved · Unchanged · Regressed · Insufficient"}
    I --> A
```

A closed window becomes a Feedback Issue when its published sections contain evidence and a
concrete suggested improvement. Counts and timings stay available in the local window report.
They do not create an Issue on their own.

Codex records a finding while its context is available through `marks.sh --feedback-note`. The
note records a classification, the friction, checkable evidence and a suggested improvement.
It belongs to the open window of that Codex session. It is stored outside the transcript and passes
the publication filter before issue creation. A later checkpoint replaces the previous one. The
sender neither reads Codex history into the automatic summary model nor contacts GitHub for a
new Codex window without a note. An explicit preview remains available.

## Where each thing lives

| Concern | Home | Why there |
| --- | --- | --- |
| Configuration — usage classes, opportunity predicates, which comment authors are machines | `.agents/closed-loop/` | Committed and reviewed like any other declaration |
| The index of sent windows | `gbp-closed-loop/` in the git common directory | Local to the clone. Without it, the sender has to find each window's issue again |
| A window's marks and buffered events | `gbp-closed-loop/` in the git common directory | Per-session, shared by every worktree of the clone. [ADR-0009](../adr/0009-long-running-agent-state.md) puts it there |
| The findings themselves | The issue tracker | Editable and deletable without a git operation, and visible to a colleague picking the work up |

Nothing in the repository is the source of truth for a finding. That is deliberate: a store whose
upkeep costs a commit is a store that stops being kept up, and the loop corrects and retires
findings constantly.

## What is observed, and by whom

Two layers, with different strengths, and the loop needs both.

**Marks carry meaning.** A workflow stamps the moment it crosses a phase boundary, because that
boundary exists nowhere else — a transcript records every turn without knowing which phase the turn
belonged to. Marks are shell, so they behave identically under every assistant. Their weakness is
coverage: a mark only exists if something wrote it.

**The transcript carries completeness.** Every tool call, every turn and its duration, every error
and interruption, recorded whether or not anyone thought to record it. Its weakness is meaning: it
cannot say what a turn was *for*.

So marks are primary and the transcript is the fallback. Where a mark is missing, the value is
derived from the transcript and labelled as derived — an implementation start recovered from the
first edit is worth having, and worth knowing it was recovered.

The moments themselves and the reasoning for each are in `.agents/closed-loop/marks.sh`, which is
where they belong: the script is what a later reader will open when they wonder why a mark exists.

Claude hooks associate each window with a session ID. Codex windows use the recorded rollout from
the configured Codex home and verify its session ID. If a rollout was archived, the reader can use
the same filename in the archive. If Codex compressed it, the reader uses the same filename with a
`.zst` suffix, preferring the uncompressed file when both exist. The totals count everything the
window's session did, in whichever checkout it worked. The turns offered to the model come only from
work inside this clone, because their summary is published in this repository's issue. Transcript
totals exclude the opening and closing seconds because the marks record whole seconds. A missing or
unverified session leaves transcript metrics unavailable. Recorded phase marks remain usable.

OpenCode records phase marks without importing transcripts. The first top-level prompt opens a
window, manual compaction rotates it, and session archiving or deletion closes it. An idle turn,
client disconnect, or automatic compaction does not close a window. Local reports identify these
windows as `opencode`. The OpenCode plugin does not call the GitHub sender; a marks-only OpenCode
window does not become a feedback issue when the sender runs separately.

### Branch and pull request attribution

The first work stamp starts branch attribution. Later stamps and the checkout hook record which
branch is active in the checkout the session is working in. Switching branches before the first work stamp is part of
preparing the checkout. Changes between stamps are visible only when the checkout hook runs.

The sender uses the branch recorded for the window. A window with conflicting branch samples
reports `branch_state: ambiguous`. A legacy window, a window with no usable branch sample, or a
window observed only at a detached HEAD reports `branch_state: missing`.

A pull request must have the recorded branch as its head in the same repository. Pull requests
that closed before the first work stamp are excluded. A pull request created after the window
closed needs a commit recorded by `commitAt` in that window. Multiple eligible pull requests leave
`pr_state: ambiguous`. An unavailable lookup or the absence of an eligible pull request leaves
`pr_state: missing`. The observation still carries the window's metrics. The sampled commit IDs
stay in the clone.

### Reading negative phase intervals

Each phase uses the first recorded stamp of its endpoints and follows the declared order in
`scripts/agent/closed-loop/window/window.go`. A negative duration appears as `out-of-order` in the window report.
The report and the feedback observation retain the signed difference for diagnosis. The weekly
wait-to-work comparison uses observed work intervals ending at or before PR opening. A negative
pre-PR interval makes the measurement unavailable for the comparison because the positive
intervals can overlap. Observations require both a pre-PR work interval and a merge wait.

The merge wait comes from the pull request's creation and merge times on GitHub. A window without a
single matching pull request, an unmerged pull request, or a merge time before creation has no
usable merge wait.

The order can differ in a valid workflow. A review of uncommitted changes may start before the
first commit. An implementation review may also start after the pull request opens. Either case
can produce a negative interval under the declared order.

Use the original marks, when available, to check which order occurred. GitHub records can confirm
when a pull request opened or a review was submitted. The submitted review and the start of a
local implementation review are different events. If the local stamp is unavailable, mark the
local start as unverified and keep the negative interval available for diagnosis.

## Deterministic first, model second

Most of what the loop reports needs no model at all. Skill invocations, tool failures,
interruptions, turn durations, phase intervals, review and merge latency — all of it is counted,
not interpreted. That layer runs offline, costs nothing, and its numbers are auditable.

A model is needed for exactly one thing: saying what someone found hard. It is given a narrowed
input rather than the whole corpus — the deterministic pass selects the turns worth reading before
a model sees any of them. Both halves matter: the narrowing is what makes the reading affordable,
and the reading is what makes the narrowing worth doing.

Turns that show friction are selected first: a correction, the turn before an interruption, the turn
after a tool failure. Those turns alone do not say how the work and its skills were used, so ordinary
turns fill the rest of the limit, those around a skill call first.

Automatic and default manual delivery run that reading through the developer's own Claude CLI, and
publish its prose and classification labels beside the deterministic observations. The selected
excerpts go to the configured external model. A section that quotes one is dropped before
publication, within the limits stated in [security.md](security.md#secrets), and
`dropped_sections` counts every section withheld, whether for a quotation, a credential shape or having
nothing left to publish. The sender skips Issue creation when the evidence or improvement is missing.
Older observations may carry `summary_state`:

| `summary_state` | Meaning |
| --- | --- |
| absent | A reading is present. An older issue may predate the field |
| `no-candidates` | The session was read, and it held no human turn that could be passed to the model |
| `failed` | The model could not be run, or its output was not publishable |
| `missing` | No verified session record was available for the window |
| `unsupported` | The client's sessions are counted but not summarized; Codex windows are summarized only by an explicit preview |
| `disabled` | The run was given `--no-summary` |

An explicit preview performs the same reading for one verified Claude or Codex session and displays
it locally without publishing. A Codex turn is read only from the rollout's record of the user's message,
never from context injected into the model input. People can add their own finding or classification. A retired comment retry preserves the issue link.
An old retry with an unknown issue number is shown separately and skipped.

Findings record which half produced them: `model_kinds` lists the classifications the model chose,
or `none`. Where the field is present, a `feedback/*` label missing from it was added by a person. A count and a reading are not equally strong evidence,
and a report that blurs them cannot be argued with.

## Cluster worker assignments

The worker starts a marked development window when it receives an assignment. The window ID is
recorded with the assignment and stays available after automatic compaction. Before returning a
blocked or handoff report, the worker saves publishable friction, evidence and a concrete
improvement in the window's local checkpoint. The checkpoint travels with the window in the Git
common directory. Explicit completion closes the window and starts delivery outside the worker's
context. Manual compaction and session end retain their normal window boundaries.

A checkpoint with all three sections and a recognized classification becomes a regular Feedback
Issue. Delivery applies the existing publication filter to every section. A window with metrics
alone adds a structured comment to the repository's dedicated worker observation Issue. Its
comments contain the window ID and deterministic observation data. Worker observation comments
omit the branch, PR and free text. The sender verifies the destination and reconciles the comment
by window ID before it retries a send. Weekly reports deduplicate the same ID and tally those
windows by close time in the requested period. Findings enter the usual Issue consolidation.

To enable the metrics route for a repository, create one open Issue with the label
`feedback-worker-observations` and put `<!-- closed-loop-worker-sink:v1 -->` on the first line of
its body. Only observation comments on that Issue from repository owners, members or collaborators
are counted. Multiple matching Issues make the destination ambiguous.

## Other Issue and pull request comments

A reviewer's remark is where a problem is finally stated in words, and it appears in no session
log. The loop does not fetch review comments yet. When it does, it must filter them, because on this
repository most comments are scanner output rather than remarks. The
declared list of machine authors is in `.agents/closed-loop/comment-authors.yaml`; an author not on
it is treated as human, since admitting noise degrades a report while dropping a person's remark
loses the finding entirely.

Reading them would also supply the half of lead time that implementation speed cannot explain. A pull
request that opens quickly and merges slowly consumed the same calendar as one that opened slowly,
and only one of those is fixed by working faster.

## Skills are judged against their class

A skill that nobody called is not thereby useless. Most of this repository's skills are
situational or lifecycle — they wait for an occasion, and an occasion that did not arise in a
given week says nothing about the skill. Judging on call count alone would retire the entire
scaffolding suite the first month without a new endpoint.

So each skill declares a class and, where one can be written, a predicate that says when a window
*could* have used it. Coverage — used over could-have-used — is the measure that would mean
something, and it exists only for the skills whose predicate could be written honestly. There is
no general way to observe an opportunity; the ones that cannot be expressed are marked as such and
judged on something else. The declarations are in `.agents/closed-loop/skill-meta.yaml`.

Today those predicates are prose and no evaluator reads them, so the loop reports observed call
counts and lists uncalled skills only when the supplied inputs support that conclusion. The
period report shows per-client input coverage. Its JSON `inputs` field records read and incomplete
file counts and unreadable directory counts. `uncalledSkills` is `null` when a conclusion is
unavailable, including when part of the input is missing or there are Codex sessions whose skill
calls the parser cannot observe. Counts still reflect the events the report could read. A count
alone does not justify retiring a skill.

## What the loop may not do

It surfaces; it does not decide. Which improvement to absorb is a human's call, and so is whether
a landed improvement that did not work should be simplified, reverted, or kept anyway. The AI-tool
configuration directories stay outside an agent's default scope and are reached only through the
skill that owns them.

The re-measurement after a change is the step that keeps this from becoming an accumulator. Skipped,
the loop degrades into the thing [ADR-0008](../adr/0008-agent-environment-alignment.md) adopted it
to prevent: an environment that only grows.

**A completed Feedback Issue marks an improvement as landed.** That can be the original Issue or a
completed integration Issue with references to the original observations. The integration close date
is the landing date. Issues closed for any other reason are not landings; the report counts them
separately. If a closed Issue has no close reason, the report fails instead of guessing.

Consolidation gives every integration Issue at least one classification that its sources support,
and creates none without one. It also creates none when any proposed title or description cannot be
published ([security.md](security.md#secrets)), because closing the sources would then leave that
concern recorded nowhere. Recurrence is compared per classification, so an Issue with two
classifications counts under both. Older completed integration Issues without a classification
cannot be compared until a person adds one, and the report shows how many there are. An added
classification counts only when at least one of the original Issues has the same classification.

The report compares the fourteen days after landing. Until they have passed, the result is
undetermined. Original observations with the same classification count as recurrences in that period
however they were closed. Later ones appear in a separate column. Whether the improvement worked,
and whether to keep, simplify or revert it, stays with the people in the retrospective.

By default, the weekly report covers the latest completed Monday-to-Sunday week in JST. A scheduled
run that starts late, or a manual run later in the week, therefore covers the same week. With only a
start date, the period ends on the day before the run. With only an end date, it covers the seven
days up to and including that date. Explicit dates are inclusive and must be completed days. The end
of the last date is the cutoff for completion and recurrence. The report reads all Feedback Issue
pages, so older improvements remain eligible for re-measurement. It uses the issue details available
at the time of the run, including current classification labels and closure status.

## Keeping this interpretation current

This is a describing document. Update it when the relationship it describes changes, not when an
implementation detail moves. Governing documents and accepted ADRs are not silently corrected from
implementation drift; raise conflicts as [docs/rules.md](../rules.md) requires.
