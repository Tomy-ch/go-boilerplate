---
name: impl-issue
description: >-
  Drive a GitHub issue from environment setup to a merged PR as a semi-automatic pipeline whose stopping points are enumerated rather than judged. Use whenever the user hands over an issue URL or number to be worked end-to-end (「この issue やって」「wt 上で解決しよう」「着手して PR まで」), or asks to resume such a run. It sets up an isolated worktree and DB slot, builds a written plan and holds it for the user's approval before coding, then runs to a merged PR, stopping only where its closed list says and recording every other call for the PR. It owns orchestration and no implementation judgment: the work is delegated to `commit` / `submit-pr`, to the unconditional `settle-comments` pass that ends implementation, and to the peer review skills `impl-review` / `test-review`, and design decisions are surfaced, never taken. Do NOT use it for a change with no issue behind it (`commit` + `submit-pr`), for reviewing an existing diff (`impl-review` / `test-review` / `settle-comments`), or for authoring skills (`manage-skill`).
argument-hint: '<issue-url-or-number> [--review-mode=all|harmful|issues] [--issue-mode=search|file] [--flow=record-on-tripwire|halt-on-tripwire] [--plan=full|draft-review|single]'
---

# Impl Issue

Semi-automatic issue → PR pipeline. The machine handles progression, bookkeeping, and detection; the
human keeps every judgment call. A long autonomous run stops being a black box because each departure
from the approved plan surfaces when it happens rather than at the end.

The commands live here so a run is reproducible from this file alone. Detail that drives itself stays
behind pointers: `.makefiles/README.md` (target registry), `docs/maintenance/db-worktree-pool.md`
(slot pool), `docs/development-flow.md` (per-change-type flows).

A Japanese reference translation lives at `SKILL.ja.md` in this directory (for human reference only;
not loaded as a skill).

## When to Use

- The user hands over an issue URL / number and wants it taken to a merged PR.
- The user asks to resume a run that stopped at a decision point.

Do NOT use it for a change with no issue behind it (`commit` + `submit-pr` directly), for reviewing an
existing diff (`impl-review` / `test-review` / `settle-comments`), or for authoring skills
(`manage-skill`).

## Contract

| | |
| --- | --- |
| **Owns** | issue → merged PR のパイプライン進行、承認済み計画と実物の突き合わせ、人間判断が要る瞬間の機械的検出 |
| **Never** | 未決の設計を独自に補完する / 実装判断そのもの（委譲先が持つ） |
| **Starts when** | 採択済みの issue が提示されたとき |
| **Stops when** | 下表の 5 箇所だけ。それ以外では停止せず、判断は PR コメントへ記録する |

## Stopping — the complete list

Where this pipeline stops is a specification, not a judgment. It stops here and nowhere else:

| # | Where | What is decided |
| --- | --- | --- |
| 1 | Step 0 | The four modes, in two back-to-back calls, before anything else |
| 2 | Step 3 | Approval of the written plan |
| 3 | Step 4 | A trip-wire whose row says halt |
| 4 | Step 7 | Which of the two peer review skills to run, each with its estimated return |
| 5 | Step 8 | Runtime verification failed; and the merge itself |

**A stop is the end of a turn, not a question.** Read as "asking the user something", the list is
easy to satisfy while breaking it: the failure that actually happens asks nothing. A phase completes,
a progress report is the natural thing to write, and the report ends the turn — no approval was
requested, so the prohibition below never fires, yet the run is over and the rest of the work is back
with the user. Apply the list to turn endings, not only to questions.

Reports are how a long run stays legible; letting one be the last thing in the turn is the failure.
Write it, then keep working in the same turn. 「続けます」 and 「次は〜します」 are evidence of this bug
rather than a plan — you can only write them because you already know the next step, which means
nothing is blocking you. Do that step instead of announcing it.

**Being blocked is not stopping.** A turn also ends where the run has handed off to something outside
itself — CI, a background command, a delegated agent — and nothing independent of that handoff is
left to do. Nobody was asked to decide anything there, and what resumes the run is the notification
rather than an answer; the Merge step is built on exactly this, which is why it waits through a
background command instead of a foreground loop. The test is whether a decision about the work is
sitting with the user: if one is, it is a stop and belongs to the five rows; if none is, the wait is
a block, and the turn ends only when nothing is left that does not wait on the same thing.

Three moments look like stopping points and are not. Each is where an unlisted stop otherwise creeps
in:

- **A phase boundary.** The Step 3 approval covers Steps 4–9, because the plan enumerates the whole
  run and that is what was approved. A phase ending is not an event — and neither is a seam, where
  the run writes its record, recommends compacting, and continues; the PR seam asks first, but what
  it asks about is not the work.
- **A subagent's completion notification.** Reviews and audits fan out; a report arriving is where
  work resumes, not where it pauses.
- **A mode settled in Step 0.** That is spent authority. Re-confirming a fix which review mode already
  authorized asks the user to approve the same thing twice.

