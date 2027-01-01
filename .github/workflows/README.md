# GitHub Actions Workflows

This directory contains GitHub Actions workflow definitions for CI/CD. Workflows are grouped by purpose: pull-request gates (lint / test / security scans), push-triggered deployments, and documentation regeneration on release branches.

## Trigger Strategy

| Group | When it runs | What it does |
| --- | --- | --- |
| CI Checks | each workflow declares its PR trigger | CI Gate waits for the checks the declaration requires, and for any other that started |
| Security | per-tool matrix (see below) | Surface vulnerabilities in code, dependencies, images, workflow definitions, and committed secrets |
| Deployment | push to `production` / `staging` / `develop` | Build artifacts, run migration, deploy app or docs portal |
| Documentation | push to `release/*` | Regenerate OpenAPI docs and open an auto-sync PR |
| Assistant | `@claude` mentioned on a pull request | Answer or investigate on demand, restricted to accounts with write access |

The `gen-*-artifacts-check` workflows protect the invariant "the committed generated output is reproducible from the generator". That invariant breaks in two directions — the generator inputs change without the output being regenerated, and the output is edited directly — so each workflow's `pull_request.paths` must list **both the inputs and the generated output**. Watching only the inputs makes the check structurally blind to a PR that touches the output alone, which lets the broken artifact reach the base branch and turns the next unrelated PR red instead.

A file that no generator writes any more breaks the invariant too, and regenerating over it leaves no difference. `gen-go-artifacts-check.yaml` and `gen-db-artifacts-check.yaml` therefore delete the generated Go files before they generate, so such a file shows up as a deletion. A generator must therefore not read a Go file that another generator writes. The local `make gen-go-code` does not delete anything.

The list of differences alone decides the verdict. `scripts/workflow/gen-diff-report` then names the likely cause from what the PR changed since its branch was cut, and writes the comment. The same text goes to the job summary, so a manual run shows it too. If it fails, the verdict stays the same, and the comment says that no result was produced.

Because these workflows pin their generators through `mise.toml`, that file is an input to most of them. A `paths` filter matches whole files, so a bump to any unrelated tool in that shared lockfile also triggers them — including the Postgres-backed `gen-db` job. That over-triggering is accepted deliberately: a generator version bump is exactly the change that should be re-verified, and splitting `mise.toml` to narrow the trigger would cost more than the occasional extra run.

| Check or run | What can be skipped | Evidence |
| --- | --- | --- |
| Markdown format | The format step on a PR with no changes to Markdown or its tooling | `scripts/lint/markdown-format-needed` compares the checked-out PR merge commit to its first parent after checking the second parent against the event's head. When the comparison is unavailable, the shared job runs format as well as references. |
| Document references | An obsolete execution for the same PR | References can break when any cited file moves or is deleted, so the latest PR run always checks them. Format shares its runner and setup when needed. |
| Deploy Docs and Pinned Dependency Updates | An obsolete PR preview or PR test run | Each cancels only runs in the PR's concurrency group. Production Pages deployments and scheduled or manually dispatched dependency updates keep their run policy. |

PR path filters include the shared `setup-mise` action and both mise configuration files when
the check installs tools through that action. The generated artifact checks also watch the root
makefile. The dependency and Pages checks include their directly used composite actions and build
inputs. The declarations cover changes to the mechanism that runs each check as well as changes
to the source it checks.

Compare capacity using the GitHub run and job records for each PR head. Count runs, count jobs
that actually started (excluding skipped jobs), and sum the time between job start and completion.
The baseline at `992cf5643` was 16 runs, 23 jobs and 3,931 job-seconds. Markdown format and
references accounted for two jobs and 141 job-seconds. The combined job uses one slot when both
checks are needed, with the savings measured after CI runs on a comparable change.

Any future reuse of a successful run needs to prove that the verified Git tree and the tree
being accepted are equivalent for that check, including its workflow, toolchain and inputs.
Use the GitHub Actions run's event, identity, head and conclusion as provenance. Cache entries
and commit statuses alone are insufficient. Keep execution as the fallback whenever the proof is
incomplete. Historical runs without active jobs can stay as operational records and do not belong
in the runner usage total.

## Pull Request Triggers

[`.github/settings/checks.json`](../settings/checks.json) declares when each check starts on a pull request. `make pr-checks-apply` writes a declaration into the `on.pull_request` block of the workflow it names, and `make pr-checks-check` fails when the two differ. It also writes the `run-name` that CI Gate reads to tell which pull request started a run. Edit the declaration, not the generated parts. The `push` filters stay in the workflow.