Asked one at a time, a stop always looks cheap while its cost is diffuse, so "ask" wins every
individual judgment. That is why the list above is closed rather than advisory.

## What this skill does NOT do

It holds no implementation judgment. It never decides which design to adopt, whether a reviewer is
right, or whether a finding deserves an issue. It routes those to the user and records the answer.

| Work | Owner |
| --- | --- |
| Commit splitting and execution | `commit` |
| Push + PR create/update | `submit-pr` |
| Review of the change itself | `impl-review` |
| Review of the tests | `test-review` |
| The comment stock of the touched declarations | `settle-comments`, unconditionally at the end of Step 4 |
| The implementation itself | you, following the approved plan |

The two review skills are peers: neither invokes the other, and each is asked for separately (Step 7).
`settle-comments` is not among them — it runs unconditionally at the end of Step 4.

## AI Modification Scope

`AGENTS.md` confines AI edits to `internal/` / `pkg/` / `database/` / `openapi/` and treats everything
else — `.github/workflows/`, `docker/`, `scripts/`, `docs/`, `.makefiles/`, root dotfiles — as out of
scope. **Invoking this skill is the explicit user instruction that relaxes that**, because this skill
is issue-generic: the issue decides the surface, and an issue about CI, tooling, container images, or
documentation cannot be resolved inside the four default directories.

The relaxation is bounded, and the bound is the plan:

- The Step 3 plan's **Files to touch** section is the permitted surface. A sensitive path outside the
  four default directories must appear there **before** it is edited, named explicitly rather than
  implied by a glob.
- Say so when presenting the plan, so the user approves the sensitive paths knowingly rather than
  discovering them in the diff.
- Reaching a sensitive path the plan does not list halts under either flow mode (trip-wire 1′,
  Step 4). Ask; do not widen the surface and report it afterwards.

Hard-protected even during this skill (never touch, regardless of what the issue asks):

- `AGENTS.md` / `CLAUDE.md`
- Generated files: `**/*.gen.go`, `*_mock.go`, `**/openapi.gen.yaml`, and generated content
  under `docs/` (`docs/openapi/**`, `docs/coverage/**`, `docs/db-schema/**`, `docs/godoc/**`, and portal build outputs). Regenerating through a `make` target is fine;
  hand-editing is not.
- Anything under `permissions.deny` in `.claude/settings.json`
- Existing files under `database/migrations/**` (new migration files only)

## Step 0 — Confirm the four modes (two consecutive `AskUserQuestion` calls)

Ask before anything else, in two back-to-back calls: the three run-policy modes, then the plan mode.
Two calls rather than one because they answer different questions — how the run behaves, and what the
planning phase costs — and because a single call caps at four questions, which would leave no room to
ever add a fifth mode. **This is still one stopping point.** The user answers both without the run
doing anything in between; a second dialog is not a second stop.

Defaults are marked; the user's choice always wins.

### First call — run policy

**Review mode** — what happens to a review finding.

| Mode | Confirmed finding | Everything else |
| --- | --- | --- |
| `all` | Apply, even if the change is large | — |
| `harmful` *(default)* | Apply only what is clearly harmful within the change's scope | Route to issue mode |
| `issues` | Apply nothing | Route to issue mode |

**Issue mode** — how an unrelated finding becomes tracked.

| Mode | Behavior |
| --- | --- |
| `search` *(default)* | Search existing issues first; on a duplicate, comment there instead of filing |
| `file` | File without searching |

`issues` × `file` produces the most new issues of any combination. Before executing it, show the count
and confirm — a review easily yields a dozen findings, and a dozen new issues is itself noise.

**Flow mode** — what a trip-wire does. The names carry their trigger because this mode governs
trip-wires only; it is not a posture for the run, and it reaches none of the other four stopping
points.

| Mode | Behavior |
| --- | --- |
| `record-on-tripwire` *(default)* | Record the call and continue; surface every recorded call in one PR comment at the end |
| `halt-on-tripwire` | Stop at that trip-wire and ask |

**Neither mode reaches the trip-wires marked halt in Step 4.** Those are architecture, domain and
policy decisions, which `AGENTS.md` keeps behind a human gate unconditionally. The mode decides only
what happens at the remaining rows: `record-on-tripwire` continues and records them,
`halt-on-tripwire` asks about them too — worth picking when the user is present and wants scope
growth surfaced as it happens rather than at the end.

### Second call — plan mode

**Plan mode** — how much the planning phase spends. Step 3 has three stages; this decides which of
them run. **Every mode satisfies Step 3's invariant** (the plan is seen by a model that is not the
implementer's) — that is not what is being traded away here. What varies is how many passes the plan
gets, and how many of those land on a frontier tier.

| Mode | Stages | Cost |
| --- | --- | --- |
| `full` *(default)* | 3a + 3b + 3c | Three passes — the drafter's, plus two more on a top tier |
| `draft-review` | 3b + 3c | Two passes; the framing stage is skipped |
| `single` | 3b only, drafted by a model that is not the implementer's | One pass |

**Say what the mode costs when you ask, not just what it does.** This is the one mode whose price is
paid every run regardless of the issue's size, so a default that is never priced is a default that
gets paid by accident. A one-line documentation fix and a cross-layer feature do not deserve the same
planning budget, and the user is the only one who knows which this is before Step 3 has read anything.

Recommend `full` when the issue spans layers, changes a contract, or names a design decision;
`draft-review` when the shape is already settled and only the details need working out; `single` when
the change is small enough that the plan is a formality — and say which one you are recommending and
why, rather than presenting three unpriced options.

## The run record — where "record the call" writes to

This pipeline is told to record things: a trip-wire it continued past, a gate it skipped, a reviewer
finding it rejected, a judgment it deferred. Step 9 owes all of them to a PR comment at the end.

**They go in a file, appended as they happen** — beside the plan, under the worktree's gitignored `tmp/`,
named for the issue. Not into the conversation.

A long run outlives its own context. Whatever is only remembered gets summarized away somewhere in
the middle, and the failure is silent in both directions: Step 9 still writes a confident PR comment,
and nothing in it says an entry went missing. A file is also what makes the run resumable — a session
that picks this up later can recover which modes were settled and what has fired since, which no
amount of inspecting the worktree will tell it.

**Head the record with its scope** as soon as the worktree is assigned: the absolute worktree path,
the branch name, the exact originating issue URL, and the PR number and URL — or `not created`.
Replace `not created` with the PR the moment `submit-pr` opens it, not at the next seam. Put the same
fields first in every compaction summary or resume handoff. Keep each record in its own worktree's
run, and select a record by the task you were assigned, never by recency — another window's newer
record is not yours.

Append one line per event, each carrying what happened and what was decided:

| Written at | Entry |
| --- | --- |
| Step 0 | the four settled modes |
| Step 2 | the scope header, once the worktree is assigned |
| Step 3 | the plan file's path; the planning-stage entries below; at approval, the approved comment apply mode |
| Step 4 | every trip-wire that fired — its number, what triggered it, and the call taken |
| Step 6 | every gate that did not run, and why |
| Step 7 | every finding rejected, or fixed differently than proposed, with the reason |
| Step 8 | the PR number and URL in the scope header the moment the PR opens; what runtime verification covered, and what it did not |