Every workflow with a `pull_request` trigger has one entry in `checks`, except `ci-gate.yaml`, which [waits for the others](#required-checks-report-on-every-pull-request).

| Key | Meaning |
| --- | --- |
| `name` | The name in the CI Gate summary. Required, and unique |
| `workflow` | The file name of the workflow. Required, and unique |
| `paths` | Start when a changed file matches. The syntax is that of GitHub's `paths` filter, without `!` |
| `pathsReason` | Why the check may be skipped when no changed file matches `paths`. Optional, written for the heavy checks that a wider list would start more often. It needs `paths` |
| `absentPaths` | The entries of `paths` that do not exist in the repository, each with the reason |
| `branches` | Start only for these base branches. Can be combined with `paths` |
| `always` | Start on every pull request. The value is the reason, and it excludes `paths` and `branches` |
| `skippableJobs` | The jobs that a pull request can skip, each with the reason. The only accepted reason is a credential the project may not have configured |
| `removable` | One pull request may delete the workflow. The value is the reason. It has an effect only once it is on the base branch |
| `skipUnfilteredRun` | Leave the check out of the [unfiltered run before a promotion](#unfiltered-run-before-a-promotion). The value is the reason |

To add a check, write the workflow with an empty `pull_request:` key, add its entry, and run `make pr-checks-apply`. To remove one, delete the workflow and its entry together. CI Gate rejects that pull request unless the base already marks the check `removable`, so removing or renaming any other check takes two: the first adds `removable`, the second deletes the workflow. A promotion, from `release/*` or `hotfix/*` into `develop`, `staging` or `production`, gets a warning instead of a rejection. The checks a new project is expected to remove during setup carry the mark from the start.

`make pr-checks-check` also rejects:

- a `paths` list that does not match the workflow's own file, or that misses the mise configuration when the workflow, or one it calls, uses `setup-mise`
- an entry of `paths` that does not exist, unless `absentPaths` gives the reason. A path without a wildcard must name a file, and a pattern must start in an existing directory
- a job that a pull request can skip, unless `skippableJobs` gives the reason. A job is also skipped when one it waits for through `needs` is, and the jobs of a called workflow are checked too, under the name of the job that calls it
- a job that runs only on other events, unless it waits for another job, as a notification does. No reason excuses it
- a call to a workflow in another repository, whose jobs the check cannot read. No reason excuses it
- a job with `continue-on-error`, because its failure leaves the run successful.
- a `jobs` block in a form the check cannot read, such as an `if:` over several lines
- an `on` block in a form the check cannot read, such as `? pull_request` or a quoted event name
- any other key under `pull_request`, such as `types` or `paths-ignore`
- a workflow whose `concurrency` does not cancel the superseded run of the same pull request. `group` must contain `${{ github.ref }}` or `${{ format('…{0}…', github.ref) }}`. The latter may follow `github.event_name == 'push' && '…' ||`
- a workflow without `workflow_dispatch`, unless its entry has `skipUnfilteredRun`
- an unknown or repeated key, an empty list, and an empty reason
- an entry of `absentPaths` that is not in `paths`, and an entry of `skippableJobs` that a pull request cannot skip

CI Gate runs the same check before it waits, because renaming a file can break a declaration without starting any check that reads it. A typing mistake after the directory part of a pattern is not found. A pattern that starts with a wildcard, such as `**.go`, has no directory to check. The conditions of single steps are not read either. An `absentPaths` reason stays valid after the path appears, because generated files exist on some machines only.

When a check runs through an entry file and keeps its logic elsewhere, such as `scripts/lib/`, list both in `paths`. A change to the logic would not start the check otherwise.

CI Gate runs the code of the pull request merged into its base, and reads the declarations of both sides with it. How a change to the format reaches the base depends on its direction:

- **Adding an optional key** takes one pull request. Its reader accepts the base declaration, which lacks the key.
- **Removing a key, requiring one, or tightening a rule** fails when the base declaration does not satisfy the new reader. Change the declaration first, and the reader in a second pull request. To remove a required key, the first one also changes the reader to accept a declaration without it. To require a new key, the first one adds it as optional and fills it in everywhere. The base of a promotion can be a whole release behind, so change the reader only after the declaration has reached `develop`, `staging` and `production`.

Do not make the reader ignore unknown keys to avoid the second pull request. A misspelled key would then pass.

A new job that takes a credential for a pull request goes in a workflow triggered only by `workflow_call`, with one caller. `pinned-dependency-updates.yaml` also starts on pull requests, but the `if:` of its `prepare` and `publish` jobs excludes them.

## Result Comments

A pull request here runs some thirty checks and nearly every one of them can comment. A comment per passing check states what no one asked and buries the one comment that has something to say, so a result comment is **created only when the check has something to report**. The `status` input on `upsert-pr-comment` carries that verdict: the literal `success` is the only value that suppresses a comment, and every other value — including the empty string a cut-off job leaves behind — posts one.

Silence is not how a fix gets reported. `success` suppresses *creating* a comment, never updating one, so a check that failed on an earlier push overwrites its own red comment with the green result, in place. The pull request never keeps a failure that no longer holds, and the reader learns it was resolved where the failure was reported rather than by noticing an absence. Deleting the comment instead would leave the fix unrecorded and, on a re-failure, drop the comment at the bottom of a thread that has moved past it.

**One comment is removed rather than overwritten: a cut-off notice.** It records no verdict — only that a run ended without reaching one — so a later `success` answers the question it left open instead of superseding a finding, and deleting it loses nothing. Overwriting would put a permanent green comment on the pull request in exchange for a cancellation, and cancellations are routine: `cancel-in-progress` kills the previous run on every quick second push, and a job cut off while piping its output leaves a half-written body, so the notice gets created and then frozen green. The cancellation stays in the run history either way. Recognition is by the `CUT OFF (no result produced)` heading — a job cut off mid-write has a body and so never reaches the action's own notice text, which leaves the heading every caller passes as the only common signal, and `make actions-cutoff-lint` is what keeps it mandatory. A refused delete falls back to the overwrite, so a green run never leaves a cut-off notice standing.

**The verdict is derived positively — only an explicit clean signal is quiet.** Where a step already publishes a `status` output, the caller passes it through; where the clean state is a count or a flag, the caller tests for that exact value (`steps.<id>.outputs.count == '0' && 'success' || 'findings'`) rather than testing for the finding. The difference shows up when the producing step never ran: the output is empty, which is not the clean value, so the check reports instead of going quiet. Reversing the test would make every unfinished run look like a pass. `✅` in a title and `success` here mean the same thing by construction — the scanners that mark a non-blocking finding `✅` (`osv-scan`) are quiet on it, and the ones that mark it `⚠️` (`sast`) are not.

Three callers pass a constant `report`, all in `image-scan.yaml`: an SBOM inventory and the two Trivy tables are not verdicts, so none of them has a state that means "nothing to say", and that job only runs for a pull request into a deploy branch, where the contents of the image are what is under review.

A comment can outlive the run that wrote it. A `paths` filter means a later push may not run the workflow at all, leaving a red comment standing on a head it never examined; the Commit / UpdatedAt footer every comment carries is what distinguishes it from a current one, and the check run is what carries the authoritative status.

### Check what still needs attention on a pull request

Pull request conversation comments and inline review threads are separate sources. Collect both,
and record the pull request's head SHA so the check results and review evidence refer to the same
revision.

1. Read the conversation and current checks with `gh pr view <number> --json headRefOid,comments`
   and `gh pr checks <number>`. For a workflow result in the conversation, match the workflow and
   the reported commit to the check for the current head. Record unrun or pending checks as such.
2. Fetch `reviewThreads` independently. Replace the repository and pull request number in this
   read-only query.

   ```sh
   sh .codex/scripts/gh-read.sh graphql-query 'query ReviewThreads {
     repository(owner: "OWNER", name: "REPO") {
       pullRequest(number: 123) {
         headRefOid
         reviewThreads(first: 100) {
           pageInfo { hasNextPage endCursor }
           nodes {
             path
             isResolved
             isOutdated
             comments(first: 1) { nodes { url } }
           }
         }
       }
     }
   }'
   ```

   While `hasNextPage` is true, use the returned `endCursor` as `after: "CURSOR"` on
   `reviewThreads` and collect the next page. The first comment URL identifies the thread.
   Read its replies and the latest diff before deciding what remains. If any page is unavailable,
   report the thread list as incomplete. Collect again if the head changes while gathering evidence.
3. Report resolved threads, threads that still need a change, and threads waiting for confirmation
   or a decision. An outdated thread remains unresolved while `isResolved` is false. Give each
   outstanding thread's URL and reason. Report current CI failures or pending checks alongside the
   thread summary as check results.

## Job Cut-off

A job can stop without reaching a verdict — a timeout, a cancellation, a runner fault. What a reader sees on the pull request in that case is not a property of the tool that was running; it follows from how the job and its comment step are declared, and every default here is the wrong one. `make actions-cutoff-lint` enforces the rules below, because keeping every comment step and every job in this directory correct by eye is not something a review can be asked to do.

**Every step that calls `upsert-pr-comment` must be reachable after a cancellation.** Actions prepends an implicit `success() &&` to any custom `if:` that contains no status-check function, so a cut-off job skips the comment step and the pull request keeps no trace at all — while the `Fail if …` step, which usually does carry `always()`, still turns the check red. Red with no readable reason is worse than either half alone. The condition therefore needs `always()` or `cancelled()`; `failure()` does **not** qualify, because it is false for a cancelled job. Every caller now uses the plain `always() && github.event_name == 'pull_request'`: whether a comment is warranted is decided by `status` inside the action, not by skipping the step, because a step that never runs cannot correct a comment an earlier push left behind.

**A missing body file is reported as a cut-off, not as a step failure.** A job cut off early never runs the step that writes the file, so absence is the normal shape of exactly the case the comment has to survive; `upsert-pr-comment` posts a cut-off notice and replaces the caller's heading, since no title the caller set can still describe a body that says the job never ran. The notice names no cause — a body can also be missing because an earlier step failed outright, and only the run log tells those apart. The cost is that a miswired `body-file` path surfaces as a cut-off notice on a green run rather than as a failure — loud enough to catch, which silence on a cut-off is not. Under `cancel-in-progress`, a superseded run may post that notice moments before the new run overwrites the same marker; that is the mechanism working, not a defect to fix.

**Absence is only half the test, so every caller passes a cut-off heading too.** Most inspection steps pipe their output straight into the body file with `tee` and set their `title` output only afterwards, from the exit code. Cut off mid-inspection, such a job leaves a *partially written* file behind — the action sees a body and cannot tell it from a finished one, while the title never got set. The caller therefore carries the other half of the signal as `${{ steps.<id>.outputs.title || '## ⚠️ <check>: CUT OFF (no result produced)' }}`: the fallback fires exactly when the producing step did not reach its own conclusion, and the partial log stays visible underneath it. The heading has to start with `##` and a space and hold `CUT OFF (no result produced)` in full, because that is what the action recognizes when a later success deletes the notice. Where the heading is a literal rather than a step output (`image-scan.yaml`, `sync-versions-check.yaml`), the same signal is expressed as a condition on that step's `outcome` / output. Note the GitHub-expression trap when writing one: `cond && '' || X` always yields `X`, because an empty string is falsy — the heading has to sit in the truthy branch.

**Every job sets `timeout-minutes`.** Without it a job runs to GitHub's 360-minute default, so one hang holds a runner for six hours. The value is the job's measured maximum × 3, rounded up to the next 5 minutes, with a floor of 10 to absorb setup variance on a contended runner; a job with no recent completed run gets 15. Only the values that depart from that formula are listed here — every other job's value is what the formula gives, and can be re-derived from it rather than looked up.

| Job | Minutes | Why not the formula |
| --- | --- | --- |
| `auto-generate-docs.yaml` `generate-docs` | 25 | measured ~7m |
| `go-test.yaml` `go-test` | 20 | measured ~5m |
| `go-test-cache-warm.yaml` `go-test-cache-warm` | 30 | set at creation, before a run existed to measure; the first run compiles everything from an empty cache |
| `image-scan.yaml` `build`, `deploy-app.yaml` `build` | 15 | image build with a cold layer cache varies well beyond its measured run |
| `deploy-app.yaml` `deploy` | 30 | a placeholder today; a real deployment wired in downstream must not meet a 10-minute cap |
| `fuzz.yaml`, `scorecard.yaml`, `notify.yaml`, `osv-release-gate.yaml`, `checkov.yaml`, `closed-loop-weekly.yaml`, `scan-issue-report.yaml` | 15 | no recent completed run to measure |
| `zap-api-scan.yaml` `dast` | 30 | no completed run to measure, and the job builds and boots the application before a scan whose length is set by the size of the OpenAPI definition |
| `code-ql.yaml` `codeql` | 30 | the limit covers whichever matrix leg is slowest, and no leg but `go` has a completed run to measure; `security-extended` is also a larger suite than the one the previous value was measured against |
| `secret-scan.yaml` | 30 | just above the sum of its step limits. gitleaks keeps 15: a full-history walk started by hand took 38 seconds, and the history only grows; the steps before it have limits of their own, so a stuck Trivy leaves gitleaks its time. A step that runs out of time still leaves the other scan's result and the verdict; the whole job running out does not |
| `trivy-fs.yaml` | 30 | above the sum of its step limits, so that one scan running out of time leaves room for the other |
| `workflow-ssot-check.yaml` | 25 | its step limits add up to 18 minutes, so one check running out of time leaves room for the others; the rest covers the runner hardening, which has no limit of its own, and the cleanup |
| `md-lint.yaml` `md-lint` | 25 | its step limits add up to 22 minutes, so commitlint running out of time leaves room for the document checks; the rest is as above |
| `trufflehog.yaml` | 15 | measured on pull requests only, where it scans a diff; the weekly run walks the full history and has never completed one to measure |
| `bearer.yaml` `bearer` | 20 | no completed run to measure, and the scan builds a data-flow model of the whole first-party tree before it reports anything |
| `sonarqube.yaml` `sonarqube` | 15 | vendor-side analysis can queue for up to 10 minutes; test and coverage gates run in their owning workflows |
| `gen-go-artifacts-check.yaml` | 15 | predates the formula; left as it is, since lowering a working limit only adds risk |
| `entrypoint-boot-check.yaml` `entrypoint-boot-check` | 25 | must outlast the sum of its checks' own limits (20 minutes) plus the setup, or one hang would cut off the checks after it |
| `claude.yaml`, `go-lint.yaml`, `sample-removal-check.yaml` | 30 | as above; `go-lint` additionally runs golangci-lint with its own timeout disabled, so this is that job's only cutoff |
| `graphify-extract.yaml` `graphify-extract` | 60 | runs an assistant over however many documents changed, and carries no `--max-turns` for the reason given below, so this is the job's only bound |
| `setup-scripts-check.yaml`, `doc-language-removal-check.yaml` | 20 | set at creation, before a run existed to measure; each performs a removal end to end and then re-verifies the resulting repository |
| `eslint.yaml` `eslint` | 15 | as above; measured well under it since, and left rather than lowered |
| `scripts-check.yaml` `scripts-check` | 15 | the Go tool tests joined the job, and their first build runs with an empty cache |

A job that starts tripping its limit has outgrown its measurement: re-measure and re-apply the formula rather than nudging the number. Jobs that call a reusable workflow cannot carry `timeout-minutes` at all — the key is invalid there — so the check skips them, and the limit lives in the called workflow's own job.

All three rules live in one check rather than three, because they are not three policies: a job with no limit is what produces a cut-off, and the two comment rules are what make one readable. Fixing any of them alone leaves the pull request no better off, so there is no case for running one without the others.

## Workflow List

### CI Checks (Pull Request)

|Workflow|File|Description|
|---|---|---|
|Go Lint|`go-lint.yaml`|Run golangci-lint on Go code, and check that the generated DAO is used only in the allowed forms|
|Go Test|`go-test.yaml`|Run Go tests with coverage reporting. The `scripts/` tool tests run in Scripts Check|
|Module Tidy Check|`tidy-check.yaml`|Verify go.mod / go.sum are tidied|
|SQL Lint|`sql-lint.yaml`|Run sqlfluff on migration / seed SQL files|
|Actions Lint|`actions-lint.yaml`|Run actionlint on workflow definitions, shellcheck the `run:` scripts of composite actions, and run the bundled workflow checks for PR comments, job cut-off behavior, the setup-mise pin, and the declared pull request triggers (see [Pull Request Triggers](#pull-request-triggers))|
|Migration Check|`migration-check.yaml`|Validate migration files (duplicates, gaps, up/down pairing)|
|Sync Versions Check|`sync-versions-check.yaml`|Verify mise.toml versions are propagated to go.mod / Dockerfiles / READMEs|
|Generated Go Artifacts Check|`gen-go-artifacts-check.yaml`|Verify generated Go code matches committed artifacts|
|Generated Database Artifacts Check|`gen-db-artifacts-check.yaml`|Verify that the generated DAO, the schema dump and the DB schema page match the committed artifacts|
|Generated OpenAPI Artifacts Check|`gen-oapi-artifacts-check.yaml`|Verify OpenAPI bundle and docs match committed artifacts|
|Scripts Check|`scripts-check.yaml`|Type-check the repository's TypeScript helper scripts (`scripts/**/*.ts`), run their unit tests, generate the static documentation index, then run the Go tools' unit tests and their coverage gate. It also runs the two timezone tests that read every workflow, because Go Test does not start when only other workflows change|
|OpenAPI Lint|`oapi-lint.yaml`|Two checks in one job, each with its own verdict: `redocly lint` over the OpenAPI definition, and the frontend generator contract check — a consumer's generator (orval) must be able to turn the SSE contract components into types, which neither redocly nor Spectral can answer because both judge the spec as a document (see the `openapi-client-check/` row in [`scripts/codegen/README.md`](../../scripts/codegen/README.md)).|
|Entrypoint Boot Check|`entrypoint-boot-check.yaml`|Boot the server, the job, the worker, and the outbox relay on each channel in one job, and run the `cmd` unit tests and the `make worker` argument check. A failed check does not stop the next one; the job summary lists the result of each|
|Dockerfile Lint|`docker-lint.yaml`|Run hadolint on Dockerfiles (via go_tool_runner)|
|Markdown and Document References|`doc-references.yaml`, `md-lint.yaml`|Run reference and skill checks on every PR. On Markdown or formatting-tool changes, use the same job for markdownlint and Mermaid validation. The job also runs commitlint over the commits the PR adds to the base branch, because a message can skip the `commit-msg` hook. Its summary lists the result of each check.|
|Removal Marker Baseline|`doc-references.yaml`, `md-lint.yaml`|Compare the removal markers in the repository, outside the directories that `scripts/setup/lib/markerbaseline` excludes, with `scripts/lint/marker-baseline/baseline.json` on every PR, in a step of the job above. A difference is reported in the log of that step, not in a PR comment<!-- boilerplate-only:line -->|
|Pin Images Check|`pin-images-check.yaml`|Verify Docker base images are pinned to a digest per the lockfile (supply-chain hardening)|
|Workflow SSOT Check|`workflow-ssot-check.yaml`|Three checks in one job, each with its own verdict: every external action is pinned to the SHA in the lockfile, every job's bullfrog step matches the SSOT (see [Runner Hardening](#runner-hardening)), and `make pin-images-check` passes (its scope is in [`.makefiles/README.md`](../../.makefiles/README.md)). The last one is what Pin Images Check runs, repeated here because that workflow does not start when only another workflow or a composite action changes. The job summary lists every result, and `no result` for a check that did not finish|
|Graphify Check|`graphify-check.yaml`|Reject Git-tracked files under the Graphify output directory|
|Setup Scripts Check|`setup-scripts-check.yaml`|Run the documented localization sequence for real, then verify the result: a dry run writes nothing, a second run changes nothing, the tools and their `make` targets self-destruct together, the modules the sample remover still needs survive, and the sample remover runs after the identity removal<!-- boilerplate-only:line -->|
|Sample Removal Check|`sample-removal-check.yaml`|Localize the template, remove the sample API from the same checkout, and regenerate from the reduced spec. Verify that the result builds, lints, tests, migrates, has no dangling references, and serves `GET /ready`. On an already localized project the localization step is removed, while the sample removal check remains.<!-- sample-api:line -->|
|Licensed Scanners Removal Check|`licensed-scanners-removal-check.yaml`|Remove the licence-conditional scanners and verify `make pin-actions-check` / `make egress-check` / `make pr-checks-check` / Markdown lint stay green afterwards — each of those fails on an entry no workflow references, so a missed one surfaces only in the repository that ran the removal|
|Doc Language Removal Check|`doc-language-removal-check.yaml`|Fold the documentation to one language and verify the resulting repository is green, including that the canonical front matter survived the `ja` path — lose it and no skill loads at all, while every file is still present, so nothing else would report it<!-- lang-choice:line -->|

<!-- boilerplate-only:begin -->
The setup and removal checks at the end of that table stand apart from the rest: they exercise the
one-shot tooling a repository created from this template runs, and none of them protects this
repository. The code they cover runs once, in someone else's checkout, and a failure there turns
nothing red here — running them here is what puts that failure in front of someone who can still fix
it. They start when a pull request changes the setup tooling, the check itself, the mise setup, or a
release note, so a promotion that carries a new release note runs all four. A promotion that changes
none of these does not start them. Before every promotion, follow
[Unfiltered Run Before a Promotion](#unfiltered-run-before-a-promotion), which includes them. To
check a fix, start the workflow by hand on that branch. Each performs the removal for real and then
re-verifies the resulting repository, because what breaks is the checks written against the
artefacts the removal took away. Each also goes with the tooling it exercises, so a created
repository loses them one at a time as it takes the corresponding decision.
<!-- boilerplate-only:end -->

### Security

|Workflow|File|Description|
|---|---|---|
|CodeQL Scan|`code-ql.yaml`|CodeQL analysis on the `security-extended` suite, one matrix leg per language: `go`, `javascript-typescript` (scripts) and `actions` (the workflow definitions themselves)|
|Dependency Scan|`trivy-fs.yaml`|Two report-only scans in one job, each with its own verdict: the Trivy filesystem scan for library vulnerabilities (developer-facing), and the inventory of dependency licences|
|Release Dependency Scan|`trivy-release-gate.yaml`|Trivy filesystem scan on PRs into develop/staging/production|
|Grype Scan|`grype.yaml`|Anchore Grype filesystem scan of the same dependency manifests Trivy reads, against a different vulnerability database and a different matcher|
|Image Scan|`image-scan.yaml`|Build image, generate the SBOM in both SPDX-JSON and CycloneDX-JSON, run Trivy scan, check the built image against Dockle's practice rules, and re-check the CycloneDX SBOM with `trivy sbom`|
|Vulnerability Scan|`vulnerability-check.yaml`|govulncheck for actionable Go vulnerabilities|
|OSV Scan|`osv-scanner.yaml`|OSV database scan across the Go module graph and the npm lockfiles|
|Release OSV Scan|`osv-release-gate.yaml`|OSV scan on PRs into develop/staging/production, failing on HIGH or above|
|Secret Scan|`secret-scan.yaml`|Two independent scans of the working tree for committed secrets: gitleaks (wide regex / entropy net) and Trivy (curated rules, far fewer false positives), in one job, each with its own verdict|
|Secret Scan (TruffleHog)|`trufflehog.yaml`|TruffleHog scan for *verified* secrets — credentials that are actually live|
|Actions Static Analysis|`zizmor.yaml`|zizmor audit of the workflow / composite-action definitions themselves|
|Dependency Review|`dependency-review.yaml`|Block a PR that introduces a newly vulnerable dependency|
|OpenSSF Scorecard|`scorecard.yaml`|Score the repository's security posture and publish the result|
|Go Cooldown|`go-cooldown.yaml`|Gate a PR that adds or upgrades a direct Go module published inside the cooldown window|
|Tool Cooldown|`tool-cooldown.yaml`|Gate a PR that pins a CLI tool version — declared in `mise.toml` or `python/*.in` — published inside the cooldown window|
|Tool Version Report|`tool-outdated-report.yaml`|Survey upstream weekly and keep one issue open listing the pins a newer version has already cleared the window for (report-only)|
|Pinned Dependency Updates|`pinned-dependency-updates.yaml`|Report Action and Docker candidates weekly. Manual dispatch can verify an approved batch and open one PR. See [setup](../../scripts/toolchain/pinned-updates/README.md).|
|Pnpm Cooldown|`pnpm-cooldown.yaml`|Fail a `minimumReleaseAgeExclude` entry whose deadline has passed, reaches beyond three months, or no longer matches the lockfile|
|Config Scan|`trivy-config.yaml`|Trivy misconfiguration scan of the Dockerfiles, gating at HIGH|
|Checkov Scan|`checkov.yaml`|Checkov policy scan of the workflow definitions and the Dockerfiles, against a rule set neither zizmor nor Trivy ships (report-only)|
|SAST|`opengrep.yaml`|Opengrep (Semgrep-compatible) scan of first-party Go and TypeScript source with taint tracking|
|DevSkim Scan|`devskim.yaml`|DevSkim regex scan over every file in the tree, whatever its language|
|Bearer Scan|`bearer.yaml`|Bearer data-flow scan for sensitive values reaching a sink (report-only; Elastic License 2.0, see [Bearer's licence and removal](#bearers-licence-and-removal))|
|ESLint Scan|`eslint.yaml`|ESLint with `eslint-plugin-security` over `scripts/` (report-only)|
|SonarQube Cloud Scan|`sonarqube.yaml`|SonarQube Cloud analysis of first-party source, read back over the Web API and converted to SARIF (**gates on Sonar's quality gate**, issue list report-only; needs `SONAR_TOKEN`, see [Removing the credential-bearing scanners](#removing-the-credential-bearing-scanners))|
|Lockfile Integrity|`lockfile-integrity.yaml`|Verify every npm `resolved` URL points at the official registry over HTTPS|
|OpenAPI Security|`openapi-security.yaml`|Spectral with the OWASP API Security ruleset over the OpenAPI definition|
|Fuzz|`fuzz.yaml`|Go native fuzzing over the parsers that accept external text|
|DAST|`zap-api-scan.yaml`|OWASP ZAP API scan, driven by the OpenAPI definition, against the application booted inside the runner (report-only sample; see [DAST](#dast))|
|Capability Diff|`capability-diff.yaml`|capslock report of capability changes in the Go dependency graph (report-only)|
|Agent Config Scan|`trustabl.yaml`|trustabl scan of the AI-agent configuration — subagent and skill declarations under `.claude/`, and MCP server declarations (report-only; see [Agent Config Scan](#agent-config-scan))|
|Notify|`notify.yaml`|Reusable `workflow_call` target that pushes a scheduled failure, or a finding from a non-blocking scanner, to a human|
|Scan Issue Report|`scan-issue-report.yaml`|Collect a completed scanner's report into one `Code Scan Report: <tool>` issue per tool, and close that issue when the count reaches zero — the standing record a scheduled run has, where a pull request has its comment (see [Notification triggers](#notification-triggers) and [Scan reports](#scan-reports))|

Every scanner writes SARIF to GitHub code scanning where it can, and reports a finding on the PR through the shared `upsert-pr-comment` action (see [Result Comments](#result-comments) for when a comment is written at all).

#### Security Trigger Matrix

Each tool runs where its findings can actually change: a PR surfaces the risk the change itself introduces, a push to a protected branch keeps a code-scanning baseline for branch protection to judge, and a weekly schedule only exists for tools whose result can change while the code stands still (newly disclosed CVEs, new queries).

| Tool | Pull request | Push to protected branch | Schedule |
| --- | --- | --- | --- |
| gitleaks | all PRs | — | weekly, full history |
| Trivy secret | all PRs, working tree | — | weekly |
| TruffleHog | all PRs, diff only | — | weekly, full history |
| zizmor | when Actions files change | `develop` / `staging` / `production` / `release/*` | weekly (online audits) |
| Dependency Review | dependency-change PRs | — | — |
| govulncheck | Go / dependency-change PRs | same as above | weekly |
| Trivy FS | Go / dependency-change PRs | same as above | weekly |
| OSV-Scanner | dependency-change PRs | same as above | weekly |
| CodeQL | Go / TypeScript / Actions-definition-change PRs | same as above | weekly |
| OpenSSF Scorecard | — | default branch only | weekly |
| Image Scan | PRs into a deploy branch | — | weekly |
| Release gates (Trivy FS / OSV) | PRs into a deploy branch | — | — |
| Trivy config (misconfig) | Dockerfile-change PRs | same as above | — |
| Checkov | Actions-definition / Dockerfile-change PRs | same as above | weekly |
| Dockle | PRs into a deploy branch | — | weekly (inside Image Scan) |
| Trivy SBOM | PRs into a deploy branch | — | weekly (inside Image Scan) |
| Trivy licence | same trigger as Trivy FS | same as above | weekly |
| OSV diff | dependency-change PRs | — | — |
| Opengrep (SAST) | Go / TypeScript / dependency / spec-change PRs | same as above | weekly |
| Grype | Go / dependency-change PRs | same as above | weekly |
| DevSkim | all PRs | `develop` / `staging` / `production` / `release/*` | weekly |
| Bearer | Go / TypeScript-change PRs | same as above | weekly |
| ESLint (security) | TypeScript-workspace-change PRs | same as above | weekly |
| SonarQube Cloud | Go / JavaScript / TypeScript, Dockerfile, scanner config, or workflow changes | — | — (see below) |
| lockfile-lint | lockfile-change PRs | — | — |
| Spectral (OpenAPI) | spec-change PRs | `release/*` / deploy branches | — |
| capslock | `go.mod`-change PRs | — | — |
| Go fuzzing | — | — | weekly |
| OWASP ZAP (DAST) | when `zap-api-scan.yaml` or `.github/zap/**` changes | `develop` / `staging` / `production` / `release/*` | weekly |
| trustabl (agent config) | — | — | weekly |

Weekly runs are staggered across Monday morning UTC in **15-minute steps**, one workflow per slot, so a single moment does not queue every scanner at once: `00:00` Trivy FS, `00:15` govulncheck, `00:30` TruffleHog, `00:45` OSV-Scanner, `01:00` Scorecard, `01:15` CodeQL, `01:30` Image Scan, `01:45` gitleaks (full-history), `02:00` zizmor (online audits), `02:15` Go cooldown (every day, not only Monday), `02:30` Opengrep, `02:45` fuzz, `03:00` ZAP (DAST), `03:15` Grype, `03:30` DevSkim, `03:45` ESLint, `04:00` Bearer, `04:15` Checkov, `04:30` trustabl, `04:45` tool cooldown, `05:00` pnpm cooldown, `05:15` Closed Loop Weekly, `05:30` Pinned Dependency Updates, `05:45` Tool Version Report.

The step is 15 minutes rather than an hour because the set has grown to 24: at hourly spacing the last one would not start until 23:00 UTC, which puts a scanner's findings most of a day away from the ones it should be read beside. A new scheduled workflow takes the next free slot; two sharing one is a defect, not a preference. The order encodes intent, so a new entry goes where it belongs rather than at the end.

GitHub does not honour a scheduled time exactly — a run can start well after its slot under load — so the stagger reduces the pile-up rather than eliminating it. Spacing that no scheduler guarantees is not something to tune finely.

DAST takes `03:00`. It is placed behind every file-reading scanner because it is the only one that builds and boots the application before it scans, so it is the longest and the least useful to have queued ahead of anything else.

SonarQube Cloud runs only for pull requests and fetches findings for the PR being analyzed. The SonarQube Cloud API refused access to the release branch analysis under its restrictions on non-main branches. Existing SonarQube Cloud alerts on protected branches may stay open until an analysis of the same ref updates them.

#### Notification triggers

Every workflow with a schedule calls `notify.yaml` when a scheduled job ends in `failure` or `cancelled`. A PR failure is already visible to its author; a scheduled failure is visible to nobody, which is the case the notification exists for. `cancelled` is included because a job killed by a timeout or a runner fault reports that rather than `failure`.

Failure is not the only thing worth pushing. A report-only scanner leaves its job green on a finding, so failure mode can never fire for one; those call `notify.yaml` in detection mode instead, which names the actor, ref, commit and the findings themselves. Both modes skip delivery and leave the run green when no webhook secret is configured, so a created repository is never failed by a notification it cannot send.

Which trigger a detection notification fires on follows from who the right recipient is. For the vulnerability scanners it is the scheduled run only — on a PR the finding is already in a comment addressed to the author, who introduced the dependency, whereas a weekly finding is a newly published advisory against code that stood still and reaches nobody.

| Workflow | Fires when | Trigger |
| --- | --- | --- |
| `trivy-fs.yaml` | fixable CRITICAL / HIGH / MEDIUM found | schedule |
| `vulnerability-check.yaml` | reachable vulnerability found | schedule |
| `osv-scanner.yaml` | promotion-blocking finding | schedule |
| `grype.yaml` | any vulnerability found | schedule |
| `devskim.yaml` | any finding | schedule |

The other scheduled scanners need no detection notification: gitleaks, Trivy secret, TruffleHog, Opengrep, zizmor (at high), the image-scan gate and fuzzing all fail their job on a finding, so failure mode already delivers it. Four are deliberately left unconnected: the Trivy licence inventory reports licences nobody has yet agreed are problems (the same reason it writes no SARIF), while CodeQL and Scorecard publish to the code-scanning dashboard and expose no finding count to the workflow — a Scorecard "score dropped" notification would additionally need the previous score kept somewhere, which nothing here does. Checkov joins them on the same terms: its baseline over this repository is twenty findings, most of them one rule reported once per workflow file. Dockle and `trivy sbom` need no wiring of their own: they run inside `image-scan.yaml`, whose scheduled failure already reaches a human.

ESLint, Bearer and trustabl are left unconnected for a different reason: their baselines are non-zero — over a hundred warnings for ESLint, fourteen findings for Bearer, and for trustabl one high finding per read-only subagent under `.claude/agents/` — so a detection notification keyed on "any finding" would fire every week regardless of what changed, which is the shape of a notification people learn to ignore. SonarQube Cloud is unconnected for a plainer one: it has no scheduled run to notify from.

#### Scan reports

`scan-issue-report.yaml` reads a count from the artifact of the completed run: a SARIF log, or a `scan-result.json` that holds only `{"count": N}`. It never reads the Markdown summary, whose wording is for people. The targets that have neither file are listed apart, in `codeScanningTargets`: they are counted from open code-scanning alerts, and Fuzz from the conclusion of its run. A new scanner uploads one of the two files and is registered in both the `workflow_run` list and `targets`.

- **An issue is closed only on a confirmed zero.** The run succeeded, and every file could be read. A missing or unreadable result, or a zero from a run that did not succeed, opens an issue that says so, or leaves a comment on the open one.
- **A report is recognized by its title, its marker at the head of the body, and its author `github-actions[bot]`.** The same holds for `tool-outdated-report.yaml`. When two open issues match, the job fails and changes neither; close one by hand. A repository that files issues under another account has to change the author in both.
- **Only runs on the default branch are reported,** and each report reads the latest completed run, even when an earlier one triggered it.
- **[Accepted findings](../../scripts/workflow/scan-report/filter/accepted.json) are [matched](../../scripts/workflow/scan-report/filter/main.go) in the issue report.** For this repository, the accepted Scorecard findings are limited to the recorded branches and policy warnings, the single-maintainer review score, and the missing badge. The accepted Bearer finding is identified by its rule, file, and line fingerprint. New findings remain reportable. The original SARIF is still available for audit. See [#2344](https://github.com/CompBaseline/go-boilerplate/issues/2344) and [#2376](https://github.com/CompBaseline/go-boilerplate/issues/2376).
- **`scan-result.json` carries no finding.** A finding of a secret scanner must not reach an issue, not even its location.

#### Overlapping surfaces

Several tools can detect the same class of finding. **What must not be duplicated is the gate, not the tool**: one problem turning a pull request red twice means two places to suppress it and two places for a suppression to rot. Reporting is a different matter — a second engine reading the same files against its own database or rule set catches what the first has not learned about yet, and that redundancy is bought deliberately.

So a surface may carry several tools at once. What keeps the gate single is not that only one tool runs, but that **no two gating tools claim the same finding**. Two mechanisms hold that, and the table records both: where two tools would judge the same rule, one side is switched off for that surface (the third column names it, and why a capable tool is unused); where two gates coexist, they judge disjoint rule sets. `First-party Go source` is the case that shows the difference — Opengrep gates on Semgrep's ERROR band and `gosec` gates through golangci-lint, over the same files but never the same rule — so "one owner" there means one owner *per rule*, not one tool.

Every other tool on a shared surface is report-only, and the verdict on that surface belongs to the gate(s) marked below. A row with no `(gate)` marker gates nowhere: the dependency scanners report, and the blocking verdict is the release gates' (see [Release Gates](#release-gates)).

| Surface | Owner | Also capable, deliberately not used here |
| --- | --- | --- |
| Dockerfile security policy | `trivy-config.yaml` **(gate, HIGH+)** + `checkov.yaml` (Checkov, report-only) | Opengrep (its Dockerfile rules are excluded in `opengrep.yaml`) |
| Workflow definitions | `zizmor.yaml` (zizmor) **(gate)** + `code-ql.yaml` (`actions` leg) + `checkov.yaml` (Checkov, report-only) | — |
| Dockerfile style / correctness | `docker-lint.yaml` (hadolint) **(gate)** | — (a different layer, not a duplicate) |
| First-party Go source | `opengrep.yaml` (Opengrep, ERROR band) **(gate)** + `gosec` via `go-lint.yaml` **(gate)** — disjoint rule sets + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)** | — |
| OpenAPI conventions / naming | `oapi-lint.yaml` (redocly) **(gate)** | Spectral |
| OpenAPI security posture | `openapi-security.yaml` (Spectral) **(gate)** | redocly |
| Dependency vulnerabilities | `trivy-fs.yaml` (Trivy) + `osv-scanner.yaml` (OSV) + `grype.yaml` (Grype) — all report-only | — |
| First-party TypeScript source | `code-ql.yaml` (`javascript-typescript` leg) + `opengrep.yaml` (`p/typescript`) **(gate)** + `eslint.yaml` (`eslint-plugin-security`) + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)** | — |
| Any file, whatever its language | `devskim.yaml` (DevSkim) | — |
| AI-agent configuration (`.claude/**`, MCP declarations) | `trustabl.yaml` (trustabl) — report-only | — (no other scanner here parses a tool grant) |
| Sensitive values reaching a sink | `bearer.yaml` (Bearer) — report-only, over application code only (`/scripts` is excluded: repository tooling handles no user data, which is the whole of what this question asks) | — |
| Runtime image | `image-scan.yaml` (Trivy) **(gate)** + Dockle (practice rules, report-only) + `trivy sbom` (report-only — the same database as the gate, reading syft's package list instead of Trivy's own) | — |

The `First-party Go source` and `First-party TypeScript source` rows carry the vendor-hosted scanner as well. Sonar is the one deliberate departure from "one owner per rule" in this table. Its quality gate judges static analysis and duplication alongside its own issue taxonomy, while the Go and TypeScript test workflows own coverage thresholds. A finding both engines recognize can still turn a pull request red twice; that is accepted because discarding the vendor's verdict entirely would leave the scan reporting into a run that merged regardless.

#### Bearer's licence and removal

`bearer/bearer` is published under the **Elastic License 2.0**, which permits use, modification and redistribution but forbids providing the software to third parties as a hosted or managed service, and forbids circumventing its licence-key functionality. Running it inside this repository's own CI engages neither: nothing here is offered to a third party, and the CLI needs no key — its `--api-key` flag is documented as legacy and exists only for the vendor's discontinued cloud product.

Being outside the OSI definition is not what makes Bearer unusual here — CodeQL is not OSI-approved either, and gets no section of its own. What is worth writing down is that a repository created from this template inherits the workflow along with the licence, so a consumer who then wants to offer the tool as part of a service has a question to answer that the OSI-licensed scanners here do not raise. Removing Bearer is the answer, and it has to take all of this with it:

| Remove | Kept green by |
| --- | --- |
| `.github/workflows/bearer.yaml` | — |
| the `aqua:Bearer/bearer` line in [`mise.tool.toml`](../../mise.tool.toml) | `make tool-cooldown-gate` reads the pin from here |
| the `[job."bearer.yaml:bearer"]` section in [`.github/egress.toml`](../egress.toml) | `make egress-check` fails on a job section with no matching workflow |
| the `bearer.yaml` entry in [`.github/settings/checks.json`](../settings/checks.json) | `make pr-checks-check` fails on an entry with no matching workflow |
| the two `Bearer Scan` entries in [`scan-issue-report.yaml`](scan-issue-report.yaml) — the `workflow_run` list and `targets` | `licensed-scanners-removal-check.yaml` fails on a registered name no workflow has. If that check is already gone, nothing notices a leftover |
| the `bearer.yaml` rows in this file and its `README.ja.md` translation — timeout table, Security table, trigger matrix, weekly rotation, overlapping surfaces — and this section | `make md-lint` checks the pair, not the rows |

`make pin-actions-check` needs nothing done to it as long as every action `bearer.yaml` used is still referenced elsewhere; it fails on a lockfile entry nothing references, so check that first if it goes red. The `level` defaulting in the summary step goes with the workflow: it exists because Bearer omits `level` from every result, and jq raises a runtime error on the sort key rather than falling through to `//`.

#### Removing the credential-bearing scanners

Two scanners here need something the repository cannot supply on its own. SonarQube Cloud needs a token for a vendor's service, and CodeQL needs GitHub Advanced Security, which is free for a public repository and billed for a private one. Both are free for this repository because it is public; a repository created from this template may be neither public nor willing to pay.

`make setup-remove-licensed-scanners` removes both in one run, and commits each product separately so a consumer who holds a licence for one of them can restore it with `git revert` on that commit alone. Which is why the removal is one script and not one per product: the decision a consumer actually makes once is "do I want scanners that bill me or phone a vendor", and the per-product choice is better expressed as an undo than as two scripts to remember.

The edits to this file and its translation are **not** in those per-product commits — they land in one final commit of their own. The products occupy adjacent rows of the same tables, so a per-product doc edit makes every `git revert` but the last one conflict here, which is the one thing the split exists to prevent. The cost is that a reverted scanner comes back working but undocumented; its rows can be read back out of that final commit.

`bearer.yaml` is deliberately **not** in that set. The Elastic License 2.0 costs nothing to run in CI and constrains only redistribution as a service, which is a different question with a different answer — see [Bearer's licence and removal](#bearers-licence-and-removal), which stays a manual procedure.

What the script takes with each product, and what has to survive:

| Removed with the product | Must survive |
| --- | --- |
| the workflow file, and `sonar-project.properties` for Sonar | — |
| the `[job."<workflow>:<job>"]` sections in [`.github/egress.toml`](../egress.toml) and the entry of the workflow in [`.github/settings/checks.json`](../settings/checks.json) | — |
| the lockfile entries in [`.github/actions-pin.toml`](../actions-pin.toml) that nothing else references | `github/codeql-action` — every other workflow that uploads SARIF references it |
| the rows and prose in this file and its `README.ja.md` translation | the rows of every scanner that stays |
| `.github/codeql/**` for CodeQL | — |
| the two `CodeQL Scan` entries in [`scan-issue-report.yaml`](scan-issue-report.yaml) | the entries of every scanner that stays |

The lockfile rule is not a list of exceptions: the script counts references in the workflows that remain and deletes an entry only when the count reaches zero. The `github/codeql-action` entry is the case that shows why counting beats a list — it is registered with CodeQL, but every scanner that publishes SARIF calls `upload-sarif` from that same action, so removing CodeQL leaves the entry in place where a fixed list would have taken it. `actions/download-artifact` stays for the same reason: Sonar's report job uses it, and so does the `open-pr` job of `auto-generate-docs.yaml`. `make pin-actions-check`, `make egress-check` and `make pr-checks-check` all fail on an orphan, which is what turns a missed entry into a red run rather than a silent leftover.

The same counting is why reverting one scanner can leave `make pin-actions-check` red on an *unregistered* reference rather than an orphan: where two scanners in the removal set share an entry, it is deleted by whichever commit removed its last user, so restoring the earlier one brings back a `uses:` whose entry a later commit already took. The present set of two shares no such entry, so no revert hits this today — it returns the moment a third scanner joins. `make pin-actions-resolve` puts it back, and the check names the entry.

Registering `SONAR_TOKEN` stays a human step, as does creating the project on the vendor's side. Until it exists the leg skips itself and the run stays green — see [Result Comments](#result-comments) for why a missing credential is reported as a setup gap rather than as a scan result.

#### OSS scanners evaluated but not in the catalogue

GitHub's code-scanning starter catalogue is not the boundary of what could run here. Eight OSS tools outside it were evaluated together; four are now wired in and four were declined. The table below is the record, and it exists because **a repository created from this template is usually private, where the answers change** — a licence that costs nothing here may not be acceptable there, and a service that is free for a public repository may not be free for theirs. The reasoning is kept here rather than in the issue that produced it, because a consumer of this template can read this file and cannot read that issue.

Licences were read from each project's own licence file rather than from a third-party summary. Where a question could not be settled, the cell says so instead of guessing.

| Tool | Licence | Private / internal | Public | Verdict |
| --- | --- | --- | --- | --- |
| Dockle | Apache-2.0 | yes | yes | **Adopted** — inside `image-scan.yaml`. Practice rules over the built image, which no other scanner here reads. Runs entirely on the runner. Note that its last release is from January 2025, though the project still takes commits |
| `trivy sbom` | Apache-2.0 | yes | yes | **Adopted** — inside `image-scan.yaml`. Not a new tool but a subcommand of the Trivy already pinned here, so it raises no licence or supply-chain question of its own |
| Checkov | Apache-2.0 (CLI and Action alike) | yes | yes | **Adopted** — `checkov.yaml`. The CLI needs no account and reaches nothing outside the runner; the vendor's SaaS integration is a separate opt-in feature that is not used. Its `github_actions` rules are the part that earns its place, and they matter more, not less, once CodeQL is removed |
| KICS | core Apache-2.0, **Action GPL-3.0** | yes | yes | **Declined** — on distribution shape, not on licence. Its release archive ships the binary alone without the query library, and its aqua package is a `go_build` recipe mise cannot install, so no route to it stays inside this repository's version SSOT. Calling the Action from a workflow would create no GPL obligation, but it would leave the tool outside `mise.toml` and outside `tool-cooldown.yaml` |
| detect-secrets | Apache-2.0 | yes | yes | **Declined** — it would be the fourth secret engine after gitleaks, Trivy secret and TruffleHog |
| Renovate | **AGPL-3.0** (MIT through v11; AGPL from v12) | yes, self-hosted | yes, self-hosted | **Declined** — Dependabot plus the cooldown gates already cover this, and nothing here needs what Renovate adds. Running it unmodified for one's own dependency updates triggers no AGPL disclosure; the terms of Mend's hosted app were **not established** and would need checking by anyone who adopts that form |
| OpenSSF Allstar | Apache-2.0 | yes, with an org decision | yes | **Declined** — it enforces rather than detects, and it is an organisation-level GitHub App, so it is not something a template can hand down as a workflow file at all. It also wants authority over settings that [`.github/settings/branch-protection.json`](../settings/branch-protection.json) already owns. Adopting it means first deciding which of the two is authoritative, and granting an externally operated App read access to a private repository is the consuming organisation's call, not this template's |

Two limits on the table. It reports licence terms and whether an account is required; it does not reach any organisation's internal policy on GPL- or AGPL-licensed tooling, and where those disagree the organisation's policy governs. And a declined verdict is this repository's, decided against what already runs here — a consumer whose repository lacks these overlaps may well reach a different one, which is the reason the reasoning is written out rather than just the outcome.

#### DevSkim's version pin

Every other tool a workflow here installs is pinned in [`mise.toml`](../../mise.toml), which is what makes `tool-cooldown.yaml` able to gate a version published inside the supply-chain cooldown window. DevSkim is the exception: `microsoft/DevSkim` publishes no release binary and has no aqua package, so the only distribution is the NuGet global tool.

mise can in fact reach that — its `dotnet:` backend resolves NuGet packages — and it is still not used, for two reasons. The backend requires the .NET runtime to become a mise-managed tool as well, which puts a whole language runtime into the version SSOT for the sake of one linter. And [`scripts/toolchain/tool-cooldown`](../../scripts/toolchain/tool-cooldown) has no publish-time source for a `dotnet:` backend, so the entry would be reported as *unresolved* rather than gated. Moving the pin into `mise.toml` would therefore buy the appearance of coverage without the coverage.

The version consequently lives in `devskim.yaml`'s own `env:` block, and nothing guards it — bumping it means reading the release notes by hand.

The alternative — `microsoft/DevSkim-Action` — is worse on exactly this axis, not better. It is a Docker action whose `Dockerfile` builds from the floating `mcr.microsoft.com/dotnet/sdk:8.0` tag and then runs an unversioned `dotnet tool install`, so pinning the action to a SHA pins the recipe and not the code that ends up executing.

#### Release Gates

The dependency scanners are a double gate. On an ordinary PR they report only: a vulnerability inherited from the existing dependency tree is not something that PR introduced, and blocking there stops unrelated work while the update is prepared elsewhere. The blocking verdict happens on a PR into `develop` / `staging` / `production`, where the dependency state under review is the one about to be promoted.

| Gate | Fails on |
| --- | --- |
| `trivy-release-gate.yaml` | any Trivy finding, including one with no released fix |
| `osv-release-gate.yaml` | any OSV finding rated HIGH or CRITICAL, fixed or not, plus an unrated finding that has a fixed version |

Severity for the OSV gate comes from the advisory's own rating and falls back to the CVSS score osv-scanner aggregates per group. Advisories from the Go vulnerability database publish neither, so they cannot be measured against the HIGH threshold at all; those gate only when a fixed version exists, which keeps an advisory that can be neither rated nor updated away from turning every promotion permanently red. Both gates deliberately carry no `paths` filter — a promotion PR often changes no manifest, and a required check has to run to be able to block.

#### Unfiltered Run Before a Promotion

CI Gate does not expect a check whose declared `paths` do not match, so a list that is too narrow lets a broken check pass unnoticed. Before a promotion, run the checks without that filter on the tip of the line:

1. Stop merging into the line. The results count only for the commit they ran on.
2. Check out the line, `release/*` or `hotfix/*`, at the same commit as `origin`, and run `make line-checks-start`. It starts every check in [`checks.json`](../settings/checks.json) that has no `skipUnfilteredRun`, through `workflow_dispatch` and your own `gh` login.
3. Run `make line-checks`, and run it again later while any check is unfinished. It lists the result of each check and the reason for each one it leaves out, and fails unless every check it covers succeeded on that commit.
4. For a failure that is not a defect, such as a failed download, run `make line-checks-start` again. It skips the checks that succeeded or are still running. If GitHub's rate limit stopped it partway, it names the checks it did not start; run it again after a short wait.

Nothing enforces this run, and its result blocks no merge: whoever promotes the line decides. The checks run side by side, so other CI in the same account can wait for a runner for 5 to 10 minutes. As a guide, a run measured on 2026-12-26 started every check it covered at the time, 32 in all. 36 jobs ran, not counting skipped ones, for about 86 minutes of runner time in total, and the last one finished about 20 minutes after the first check was started.

A check carries `skipUnfilteredRun` when its result does not depend on the tree alone (it reads a vulnerability database or another outside source, or compares a pull request with its base), when it never fails on a finding, or when it does something else when started by hand. `trivy-config` is the exception: it downloads its rules on every run, so an upstream rule can turn it red without a change here, but it stays in because it blocks on Dockerfile misconfigurations. GitHub reports a run as successful even when some of its jobs or steps were skipped, so a new check whose main step is skipped under `workflow_dispatch` needs the key too.

#### Required checks report on every pull request

[CI Gate](ci-gate.yaml) runs on every PR and does not start any other CI. Each workflow
declares its own `pull_request.paths` or `pull_request.branches`. A documentation-only
change does not start Go Test or OpenAPI generation. A Go-only change does not start
Markdown formatting or Mermaid lint. [Reference checks](doc-references.yaml) run for every PR
because code can cite ADRs and a file deletion or rename can break a reference. Trivy and
OSV promotion scans run based on the destination branch, regardless of the diff.

The required `ci-gate` job applies [`.github/settings/checks.json`](../settings/checks.json) to the
files the PR changes, and waits for every check that should run. It uses the base's
declaration together with the one in the merged tree. It reads the `pull_request` runs of
the PR's head commit only, not push, scheduled or manually dispatched runs. Of those it
counts the runs whose name carries this PR's number and base. A renamed file is
matched under both its old and its new path, as GitHub does.

| Situation | Result |
| --- | --- |
| The latest run of every required check succeeded, and so did any other check that started | Passes, no earlier than two minutes after the gate starts |
| A required check has no run after five minutes | Fails and names the check |
| A run ends as anything but `success`, including `skipped` and `cancelled` | Fails without waiting for the rest, no earlier than two minutes after the gate starts |
| A run has not finished after 60 minutes | Fails and names the check |
| The workflow of a check the base declares is gone from the merged tree | Fails, unless the base marks it `removable` or the PR is a promotion; then a warning names it |
| A declaration cannot be read | Fails |

The job summary lists the state of every check, and the jobs and steps that failed. A check that
was still running when the gate failed shows its result only in its own run.

When the gate is red for a reason other than a failed check:

- **The base changed.** Runs from before the change no longer count, whether it was made by hand
  or by GitHub when the branch of a merged parent was deleted. Close and reopen the PR, or push
  to it.
- **An individual workflow was rerun later.** Rerun CI Gate to refresh its verdict.
- **Only the title or the description was edited.** The gate runs again, and reads the
  declaration of the base as it is now. A check added there since then is required too.
- **The checks ran before their workflows had a `run-name`.** Those runs do not count.
  Editing the title or the description reruns only the gate, so it stays red. Close and reopen
  the PR, or push to it. Taking in the base first is the surest way.
- **The PR changes more than 3,000 files.** GitHub may not have started some checks. See
  [the procedure](../../docs/get-started/setup-repository.md#when-a-pull-request-changes-more-than-3000-files).

`make ci-verdict PR=<number>` selects the checks and judges their runs by the same rules, once and without
waiting, from a local checkout, and prints the head SHA when it passes. It is stricter in three ways: it
selects on a merge with the current tip of the base, requires the declaration on both sides, and
counts only runs created after the PR was last reopened and its head was last force-pushed. A run created in
the same second does not count: close and reopen the PR, or push to it, if a check is reported as not started.

<!-- boilerplate-only:begin -->
In the upstream boilerplate the job passes at once and reads nothing, so a green `ci-gate` says
nothing about the other checks. The steps above for a red gate do not apply, and rerunning it changes nothing. The comparison of the declarations with
the workflows runs in the `doc-references` job instead. Run `make ci-verdict` before every merge and promotion. The reason is in
[boilerplate-only conventions](../../docs/get-started/boilerplate-only-conventions.md#ci-gate-passes-without-reading-the-results).

<!-- boilerplate-only:end -->
What the gate does not catch, and why it works this way:
[ADR-0102 (declared-ci-gate)](../../docs/adr/0102-declared-ci-gate.md).

`make required-check-lint` checks that every ruleset-required context is reported by
exactly one job in a workflow whose `pull_request` trigger is unfiltered and lists `opened`,
`synchronize`, `reopened` and `edited`. Without `edited`, a base change leaves the earlier success in
place. A job's `name:` replaces its ID as the reported context, so the check matches on that name. In a
workflow that runs on `pull_request`, it treats an expression, a matrix value or the inner job of a
reusable workflow call as able to be anything, and rejects a job that could report a required context
that way.

#### Pnpm Cooldown

pnpm inverts the relationship the Go and Tool cooldowns have with their guard. Its resolver refuses a
too-new version itself, and re-verifies the whole lockfile on every install rather than only while
resolving — `--frozen-lockfile` included — so the window here is enforced by the package manager and
cannot be bypassed unrecorded. `pnpm-cooldown.yaml` is therefore not the guard for the window.

What had no guard is the escape hatch. [`minimumReleaseAgeExclude`](../../scripts/pnpm-workspace.yaml)
lifts the window for one exact version, and its deadline lived only in a prose comment that nothing
read. The sibling bypass files spend an `expires` field precisely so an exemption nobody revisits
cannot quietly become a permanent allowlist; pnpm's exclusions had the same debt without the date.
This workflow supplies it, in a file of the same shape: [`pnpm-cooldown-bypass.toml`](../pnpm-cooldown-bypass.toml)
carries `expires` / `issue` / `reason` per exclusion. The deadline stays out of `pnpm-workspace.yaml`
because it means nothing to pnpm and so has no claim on the file pnpm reads — and because a check that
had to read it there would be parsing comments, where a form pnpm honours but the parser misses lets an
undated exemption through. The check fails on an exclusion with no entry, an expired or over-long
deadline, an entry matching no exclusion, and a version the lockfile no longer resolves.

A deadline arrives without `pnpm-workspace.yaml` changing, which is why the schedule exists — the same
reason the Go and Tool cooldowns carry one. The lockfiles sit in the trigger paths too, because an
exclusion whose version has dropped out of the resolution is dead weight and should surface when the
resolution moves.

#### Go Cooldown

Go has no counterpart to `min-release-age`: nothing lets `go get` refuse a version for being too new. That inverts the relationship between tool and guard: pnpm refuses a too-new version at resolution time, so the resolver is the guard; here the check **is** the guard, and reporting alone would leave the window existing nowhere.

`go-cooldown.yaml` therefore gates on a pull request, and only over the requirements the change adds or upgrades — everything already in `go.mod` is grandfathered, so the window applies going forward instead of holding every branch hostage to the state it inherited. Only **direct** requirements fail it. An indirect version is chosen by MVS and can sit above a direct dependency's own lower bound, where lowering it is not something the pull request can do; failing there would produce a red with no remedy, so those are reported.

The window is **7 days**, and the number comes from this repository rather than from npm. Go modules carry no install script — `go mod download` executes nothing — so the class where a freshly published version takes the machine at install time does not exist; what the window buys is time before malicious code is built and shipped. Measured against the history here, 7 days would have stopped 12 of the 47 commits that touched `go.mod` and 14 days only 3 more, so there is no cliff between them, and the one commit that already declared it was picking versions that "satisfy the cooldown" had waited 7.4 days.

Urgent overrides live in [`go-cooldown-bypass.toml`](../go-cooldown-bypass.toml), and every entry carries a deadline. An expired deadline, one reaching further than three months out, or an entry matching nothing in `go.mod` fails the check — and an invalid entry also stops working, so a lapsed bypass cannot quietly keep letting its module through. A deadline arrives without `go.mod` changing, which is why the schedule exists: the pull-request trigger alone would never see one expire.

The scheduled run is the other half: it audits every requirement, never fails on the window, and exists to collect the bypass deadlines the pull-request trigger would never see arrive. It runs daily because it also leaves the cache entry described in [Cache safety](#cache-safety).

All three packages resolve with pnpm, whose `minimumReleaseAge` refuses a too-new version at resolution time instead of recording it and warning later (`minimumReleaseAgeStrict` makes that a hard failure rather than a silently widened window). There is no audit tool for it because there is nothing to audit after the fact — which puts the whole weight on review of `pnpm-workspace.yaml` itself, hence its [`CODEOWNERS`](../CODEOWNERS) entry.

#### DAST

`zap-api-scan.yaml` is the only workflow here that scans a *running* application. Every other security check reads files; this one builds the server, boots it against a seeded Postgres, and drives HTTP at it from OWASP ZAP, with the endpoint list taken from the bundled OpenAPI definition.

That shape is what decided the tool. Of the six DAST products in GitHub's code-scanning template catalogue, four run the scan on the vendor's own infrastructure — which cannot reach an API that exists only inside a GitHub-hosted runner — and the two that do run in the runner both require a paid token. ZAP needs no credential and scans from inside the job, so it is the only one that can see an ephemeral target at all.

**The scan runs authenticated, and that is the part most easily broken.** An unauthenticated scan collects 401 from every protected operation and stops at the surface, which looks like a completed scan and is not one. The job runs under the `dast` environment profile, which wires the real JWKS-backed authenticator described in [`docs/design/auth.md`](../../docs/design/auth.md) rather than the dev-only stub `ci` uses, so the credential is a JWT the mock auth server actually signed and the scan drives signature verification, `typ` checking and `kid` resolution on every request. The job asserts that the credential is accepted before ZAP starts. Losing that assertion would not turn the check red — it would quietly shrink what the scan covers.

**It is report-only by design, not by omission.** The alert thresholds in [`.github/zap/rules.tsv`](../zap/rules.tsv) are derived from what this API happens to answer today; gating a merge on them would fail pull requests over findings they were never calibrated for. Alerts go to code scanning under the `zap-dast` category and to an artifact, and only a scan that could not run fails the job. ZAP emits no SARIF of its own, so the JSON report is mapped to it in the workflow; every alert is anchored to the OpenAPI bundle, because that file is what describes the surface the finding is about and pointing at a file that exists is what makes the alert navigable.

The thresholds and the scanned surface are expected to be re-derived against the API they are pointed at — see [Phase 17 of the setup guide](../../docs/get-started/setup-repository.md).

#### Agent Config Scan

`trustabl.yaml` scans a surface no other check here reads: the AI-agent configuration itself. zizmor and Checkov read the workflow definitions, CodeQL and the Go linters read the source, and none of them parse a subagent's `tools:` grant or a skill's `allowed-tools:`. The rule packs that matter for this repository are the Claude subagent and skill ones; the engine also ships packs for the OpenAI, Google ADK, LangChain, CrewAI and MCP ecosystems, which find nothing here.

**Three separately-versioned artifacts run in that one step, and only the first is pinned by pinning the action.** The action downloads the engine binary from the vendor's releases at run time, and the engine clones its rule pack from a second repository — both defaulting to a moving target. Left at their defaults they would put unreviewed third-party code on the runner every week, outside the cooldown window every other pin in this repository observes. The workflow therefore names all three: the action by SHA through [`.github/actions-pin.toml`](../actions-pin.toml), the engine by release tag, and the rule pack by tag. The rule pack is the weak link — the engine resolves that input against branches and tags but never a commit, so a re-pointed tag would be adopted silently. The engine logs the SHA it actually cloned, which is where a re-point would show.

**It is report-only, and the baseline is the reason.** The subagent rules flag any grant of `Bash`, and every read-only reviewer under `.claude/agents/` holds one — the grant is what lets a reviewer run `git diff` or `go build`, so the finding describes the design rather than a defect in it. A severity gate would fail on that baseline from the first run. The useful half is the skill pack, which catches a bare `Bash` in a skill's `allowed-tools:` where the narrow `Bash(git status:*)` form was meant; `allowed-tools` is an auto-approval list rather than a sandbox, so the difference is real. Findings reach a human through the step summary and the `trustabl` artifact.

SARIF upload and the sticky PR comment are both switched off. Each costs a write scope — `security-events: write` and `pull-requests: write` respectively — handed to a third-party binary, and a report-only scanner has no claim on either. That also keeps the job at `contents: read`.

#### Runner Hardening

Every job in this directory that has steps starts with `bullfrogsec/bullfrog`. All except `trufflehog` use `egress-policy: block`, with their own allowed domains and name resolution limited to them (`dns-policy: allowed-domains-only`). Those jobs refuse unlisted outbound connections from the runner host. The decision record and the vendor's accepted limits are in [ADR-0097](../../docs/adr/0097-multi-layer-security-scanning.md) `3; the measured Docker bridge limit is below.

The step stays **inline in every job**, and that is a constraint rather than a preference. A local composite action (`uses: ./.github/actions/*`) resolves only once the repository is checked out, and bullfrog has to run *before* the checkout — the checkout is itself an outbound call, and guarding it is the point. Factoring the step out would open the window it exists to close. Expect this proposal to recur; the answer is that it is not available, not that it was weighed and declined.

**What is not fixed is where the list comes from.** [`.github/egress.toml`](../egress.toml) is the source of truth. `make egress-apply` writes it into the `with:` block of every job's bullfrog step, and `make egress-check` fails when a step has drifted from it, when a job with steps has no bullfrog step first, or when a declaration matches no job — on the pre-push hook and in `workflow-ssot-check.yaml`. Destinations are domain names without ports; `*.example.com` matches subdomains only, never the apex.

**A job declares its capability class, not its hosts.** What a job reaches follows from what it *does* — install tooling or build an image — and not from the job's own identity: execution descends from `make` into docker into `mise` inside the container, so the endpoints a job needs are not visible in its YAML. A job names the classes that apply:

| Class | Endpoints | Applies to |
| --- | --- | --- |
| `base` | the GitHub API / web / codeload hosts, `objects` / `raw` / `release-assets.githubusercontent.com`, `*.actions.githubusercontent.com`, `*.blob.core.windows.net` | **every job, implicitly** — checkout, action download, artifact upload. It is never written in `classes` |
| `mise` | mise's own distribution, plus every backend `mise.toml` resolves through: aqua / GitHub releases, the Go toolchain and module proxy, the npm registry and `get.pnpm.io`, the advisory sources mise's npm installer checks, `astral.sh` and PyPI — and Sigstore, because mise verifies each tool's GitHub artifact attestation through it | any job that installs tooling. A job that only runs `setup-go` names this class too: the module proxy lives here, and a narrower Go-only class would be one more classification to get wrong |
| `uv` | GitHub's TUF trust root (`tuf-repo.github.com`), which mise reads to verify uv's attestation, and `releases.astral.sh`, where uv fetches Python by default | jobs that install `uv` through mise and create an environment with it. They name `mise` as well |
| `image` | the Docker Hub hosts, both CDNs and the S3 host that serve its images, `mirror.gcr.io`, `ghcr.io`, `pkg-containers.githubusercontent.com`, and the Alpine / Debian package mirrors. Inherits `mise`, because the image build runs `mise install` inside the container | jobs that pull or build images after the hardening step, including `make` targets that run Docker |
| `claude` | Anthropic API and service hosts, Statsig, and Sentry | jobs that run the Claude Code Action |

Anything genuinely particular to one job goes in that job's `extra`: a scanner's data source (`semgrep.dev`, `api.osv.dev`, `vuln.go.dev`), a deploy target, `hooks.slack.com` for the notifier, `zaproxy.org` for the DAST job (ZAP resolves its add-on manifest at startup). A host that turns up in a second job's `extra` belongs in a class instead.

**The classes are deliberately coarse.** Splitting them finer buys a tighter allowlist and costs more classification decisions, and a job in the wrong class is the failure this arrangement exists to remove. A class that is slightly wider than one job needs still refuses everything outside it; a job missing a class fails when a tool needs the host, and otherwise only shows it in the blocked list of the job summary.

**Every checkout step names a committer email.** Git records who moved a ref, and without a configured email it looks up the runner's own host name. On some runners the filter refuses that name, and each lookup was measured at about 20 seconds. The `env:` of every `actions/checkout` step therefore sets `GIT_COMMITTER_EMAIL`, and `make egress-check` fails when one lacks it. The variable stays inside that step, so a later commit keeps the identity its job configures. A later step that moves a ref waits the same way; set the variable on that git command alone.

To add an endpoint: edit `.github/egress.toml` — into the class when the need follows from a capability, into the job's `extra` when it does not — then run `make egress-apply` and commit the generated blocks. Never hand-edit a generated block; `make egress-check` rejects it.

A blocked connection appears in the run's job summary, where bullfrog's post step lists every connection with its verdict. That is the thing to read when a job fails for no reason visible in its own logs, or goes silent for tens of seconds: a refused name lookup gets no answer, so the client waits for its own timeout — about 20 seconds per name in the runs measured on 2026-12-28 — and a tool that treats the host as optional then carries on without an error. Check for hosts that an allowed one redirects to in the same list. When the host only receives telemetry, turn the telemetry off instead of allowing it. To see every name the job resolved, re-run it with debug logging: the agent's log reaches the job log only as debug output. The fix is to widen the class or the `extra`, never to drop the job back to `audit`. Measure on a run that misses the cache and pulls its images, not only on a warm one.

**Every job also allows the runner-local IP `127.0.0.100`**, declared in an `[ip."…"]` section with its reason and removal condition. `172.18.0.0/16` names only jobs with service containers in its `jobs` list; `172.17.0.0/16` applies only to DAST's mock OIDC container on the default `docker0` bridge. A section without `jobs` applies to every job. The former global `172.16.0.0/12` allowance is gone. Hosted-runner CI verifies service connectivity with the scoped ranges. bullfrog accepts IPv4 only in `allowed-ips`, so a connection to `localhost` that resolves to `::1` shows up as blocked in the job summary; that line is expected, and it is harmless only for a client that falls back to `127.0.0.1`. `setup-postgres` uses a client inside the service container.

**A custom Docker bridge bypassed the host filter in the [2026-12-06 hosted-runner probe](https://github.com/CompBaseline/go-boilerplate/actions/runs/47613461010).** The runner used `10.1.0.0/20`, its default `docker0` route used `172.17.0.0/16`, and a newly created bridge used `172.18.0.0/16`. With bullfrog active, a host connection to `1.1.1.1:443` was refused, while the same connection from a container on that custom bridge succeeded. The container's published port on `127.0.0.1` also worked. Thus the domain and IP allowlists cannot be treated as a boundary for processes inside containers on custom bridges. This observation does not establish how every Docker network or future bullfrog agent behaves.

**sudo is removed by default (`enable-sudo: false`).** With sudo a step can lift the filter, and without it bullfrog also refuses privileged containers, host-path mounts and host namespaces through the Docker API. A job that cannot run without one of those keeps sudo through a `sudo = "<reason>"` line in its own section, so removing the job removes the exception with it. Such a job gets no long-lived secret; that is why `auto-generate-docs.yaml` opens its pull request from a separate `open-pr` job, which takes only the paths of the generated outputs from the patch it is handed.

**Three behaviours of bullfrog shape the jobs.** A refused IPv6 connection is dropped without a reset, so a client that tries `::1` before `127.0.0.1` hangs until its own connect timeout; `zap-api-scan.yaml` disables IPv6 on the loopback right after the filter for that reason, since ZAP's driver connects to `localhost` on every call. The same workflow also writes the runner's own name into `/etc/hosts`: on runners hosted in AWS that name is a DNS name the filter refuses, and each lookup waits about 20 seconds. And the generator writes `collect-process-info: false` into every step: the per-verdict process lookup queries the Docker API for each packet from a build container, slow enough to stall a job, so the job summary lists connections without the process that made them.

**One job's failure mode is inverted and is called out where it lives.** `trufflehog.yaml` verifies a candidate credential by calling the service that issued it, and that set of services is open-ended. A missing endpoint there does not turn the job red; it turns a real leak into an unverified result the workflow does not report. Treat a disappearing TruffleHog finding as a possible allowlist gap. It is the only job on `egress-policy: audit`, declared as such in the SSOT so that its step carries no allowed domains at all — and `make egress-check` fails if the two ever disagree.

The build and sign jobs in `deploy-app.yaml` share the registry host and image repository defined at workflow level. When changing the registry, adapt the login in both jobs and the SBOM step's registry credentials, and update the corresponding egress entries. The `sign` job uses GHCR and public Sigstore by default and signs the digest returned by the build. The deploy placeholder gets only `base`; when wiring a real deployment, add the cloud provider's control-plane hosts to that job's `extra` for its OIDC exchange.

### Deployment (Push)

|Workflow|File|Trigger|Description|
|---|---|---|---|
|Deploy App|`deploy-app.yaml`|push to production/staging/develop|Build and push Docker images (image signing via cosign + provenance / SBOM attestation), run migration and deploy|
|Deploy Docs|`deploy-docs.yaml`|push to production changing documentation, migrations, or their build inputs; pull requests affecting the build; manual preview|Build the static index and SchemaCrawler report. Publish to GitHub Pages only on a production push.|

### Cache (Push)

|Workflow|File|Trigger|Description|
|---|---|---|---|
|Go Test Cache Warm|`go-test-cache-warm.yaml`|push to `release/*` or `epic/*` branches|Compile what Go Test compiles, without running a test, and save it for Go Test to restore. See [Cache safety](#cache-safety)|

### Documentation (Push)

|Workflow|File|Trigger|Description|
|---|---|---|---|
|Auto-generate Docs|`auto-generate-docs.yaml`|push to release/* branches|Sync OpenAPI `info.version` from the `release/vX.Y.Z` branch name, then auto-generate the OpenAPI bundle, embedded spec, and HTML|
|Graphify Sync|`graphify-sync.yaml`|push and manual on production, release/*, or hotfix/*|Refresh the structural graph, report pending semantic work, and publish Actions artifacts|
|Graphify Extract|`graphify-extract.yaml`|manual on production, release/*, or hotfix/*|Extract document semantics and publish Actions artifacts|
|Graphify Extract Smoke|`graphify-smoke.yaml`|manual (`workflow_dispatch`)|Verify Claude extraction and cache reload for one synthetic document|

### Assistant (Comment)

|Workflow|File|Trigger|Description|
|---|---|---|---|
|Claude|`claude.yaml`|`@claude` in a pull-request comment or review|Run Claude Code against the pull request on demand|

Claude skips quietly when `CLAUDE_CODE_TOKEN` is absent. A derived repository inherits the workflows
but not the secret, and a red run there would be reporting the absence of an optional layer as a
failure.

### Feedback Loop (Schedule)

|Workflow|File|Trigger|Description|
|---|---|---|---|
|Closed Loop Weekly|`closed-loop-weekly.yaml`|weekly, or manual dispatch with a period|Create a deterministic retrospective report. On a schedule or with `create_drafts`, a read-only model job groups eligible Feedback Issues and a separate job verifies and publishes the integration proposals. The original issues remain open. A missing `CLAUDE_CODE_TOKEN` skips proposals and leaves the report available.|

It is scheduled rather than left to `make closed-loop-weekly` because the re-measurement is the
step [ADR-0008](../../docs/adr/0008-agent-environment-alignment.md) makes the loop conditional on,
and a step nobody is reminded to run stops being run.

## Shared Composite Actions

Reusable composite actions live under [`.github/actions/`](../actions/):

|Action|Purpose|
|---|---|
|`setup-mise`|Install the pinned mise binary after verifying its digest, then the tools the caller names (see [Mise setup](#mise-setup))|
|`setup-postgres`|Wait for and initialize the Postgres service container using its own client; expose a `pg_dump` wrapper in `bin_dir` for callers that need it, without changing the job-wide PATH. The ZAP job opts into the runner's existing client.|
|`upsert-pr-comment`|Marker-based PR comment upsert (detect existing → update / create) with a shared Commit / UpdatedAt footer, used by the result-commenting workflows; `status: success` updates an existing comment but creates none|
|`notify-detail`|Reduce a scanner's Markdown summary to its finding lines, so a detection notification names what was found without carrying the prose a PR comment is written with|
|`osv-scan`|Run osv-scanner and classify each finding against the release-gate severity policy, shared by the OSV reporting workflow and the OSV release gate|

## Notes

- Comments and log messages in `.github/workflows/**` and `.github/actions/**` are written in
  **English**, including `echo` output and `::error::` annotations. The repository's Japanese-comment
  convention covers Go code, test names, PRs, and replies — it does not extend to CI definitions,
  whose readers are the workflow logs and the wider Actions ecosystem. The content standard in
  [`docs/rules.md`](../../docs/rules.md) ` Comment Rules still applies: no how-narration, no
  development history, no restatement, and keep a non-obvious Why.
- `auto-generate-docs.yaml` opens an auto-PR whose branch is named `auto/docs-update/<base>` (one branch per release base, reused across runs with `delete-branch: true`); the workflow skips itself on that branch to avoid recursion.
- **A job that boots the application, or the Realtime Delivery contract tests, adds two service containers.** `dynamodb_local` is the Realtime Delivery store and `goaws` the SNS / SQS emulator its fan-out publishes to, each pinned to the same version as the matching service in `docker-compose.yaml` so CI and local development do not drift apart. Both run on their image defaults, because a service container accepts neither a command nor a config file: `dynamodb_local` therefore runs `-inMemory` rather than the persisted volume compose gives it, and `goaws` answers under the account id baked into its image, `100010001000`, not the `000000000000` compose configures. A topic ARN copied from `env/.env` into a CI job will not resolve for that reason.
- **`goaws` can crash in the middle of a job.** It reads some of its topic and queue maps without a lock, so calls that arrive together can stop the process with `fatal error: concurrent map ...`. Later SNS / SQS calls then fail, and tests can end with `context deadline exceeded` whatever the change was. When a job that uses `goaws` fails, its `Check whether goaws crashed` step looks for that line and reports one of three results: found, not found, or unknown because the log could not be read. On a `goaws crashed` error, first check that nothing failed for another reason, then re-run the failed jobs with `gh run rerun <run-id> --failed`, or with *Re-run failed jobs* on the run page. In a repository created from the template, rerun CI Gate after they pass if it had already failed (see [Required checks report on every pull request](#required-checks-report-on-every-pull-request)). The step never prints the log and does not change the result of the job. It does not run in a cancelled job, which includes one that reached its time limit.
- **A job that boots the real server with Realtime Delivery wired runs `go run ./cmd/ realtime-init` first.** The one-shot creates the tables and topic the startup probe expects. When verifying that the server boots without the wiring, leave those resources uninitialized so they cannot mask a leftover dependency.
- **The docs auto-PR uses a GitHub App token.** When a workflow opens or updates a pull request with `GITHUB_TOKEN`, GitHub [holds its workflow runs until someone with write access approves them](https://docs.github.com/en/actions/concepts/security/github_token). With an app token they start on their own. The docs updater mints an installation token limited to pushing its update branch and opening the pull request.
- Graphify Extract runs manually because it invokes a model. The job timeout bounds extraction without cutting it off after a fixed number of model turns.
- Graphify Extract Smoke runs separately from full extraction. It checks one Claude subagent extraction, the reading check described below, and cache reload with the locked Graphify version. The job requires `CLAUDE_CODE_TOKEN` and emits counts without publishing graph artifacts or an execution transcript.
- Graphify Sync and Extract serialize updates on the same branch. Each successful publishing
  attempt supplies a reader bundle and a regeneration seed for 90 days. The reader bundle
  contains the graph, export metadata, and provenance. The seed also carries the manifest
  and the pinned semantic cache. The artifact name includes the run attempt so reruns leave
  earlier attempts intact. Consumers select an artifact from a successful run for the chosen
  branch. A manual Sync can regenerate structure without a model after artifacts expire.
  When the extraction-prompt pin changes, neither Sync nor Extract reuses the older seed: Sync,
  push-triggered included, regenerates structure, and Extract starts from structure and extracts
  every document. Extract cannot start past the run-search limit, so dispatch Sync first in that
  case.
  GitHub keeps one waiting run per branch in this group. If a later push replaces a queued manual
  Extract, dispatch Extract again after the pending Sync completes.
- Graphify Extract measures pending documents and fingerprints the semantic cache before and after
  extraction. A run with pending documents remaining cannot publish a new shared artifact.
- **Graphify Extract verifies that every document was read, not that the model says so.** A subagent
  reports its own coverage and can claim a file it read only in part. The workflow lists the
  documents before the model starts, and afterwards `scripts/agent/graphify-coverage` compares the lines
  each subagent received from its Read calls with the files. One subagent has to have received every
  line of a document. A single unread line fails the run before anything is published, and the job
  summary names the cost, the documents, and the missing lines, never their content. Only the results
  of Read count, so a document read through a shell or by the main agent is reported as unread. The
  prompt therefore sends every document to a subagent that has only Read and Write. An empty list
  passes, unless a subagent read a document anyway, which means the list was wrong. A later step
  fails the run if a tracked file changed, because the comparison uses the files as they are then.
- Both extraction workflows pass `github.token` to `claude-code-action`, so they do not need
  `id-token: write`. Their allowlist names only the Anthropic hosts used for installation and
  inference, and optional traffic is turned off.
- All deployment workflows require their target branch (`production` / `staging` / `develop`) to be branch-protected; merges must flow through PR review.
- Security scan triggers are defined per tool in the Security Trigger Matrix above; if a high-severity CodeQL or Trivy finding appears, the corresponding branch-protection rule blocks merge.
- `trivy-fs.yaml` and `osv-scanner.yaml` never fail a check: every finding, fixed or not, is written to code scanning and to the PR comment, and the blocking verdict is left to the release gates described above, so a promotion cannot silently ship a known vulnerability while an ordinary PR is not held hostage to one it did not introduce.
- `trufflehog.yaml` reports only *verified* secrets and never writes a raw secret value into the job log, the PR comment, or an artifact; gitleaks covers the regex-based side with `--redact`.
- **A job that comments on a PR is passed no secret.** Secret masking only covers the path where the runner captures job output for the log; bytes a step wrote to a file with `tee` never pass through it, and `upsert-pr-comment` reads its body from exactly such a file. A value that looks masked in the log therefore lands raw in a public comment. No inspection step currently receives a secret, and `make actions-comment-secret-lint` keeps it that way by failing when a job using the action is passed anything other than `GITHUB_TOKEN`. Needing a secret in an inspection step means splitting it into a job that does not comment. The check reads direct `secrets` references only, so routing one through `needs.<job>.outputs` would evade it — the rule, not the linter, is what holds.
- **`upsert-pr-comment` matches its own comment on a bot author and a leading marker.** Anyone can post a comment carrying the marker on a public repository, and every workflow here comments under the same bot, so neither the marker nor the author identifies a comment on its own: a pull-request author who gets one workflow to echo another's marker into its log would otherwise steer that other workflow onto the wrong comment. A body the action wrote always opens with the marker, which a planted one never does. `github-token` must consequently be a token that posts as a bot — `GITHUB_TOKEN` or a GitHub App token; a PAT posts as a user, whose comment the action would never find, leaving a new comment on every run.
- Exceptions to zizmor's audits live in `.github/zizmor.yml`. `ignore` there is file-scoped on purpose, so a new workflow hitting the same audit is still reported. Only a `high` finding fails the gate (`ZIZMOR_GATE_SEVERITY` in `.makefiles/security/zizmor.mk`); a lower one is in the SARIF uploaded to code scanning. Entries are removed as the underlying finding is fixed rather than kept as a permanent allowlist. One audit, `self-repository`, is disabled as a whole; its entry says why and when to remove it.
- **An expression interpolated into a `run:` body is code, and only zizmor sees that.** `${{ }}` is substituted before the shell parses anything, so an unquoted `github.event.*` value ends the command and starts the attacker's. The shellcheck-based gates are structurally blind to this — see the `actions-shellcheck/` row in [`scripts/workflow/README.md`](../../scripts/workflow/README.md) for why. zizmor's `template-injection` audit judges the interpolation site instead and grades it by whether the expression's origin is attacker-controllable, which is why `make actions-zizmor` is a target of its own rather than part of `make actions-lint`. Bind the expression to an `env:` entry and read `"$VAR"` in the shell, where the value arrives as data.
- GitHub disables scheduled workflows automatically after 60 days without a commit, and it does so silently. Keeping them alive is out of scope for this template — no keepalive job is provided — so a repository that goes quiet should expect to re-enable them from the Actions tab.
- A repository created from a template starts with every workflow in `disabled_fork` state, where nothing runs at all. `make enable-workflows` enumerates and enables them; it is idempotent and safe to re-run.
- **`claude.yaml` authorization.** Who may invoke Claude is decided by the action's own write-permission check, not by an allowlist in the workflow. Both alternatives break under forking: a hardcoded list of accounts locks a fork owner out of their own repository, and a repository variable holding that list is never inherited by a fork, so it resolves empty and nobody can invoke anything. A permission check resolves against whichever repository the workflow runs in and therefore needs no configuration to be correct anywhere. Two inputs would undo this and are deliberately left unset: `allowed_non_write_users` bypasses the check outright, and `allowed_bots` admits Apps that need neither installation nor write access. The workflow's own `if:` reads only the `github` context, so no comment starts a runner; it grants no authority. Restricting *who* cannot address prompt injection carried in a fork pull request — the invoker is trusted, the diff Claude reads is not — which is why `contents` stays read-only.
- `.spectral.yaml` suppresses in two ways, and every entry carries the ADR or implementation that justifies it. A rule that does not fit this API is `off` as a whole, so nothing it would find is reported. A single accepted finding is scoped to its JSON pointer, so the rule keeps its own severity everywhere else. `.trivyignore.yaml` has only the second kind: each entry names its paths, so a new file hitting the same check is not covered by it. What fails a check stays with each gate: an `error` for Spectral, and the severity each Trivy gate sets.
- `fuzz.yaml` is scheduled rather than run per PR: a fuzz run explores a random corpus, so gating a merge on it would make the verdict depend on a coin flip. Crash reproducers are committed under `testdata/fuzz/` and replay as ordinary regression tests.

### PR comment fencing

**A fence around attacker-controlled text is sized from that text, never fixed.** `upsert-pr-comment` computes its fence as one backtick longer than the longest run in the body, but only on the `details-summary` path; without that input the body is passed through untouched, because several callers write Markdown — headings, tables, their own `<details>` — that is meant to render. A caller on that path which fences part of its body itself therefore owns the fence, and a fixed three-backtick one is closable by any body that reproduces source lines: a linter quoting a file the pull-request author wrote lands three backticks inside the block, and everything after renders as live Markdown under the bot's name. `sql-lint.yaml` builds its fences this way and sizes each from its own log; `capability-diff.yaml` leaves fencing to the action and wraps only its step summary. Callers must also keep each body under the action's `max-length`, which is applied *before* fencing — a body trimmed there loses its closing fence. `make actions-comment-fence-lint` covers the three parts that are mechanically decidable — no literal fence is emitted from a `run:` block, the duplicated `fence_for` helpers stay identical, and no pass-through workflow interpolates a value into an inline code span — but whether a body is attacker-controlled is not, so the rule is what holds.

**The same rule covers inline code spans, which are just fences of length one.** A single backtick in the interpolated value closes the span, and the rest of the line reverts to live Markdown. A path is the case that bites: the only bytes it cannot hold are NUL and `/`, so backticks, `@`, and link syntax are all available, and a filename lifted straight out of `git diff --name-only` reaches the comment unaltered — `core.quotePath` escapes non-ASCII and control characters, not these. A pass-through caller therefore puts no repository-derived path in a span and none in bare Markdown either; it fences the whole list at a length taken from the list, exactly as above. `sync-versions-check.yaml` emits its file list that way, and so does `scripts/workflow/gen-diff-report`, which writes the comment of the three `gen-*-artifacts-check.yaml` workflows. Where a body must keep rendering, fencing all of it is not available: `image-scan.yaml` opens its SBOM summary with a heading and a bold label, because that body is an inventory a reviewer reads rather than a log. There the template stays literal Markdown and every value is sized from itself instead — a scalar goes into a span one backtick longer than its own longest run, padded with the space CommonMark strips back off so that a value may begin or end with a backtick; a list is fenced from the list exactly as above; and a digest is matched against `^[0-9a-f]{64}$` and dropped to `unknown` when it does not fit. An SBOM string, unlike a path, is bounded by nothing, so a long run is elided and each value capped before the fence is sized — and the cap is what the whole scheme rests on, because the `max-length` trim that costs a fence its closing line costs a span its closing delimiter just the same, and an unclosed span hands the rest of the body back to live Markdown. Every contributor to that body is therefore bounded so their sum stays inside the cap. The linter keeps a file-scoped exclusion mechanism for a body not yet on one of these paths, on the same terms as `.github/zizmor.yml` — an entry names the issue tracking it and goes away when that finding is fixed, never a permanent allowlist. The check cannot see a span built through a variable or assembled by `jq`, so here too the rule outruns the linter. It reads the `details-summary` *value*, not just the key, because the action falls back to passing the body through when that input is empty — so `details-summary` must be a static non-empty string; an expression that could evaluate to empty is treated as pass-through and gets checked.

### Mise setup

Every workflow that needs a mise-managed tool uses [`.github/actions/setup-mise`](../actions/setup-mise/action.yaml). The action downloads the pinned mise binary to a file with retries, caches that binary by its version and digest when `cache-enabled` is true (the default), and verifies its SHA256 before every execution. A cache entry is never trusted merely because it was restored: a mismatch is discarded and downloaded again, and a second mismatch fails the job.

The action installs the caller's optional `tools` input after the binary passes verification. Tool versions remain in [`mise.toml`](../../mise.toml); callers pass only the backend-qualified tool specifications they need. `make actions-mise-pin-lint` runs as part of Actions Lint and rejects a mismatch between the action's version, digest, and cache key. When updating mise itself, obtain the checksum from the release's `SHASUMS256.txt` and update all three values together.

### Cache safety

**Cache safety.** Caches are branch-scoped — a run restores only its own ref's cache, the default branch's and, for a pull request, its base branch's — so a pull-request run cannot write a cache that a later `release/*` push restores. Caching stays enabled on ordinary CI workflows. The `generate-docs`, `deploy-app` build, `graphify-sync`, and `govulncheck` jobs produce published output or hold a token that can write PR comments, so they disable `setup-go` caching. `graphify-sync` and `govulncheck` also pass `cache-enabled: false` to `setup-mise`; the other two jobs do not call it. The `deploy-app` build disables Buildx binary caching and omits BuildKit's GitHub Actions cache inputs. Their dependencies and build layers are fetched or rebuilt on each run. Poisoning becomes possible when untrusted PR code executes in a trusted scope while a cache is saved: `pull_request_target` and `workflow_run` run in the base ref's scope, so a workflow that checks out the PR head there would leave its cache exactly where privileged runs read it. Never combine those two; a workflow that must handle untrusted code keeps caching off. Where mise caching stays enabled, the binary is verified against its pinned SHA256 before it executes, so a lower-privileged workflow cannot turn a restored binary into executable input for a job that holds `security-events: write`.

**The Go Test cache is saved on the base branch only.** `go-test-cache-warm.yaml` runs on a push to `release/*` or `epic/*` and saves the compiled packages. `go-test.yaml` restores that entry and never saves one. The entry has its own key, apart from the one `setup-go` uses: jobs with `setup-go` caching on share one key as long as their dependencies are the same, so whichever ends first decides its contents, and that is usually a job that compiles little.

- **When it saves.** The key holds the branch, the hash of `go.mod` and `go.sum`, and the UTC date of the run. A run saves only when that key does not exist yet, so a branch saves about once a day and again when its dependencies change.
- **What Go Test restores.** An entry of the pull request's base branch, or else one of the default branch. On either branch, an entry with the same dependencies comes first, then the newest one.
- **What makes an entry usable.** Go reuses a compiled package only when the arguments are the same. Both targets, `make go-test-cover-ci` and `make go-test-warm-ci`, therefore take their command from one variable in `.makefiles/go/test.mk`.
- **When there is no entry.** Go Test compiles from scratch, and it does the same when a restore fails or takes more than three minutes: files left half way are discarded first. The verdict does not change; the run only takes longer. A failed warm run blocks no pull request.

**The daily Go Cooldown run leaves the entry that `setup-go` shares.** The key follows `go.mod` and the runner image, and a successful job with `setup-go` caching on tries to save when it could restore no entry for its key. Without one on the base or the default branch, every pull request saves its own, and those can fill the repository's cache limit, which evicts entries that are still in use. The scheduled run saves that one entry on the default branch.

- **When there is none.** From a change of `go.mod` until the next successful scheduled run, pull requests save their own. A run that fails, on an expired bypass for example, saves nothing. After the fix, start Go Cooldown by hand on the default branch.
- **A base branch with another `go.mod`.** The schedule runs on the default branch only. Start Go Cooldown by hand on that base after its `go.mod` changes.
- **What it costs.** The entry holds only what that job downloads and compiles. Other jobs download the missing modules, and a later run of the same pull request compiles again what its own entry would have held.
- **Manual runs of Sample Removal Check neither restore nor save a `setup-go` cache.** Theirs would be about 800 MB, and one on a working branch would serve hardly any run but the later ones on that branch. <!-- sample-api:line -->