For each planning stage (3a, 3b, 3c), record the selected plan mode, the stage, and its outcome in
its own entry. Use `completed` or `failed` for each dispatch attempt, `omitted` when the chosen mode
excludes the stage or the stage rules below skip it (3c when 3b's model already differs from the
implementer's and the change is too small for a second pass), and `unavailable` when a selected
stage cannot be dispatched. Record the
requested model and effort for each attempt, then the actual model and effort as the Claude
runtime's metadata for that subagent reports them. Write `unknown` for each actual value the
runtime cannot confirm. For an omitted or unavailable stage, record the reason. Keep retries as
separate entries.

Store these planning-stage entries in a JSONL sidecar beside the run record so they can be counted
without interpreting prose. Follow the [planning-stage record format](../../../scripts/agent/plan-stage-usage/plan-stage-usage.md).
The sidecar is where these entries live; do not write them into the run record a second time.

Write the entry when the event happens, not in a batch at the end — a batch is exactly the thing a
compaction eats. Step 9 then builds its comment by reading the run record and its planning-stage
sidecar, never by recalling the run.

## Seams — where compacting is cheap

Two points in the run carry almost nothing forward, because everything that matters is already on
disk. They are worth naming, because compaction that happens on its own lands wherever the window
happens to fill, which is routinely mid-implementation.

| Seam | Everything downstream needs | Where it already lives |
| --- | --- | --- |
| After Step 5 (implementation reconciled) | the approved plan, the diff, the calls taken so far | the plan file, `git diff`, the run record |
| After the PR is opened (Step 8, before runtime verification and while CI runs) | the PR, the branch, the calls taken so far | GitHub, `git`, the run record |

At either seam: **write the run record first, then recommend compacting, then keep going.** Recommend
it rather than merely mentioning it — a seam that announces an option nobody acts on saves nothing,
and the record has already made everything downstream recoverable, so there is no case for holding
context here.

**At the PR seam, ask.** Everything after it — `make dev-up`, the curl transcripts, the traces, the CI
logs — is the heaviest reading left in the run, so this is where compacting pays most and where an
unread notice costs most. The one exception is a run under standing full delegation with the user
away: there, announce it and continue, because a question nobody is present to answer stalls the run
at the moment it was told to finish on its own.

The Step 5 seam recommends without asking. It sits in front of work the run can get on with, so
blocking there buys nothing the PR seam does not already buy better.

**Neither seam is a stopping point, and the list stays at five.** That list enumerates where a
decision about the *work* is the user's to make; compaction decides nothing about the work and the run
proceeds either way. Asking at the PR seam does halt progress until it is answered — say so when the
run is unattended rather than treating the halt as free.

The implementation phase is the one that cannot be delegated to a subagent, so it is where a window
actually fills; the planning stages and the reviews already run as subagents and their windows never
reach this one. That asymmetry is why the seams sit where they do.

## Step 1 — Kickoff

```bash
printf '\033]0;%s\007' "<issue-number>-<slug>"   # label the window so parallel runs stay distinguishable
gh issue view <n> --json number,title,body,labels,state,comments
```

**Compare the issue against the actual base before writing anything.** An issue body is a snapshot of
the repo as it was when someone wrote it; line numbers, "X does not exist yet", and "Y has no consumer"
go stale. Verify each factual claim against the base you are about to branch from.

Then post a kickoff comment recording branch name, base commit, isolation method, and — most
importantly — **every discrepancy found above**. This marks the issue as taken and gets the
corrections to the user while they are still cheap.

```bash
gh issue comment <n> --body-file <file>
```

## Step 2 — Secure the environment

Do this before any code is touched, so nothing lands in a shared checkout. Which half applies depends
on whether the worktree exists yet — setting one up and resuming into one are different operations,
and running the first against an already-live worktree destroys work.

### Initial setup — no worktree yet

```bash
# 1. Resolve the active release line off origin's live state.
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }

# 2. Branch from current origin, not a stale local ref.
git fetch origin "$BASE"
git worktree add -b feature/<n>-<slug> ../go-boilerplate.worktrees/<n>-<slug> "origin/$BASE"

# 3. Lease a DB slot: own databases (wt<N>_local / wt<N>_test), API port 8080+N, mock-auth 2010+N.
cd ../go-boilerplate.worktrees/<n>-<slug> && make slot-acquire

# 4. A fresh worktree has no vendor/ and air builds with --mod=vendor, so serve would fail without this.
go mod vendor
```

`make base-branch` reads `origin`'s live state. Use nothing else: the local `refs/remotes/origin/HEAD`
is fixed at clone time and `git fetch` never updates it, the GitHub default branch stays on an earlier
release line, and the harness's own "Main branch" line reports that same stale symref. All three answer
without warning, so a branch cut from a generation-old base looks correct until the files everyone
expects turn out to be missing.

If `slot-acquire` reports failure, run `make slot-status` before retrying — the lease often succeeded
even when the command errored.

**Never release the slot on your own, and do not offer to during cleanup.** A slot is cheap to hold
(the lease is reclaimed automatically once stale) and expensive to lose mid-task; only the user knows
when the work is really over.

If the user's instruction named a release version other than the resolved one, ask before branching —
a deliberate backport target is the one case the resolver cannot know about.

### Resuming into an existing worktree

Setup already happened. Observe it and report what you found; do not re-run any of it.

**Verify the scope before using a run record or a handoff** — on every resume, including one that
follows a compaction. Change no state until this is done:

1. Read the assigned worktree's root and branch with `git rev-parse --show-toplevel` and
   `git branch --show-current`. Compare them, and the exact issue URL from the current task or its
   verified kickoff comment, with the record's scope header and any handoff's.
2. If a PR is recorded, open that exact URL on GitHub, confirm its head branch and repository match
   the assigned work, and read its current state. If the record says `not created`, look for a PR on
   that head, and update the record only when the PR can be confirmed as this task's. A similarly
   named branch, or an issue or PR number alone, does not confirm it.
3. If a header is missing or its fields disagree, set that record or handoff aside and report the
   discrepancy. Look for matching evidence in the assigned worktree and on GitHub, and recover only
   the decisions and completed work that can be verified as this task's. Ask which task to resume
   only if its identity is still ambiguous, and leave any action that depends on an approval you
   cannot verify pending.

**Then read the matching run record before resuming work.** Inspecting the worktree recovers where
the work is, not what has been decided about it — the settled modes, the trip-wires that fired, the
gates that were skipped are in that file and nowhere else. A resume that skips it silently restarts
with a blank decision history and loses every one of them from Step 9's comment.

The session-start environment line (`[agent-env] checkout=… branch=… vendor=… db-slot=…`) already
carries the three facts that matter — which checkout this is, whether `vendor/` exists, and which DB
slot is held. When it is present, state those back before continuing rather than re-deriving them.

Do not depend on it being there. A hook can be absent, disabled, or attached to a harness that never
ran it, and the fallback has to be inspection rather than repair. Every command below only reads:

```bash
git rev-parse --show-toplevel
test -d vendor && echo 'vendor: present' || echo 'vendor: absent'
cat .gobp-db-slot 2>/dev/null || echo 'slot: none'
```

A missing or malformed slot is a fact to report, not a fault to fix on the spot. Lease one with
`make slot-acquire` immediately before DB-backed work actually begins — the first `make go-test`,
`make dev-up`, or `psql` — and not before. `go mod vendor` is the same: run it when `vendor/` is absent
and a build is imminent, not as a resume ritual.

**Never acquire a slot or reinitialize a database because a session resumed.** `slot-acquire` and the
`db-*-reinit` targets rebuild the slot's databases from scratch, so a reflexive resume-time acquire
destroys the state belonging to the very run it is resuming.

## Step 3 — Plan, then wait

**The invariant: the plan is seen by a model that is not the implementer's.** The three stages below
are one default way of satisfying it, not the rule — read the rule off the session's own model rather
than off a model name written here.

No later gate re-opens the plan: `impl-review` / `test-review` both take the finished
change as their subject, so whether the plan solves the issue at all is checked here or nowhere.
Drafting it well and drafting it unbiased are different jobs, so they run as separate stages. **The
three add no stopping point** — the approval at the end is the same single wait.

| Stage | Runs on | Produces | Runs in |
| --- | --- | --- | --- |
| 3a Framing | a tier at or near the top, on a family that is not the implementer's | the questions the plan must answer — nothing else | `full` |
| 3b Research and draft | the strongest tier available for research and drafting, as a subagent | the plan file | every mode |
| 3c Plan review | the same model as 3a; in `single`, the invariant is carried by 3b instead | findings, appended to the plan file as their own section | `full`, `draft-review` |

**Resolve each stage's model at runtime; do not read one off this file.** Model ids here are
`<family><generation>`, and the session states which model is running it, so both facts this section
needs — which family is the implementer's, and which tier is above which — are available when Step 3
executes. A name written into a skill is a snapshot of a roster that changes; the properties above do
not. Under `single`, 3b's model must be a family that is not the implementer's, because it is then
the only pass the plan gets.

### 3a — Framing

Hand it the issue body, the Step 1 issue-vs-base discrepancies, and the paths you have already read.

**It returns open questions, not answers.** It has read almost nothing of the repository at this
point, so anything it asserts is a generality — and a generality handed to a stronger drafter anchors
rather than widens. Ask it what must be decided and where a plan of this shape usually misses
something. Refuse a draft plan, a recommendation, or a
direction if it returns one.

### 3b — Research and draft

Run it as a subagent, so the research happens in a window that carries none of the orchestrator's
accumulated framing. Give it the issue, your Step 1 corrections, the paths you have already read, and
3a's questions. Tell it to verify your summary rather than trust it.

It owes an answer to **every** 3a question — either how it decided, or that the question does not
apply here.

The plan is a written artifact, not a chat message, because Step 5 compares against it mechanically.
Write it under the worktree's gitignored `tmp/`: a real directory inside the working directory, never a
symlink to one outside it — writing outside the session's working directories stops on a permission
prompt, and a run that waits on one stalls with nobody to answer. It must contain:

| Section | Why it is required |
| --- | --- |
| Files to touch | Step 5 diffs this against `git diff --name-only` |
| Per-step deliverables | Lets a partially-finished run be resumed or handed over |
| Chosen options **and rejected ones, with reasons** | Trip-wire 2 fires when a rejected option is later adopted |
| Gate table | Fixes at plan time whether runtime verification is required, so it cannot be quietly dropped |
| Comment pass | Names the `settle-comments` apply mode that the plan approval includes |

### 3c — Plan review

Whether it is required is derived, never assumed:

- **3b's model is the implementer's** — the ordinary case, where the strongest tier for drafting is
  also the one running this session. The plan has been seen by no other model yet, so **3c is
  required.**
- **3b's model already differs from the implementer's** — the session runs on a family that is not
  the strongest drafter. The invariant is satisfied the moment 3b finishes, and 3c is optional: run
  it when the change is large enough to be worth a second pass, skip it when it is not.

Append its findings to the plan file as their own section and **present them beside the plan, not
folded into it** — a reviewer that silently rewrote the plan would hide the disagreement at the moment
the user is being asked to approve it. The user arbitrates each finding at the approval below.

### Then wait

Present the plan and **wait for approval. Do not implement before it.**
When approval arrives, record the approved comment apply mode in the run record.

**That approval covers Steps 4–9.** The plan enumerates the whole run, so no phase inside it needs
approving again; the run continues to the next stopping point on its own.

## Step 4 — Implement, watching five trip-wires

The plan is approved and implementation begins — the boundary between deciding and building, which
only this skill knows:

```sh
.agents/closed-loop/marks.sh planApprovedAt 2>/dev/null || true
.agents/closed-loop/marks.sh implStartedAt 2>/dev/null || true
```

Follow the approved plan. These triggers are deliberately mechanical — relying on you to *notice* that
a decision was significant is exactly how drift goes unreported.

| # | Trip-wire | Default | Why |
| --- | --- | --- | --- |
| 1 | Touching a file the plan does not list, **inside** the four default directories | Record | Scope grew, but within the surface `AGENTS.md` already permits |
| 1′ | The same, **outside** them (`docker/`, `scripts/`, `.github/`, `docs/`, `.makefiles/`, root dotfiles) | **Halt** | The plan is the permitted surface; widening it is the user's call |
| 2 | Choosing an option the plan rejected, or a third one | **Halt** | The rejection had a reason; overriding it silently discards that reasoning |
| 3 | A lint/CI failure rooted in an architecture rule (`interfacebloat`, `gocognit`, `depguard`, architest, …) | **Halt** | These are not formatting — satisfying them changes the design |
| 4 | Rejecting a reviewer's finding, or applying a different fix than proposed | **Halt** | A finding can be correct while its proposed fix is harmful; that judgment is not yours alone |
| 5 | Skipping a gate | Record | Step 6 already requires stating it in the PR |

**The implementation is not finished until the comment pass has run.** Write the code bare, then invoke
`settle-comments` over the declarations this change touched. `AGENTS.md` puts it here rather than in
Step 7 because the judgment only works once generation has stopped, and it is **unconditional** — its
return is not estimated and the user is not asked whether to run it. Its own questions still apply:
pass the scope (the touched declarations) and the apply mode so it does not re-ask what this run has
already settled.

**Halt rows halt under either flow mode** — they are the human gate `AGENTS.md` places on architecture,
domain and policy decisions. When one fires, present the situation with your recommendation.
`halt-on-tripwire` extends that treatment to the Record rows; `record-on-tripwire` appends them to
the run record and continues, and Step 9 surfaces every recorded call in one PR comment — built by
reading that file, not by recalling the run.

### When code generation is blocked

The generation make targets wrap `docker compose run … make <target>-ci`, and the `-ci` halves run on
the host with mise-installed tools. When the container runtime is unavailable, call them directly:

```bash
make gen-bundle-oapi-ci            # OpenAPI bundle
make gen-api-docs-ci               # docs/openapi/index.html
cd <pkg> && mockgen -source=<f>.go -destination=mock/mock_<f>.go.gen.go -package=mock_<pkg>
```

Only `make gen-query` truly needs the container, because it reads a database built from the migrations, and only
when a migration was added.

One trap. `make gen-query` runs `go run ./cmd/`, which compiles the Repositories, so code that uses a table or a column
before its DAO exists stops the generation. Add the migration, run `make gen-query`, then write the Repository. If the code
is already there, stub it for the duration of the generation, then restore it (`cp` the file first). The `//go:generate` lines take the spec by a path relative to their package, so
`go generate` works from the host as well as inside the container:

```bash
cd internal/controller/httpstack/oapi/validator && go generate ./
```

Changing an OpenAPI description alone still moves three artifacts: the bundle, `docs/openapi/index.html`,
and that embedded spec. Miss one and CI's generate checks fail.

## Step 5 — Reconcile the plan against reality

Run this before the gates. Compare:

- `git diff --name-only` against the plan's file list — report additions and untouched entries.
- Options actually taken against the plan's chosen/rejected lists.
- Gate table entries against what you actually ran.

Present the deltas. A long run drifts for good reasons; the problem is drift the user never saw. If
nothing drifted, say so in one line and move on.

## Step 6 — Local gates

Whether to run tests and lint here is decided by `AGENTS.md`, *Recommended Commands*. CI runs every check in
any case. **Say in the PR which ones were not run locally**: silence reads as "verified".

Runtime verification is deliberately *not* here. It belongs after the PR exists (Step 8), so CI runs
in parallel with it instead of after it.

## Step 7 — Review

A completed change has two review subjects, each owned by one skill: `impl-review` (the change) and
`test-review` (the tests). They are peers — neither invokes the other — so this step must not silently
pick one. The comment stock is **not** a third subject here: `settle-comments` already ran at Step 4 as
part of implementing, so there is nothing left to estimate.

Follow the Review Phase Protocol in `AGENTS.md`: **estimate each skill's return from the context this
run already holds** — which layers the change touched, whether the tests moved at all, what an
earlier pass already covered — then ask the user per skill, stating that estimate and its reason, and
run what they approve. "Shall I run all three?" is not a question; it hands the cost back unpriced.

This step is where the estimate is cheapest to make: the plan, the diff, and the Step 5 reconciliation
are already in hand.

Handle findings per the review mode from Step 0. Auto-application is confined to what is
machine-checkable — formatting, lint fixes, comment-quality findings, regenerated artifacts. **A fix
that changes the design is always a decision point**, even under review mode `all`: `all` authorizes a
large rewrite, not an unreviewed one.

Then present every recorded trip-wire and deferred judgment together, in one place. Batching beats
trickling: the user sees the shape of the whole run at once.

## Step 8 — PR, then runtime verification, then merge

When this step merges the pull request, stamp it — a merge performed here is observed by nobody
else until the loop goes back to `gh` for it:

```sh
.agents/closed-loop/marks.sh mergedAt 2>/dev/null || true
```

Open the PR first via `submit-pr`, so CI starts while you verify locally. Write its number and URL
into the run record's scope header as soon as it opens.

### Pass issue completion evidence to the PR workflow

Pass `submit-pr` each originating issue's exact URL — the one handed over, plus any the plan folded
in — with its acceptance conditions and the evidence available so far, including any conditions still
pending. `submit-pr` owns proposing, applying, and verifying the authorized Development links; do not
add closing keywords or edit the PR body here. Record the verified and pending links in the run
record. If the PR opens before acceptance is complete, return to `submit-pr` with the newly available
evidence before merging. Report any link that could not be applied or verified with both the PR URL
and the issue URL.

### Runtime verification — the merge gate

Exercise the real HTTP path against the running system. No mode relaxes this.

```bash
make dev-up                                   # API on 8080+N, mock-auth on 2010+N

TOKEN=$(curl -fsS -X POST http://localhost:201N/default/token \
  -d 'grant_type=password' \
  -d 'client_id=go-boilerplate-client' \
  -d 'password=unused' \
  --data-urlencode 'username=<seeded-subject>' \
  | python3 -c 'import sys,json;print(json.load(sys.stdin)["access_token"])')

curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" http://localhost:808N/v1/...
```

`docs/design/auth.md` is canonical for this — the mock provider's standard token endpoint,
minting a token without a browser. Where this snippet and that document disagree, the
document decides.

The token subject must be the identity `subject` string the seed registered, not an internal UUID —
the seeded UUID rows belong to a different issuer than the one the slot's port produces, so a UUID
yields a confusing 401. Resolve real subjects from the identity table when unsure:

```bash
docker exec gobp-shared-database-1 psql -U postgres -d wt<N>_local -c \
  "select subject from <identity table> where issuer = 'http://localhost:201N/default';"
```

Check the happy path, the error paths the change introduces, and — for a protected operation — that
omitting the token gives 401. Then **read the traces in the LGTM stack and confirm the request took
the path you expect** (controller → usecase → infrastructure, with the SQL you intended). A response
code alone does not prove the request reached the layer you changed; a wrong-but-plausible route
produces the right status for the wrong reason.

**Green CI is not a substitute.** Review lenses and CI checks are static analysis or tests that stop
at the database layer, so a documented status code the middleware never lets the request reach passes
all of them. One real HTTP request settles it.

When runtime verification cannot run at all, there are two honest options and no third:

1. Do not merge yet.
2. Add an integration test driving the same HTTP path, and merge on that.

Say plainly which one you took.

### Merge

Follow `submit-pr` Step 8, **Check CI before waiting**, before asking to merge. Reuse the
completed result if the PR has the same head and base and all expected checks were verified.
For checks still running, run that procedure's watch as a background command rather than a
foreground sleep loop, so one completion notification arrives. Bring any conflict, unexpected
status, or unverified check back to the shared procedure.

Before asking to merge, return to `submit-pr` to recheck the Development links for the issues the PR
fulfils and resolve any pending verification within the authorized scope. Then ask before merging. Row 5 of the stopping list puts the merge itself with the user, so green
checks are the precondition for the question rather than the answer to it: report what CI said and
what runtime verification found, and once that is approved, run `make ci-verdict PR=<n>` from a checkout of the pull
request's base, because the command runs the code of the checkout. Merge with
`gh pr merge <n> --merge --match-head-commit <head>` only when it passes and prints the head you reported.

## Step 9 — Close out

Post the handover comment on every issue the run resolved, then read its state instead of
predicting it. Close an issue still open only when manual closure is within the approved handover:

```bash
gh issue comment <n> --body-file <handover>
gh issue view <n> --json state --jq .state
# When the issue is open and manual closure is authorized:
gh issue close <n>
```

The handover comment covers what was decided, what surprised you relative to the plan, and what was
deliberately left undone.

Route findings that fall outside the change to the tracker per the issue mode. Under `search`, prefer
a follow-up comment on an existing issue over a new one — the issue count is itself a cost, and a
duplicate buries the original.

**Verify a finding against the running system before filing it.** A finding derived purely from
reading code can be wrong in a way static review cannot catch — most often because a layer outside
the one being read (middleware, DI wiring, the database) already handles the case. Step 8's runtime
stage is usually enough to check.

Finally, record in a PR comment any call not already visible in a commit message or the PR
description. **Read the run record and the planning-stage sidecar, and work down both**; every
trip-wire recorded rather than halted on lands here, and these files are the only place they all
survive.

### Temporary databases and files this run created

When you create a temporary schema, database or directory for a comparison or a check, write its exact
name and the command that created it, without any credential, in the run record at that moment. At the
end of the run, delete an item only when all of these hold:

- The run record says that this run created it. A matching name or prefix is not proof.
- Nothing uses it any more.
- The command names that one item. No wildcard, no prune, no force.

Never delete the databases of a slot, the shared infrastructure and its volumes, anything in another
worktree or in the user's checkout, or anything that existed before this run. When you are not sure,
leave it and list it in the handover.

This section grants no permission. A command that is denied or waits for a confirmation stays so: do not
look for another way to do it, and list what remains. The record stops counting when the run ends; a
later run asks before it deletes anything left behind.

## Delegating without double-asking

Sub-skills ask their own questions. Since this skill already settled them with the user, pass the
answers as a payload so the sub-skill skips its own gate.

| Sub-skill | Pass through | Suppresses |
| --- | --- | --- |
| `commit` | The grouping you already presented | Its grouping-approval question |
| `submit-pr` | That a review already ran; the push decision | Its Phase 0 review prompt and push confirmation |
| `impl-review` | Scope, reviewer model | Its Step 0 |
| `test-review` | Scope, reviewer model | Its scope question |
| `settle-comments` (Step 4) | Scope **and apply mode** | Its scope and apply-mode questions |

**Pass every item listed in a sub-skill's row; none of them is optional.**

Before dispatching `settle-comments`, check the scope against this change's touched declarations and
the apply mode against the value approved with the plan:

- A missing scope is reconstructed from this change's touched declarations.
- A missing apply mode is recovered from the verified plan or run record for this task — never
  guessed, and never taken from another task's record.
- A delegated call that returns a missing-input warning gets its payload rebuilt before it is retried.
- If the approval cannot be verified, follow Step 2's resume check and leave the comment pass pending.

Asking the user the same thing twice trains them to approve without reading, which defeats the
decision points this skill exists to create.

## Do / Do NOT

- ✅ Secure the worktree and slot before touching code.
- ✅ On resume, verify the scope header against the assigned worktree, issue and PR before using a
      run record or handoff; then inspect the worktree and report what you found — path, `vendor/`, slot.
- ✅ Verify the issue's claims against the actual base, and put the discrepancies in the kickoff comment.
- ✅ Get the plan approved before implementing, and keep it as a file so Step 5 can diff against it.
- ✅ Put the plan through a model that is not the implementer's, and present that review's findings
      beside the plan rather than folded into it.
- ✅ Treat the five trip-wires as mechanical triggers, not as things to notice.
- ✅ Stop only at the five listed places — stopping means ending the turn, not only asking;
      append every other call to the run record as it happens.
- ✅ At a seam, write the record and recommend compacting — asking at the PR seam, announcing at the
  Step 5 one, and announcing at both when the user has delegated and left.
- ✅ Pass every sub-skill its settled answers, apply mode included.
- ✅ Say explicitly which gates ran and which did not.
- ✅ Read the traces, not just the status code.
- ✅ Verify a finding at runtime before filing an issue for it.
- ❌ Merge a change to implementation code that has never been exercised over HTTP.
- ❌ Present green CI as runtime verification.
- ❌ Auto-apply a fix that changes the design, in any mode.
- ❌ Ask for approval at a phase boundary, or treat a subagent's completion as one.
- ❌ End a turn on a progress report. Write the report and continue in the same turn.
- ❌ Let the framing stage return a plan, a recommendation, or a direction instead of questions.
- ❌ Pick which review skills run, or run one on the assumption another chains it.
- ❌ File an issue without checking for an existing one, unless issue mode says to.
- ❌ Release the DB slot, or ask about releasing it, unprompted.
- ❌ Acquire a slot or reinitialize a database merely because a session resumed.
- ❌ Poll CI in a foreground sleep loop.
- ❌ Carry the run's decisions in context alone, or build Step 9's comment by recalling them.
- ❌ Pick a run record or handoff by recency, or act on one whose scope header does not match the
      assigned task.
- ❌ Treat a seam as a stopping point, or wait at one.

## Checklist

- [ ] Four modes confirmed in Step 0's two calls, with plan mode's cost stated when it was asked.
- [ ] Kickoff comment posted, including issue-vs-base discrepancies.
- [ ] Environment secured on the right half of Step 2: a new worktree created from a freshly fetched
      base with a slot leased and `go mod vendor` run — or an existing one observed and reported,
      with no slot acquired and no database reinitialized just because the session resumed, and the
      run record's scope header written — or, on resume, verified before the record was used.
- [ ] Plan built through the stages plan mode selected, every 3a question answered when 3a ran, all
      four sections present, seen by a model that is not the implementer's, and approved before
      implementation.
- [ ] Trip-wires handled per their row's default and the flow mode; nothing silently absorbed, every
      call appended to the run record when it happened.
- [ ] Both seams taken: record written, compaction recommended, and the PR seam asked unless the run
      was unattended under standing delegation.
- [ ] No stop outside the five listed places, and no turn ended at a phase boundary or on a
      progress report.
- [ ] Plan reconciled against the actual diff.
- [ ] Local gates run, or their delegation to CI stated in the PR.
- [ ] The comment pass run unconditionally at the end of Step 4. The two review skills each estimated
      and put to the user; the approved ones run with their
      answers passed through. Auto-application confined to machine-checkable fixes.
- [ ] Decision points presented together.
- [ ] Originating issue URLs, acceptance conditions and completion evidence passed to `submit-pr`.
      Development links verified before merge, or recorded with both URLs and their pending reasons.
- [ ] PR opened, then runtime verification (curl + traces) completed — or its absence stated together
      with which of the two options was taken — before merging.
- [ ] Handover comment posted on every resolved issue, and those still open closed within the approved handover; unrelated findings routed per issue mode, each
      verified before filing; remaining judgment calls recorded in a PR comment.
