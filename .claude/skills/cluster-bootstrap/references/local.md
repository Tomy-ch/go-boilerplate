# What is specific to this repository (cluster)

The three cluster skills and their common references point here by section name. Every repository that uses them keeps a file
with the same section names, and a section with nothing to add says `無し`. The rules themselves stay with the documents that
own them; this file says which command, path or document plays each part here.

**Before any merge, read `.claude/skills/cluster-lead/references/local-merge.md`.** Here every batch needs the owner's answer first. The
merge steps in the common files do not show that step.
While this repository itself is being developed, *While this repository itself is developed* at the end of this file replaces parts of this. <!-- boilerplate-only:line -->

## Names

| What | Here |
| --- | --- |
| Abbreviation in window names | `gbp` |
| Command that returns the live release line | `make -s base-branch`. It considers `release/*` only. If it prints nothing, stop. During a hotfix do not use it; ask the owner for the base |
| Base of an existing PR | Its `baseRefName`. Moving a PR to another base is the owner's decision |
| Protected branch patterns | `.github/settings/branch-protection.json`: `release/**/*`, `hotfix/**/*`, `develop`, `staging`, `production` |
| Rulesets | The same file. It declares intent, not what GitHub enforces (`.github/settings/README.md`), so read the live state with `gh api repos/{owner}/{repo}/rulesets/<id>` and do not rely on GitHub to refuse a bad merge |
| What the declaration says | Merge commit or squash; approvals dismissed on push; code-owner review (`.github/CODEOWNERS`: lockfiles, pins, `go.mod`, `mise.toml` and the check declarations); every review thread resolved; `ci-gate` required; an up-to-date branch not required. It also asks for one approval and for approval of the last push; if it is applied as written, every PR waits for one |
| Approvals | A PR that touches a code-owned path can wait for an approval, which the owner gives. See on each PR whether it does |
| Merge method | `gh pr merge <PR> --merge --match-head-commit <SHA>`. The cluster does not squash |
| Commit message check | `commitlint.config.js` |
| Whether the common files are edited here | Yes, through `/manage-skill`, after the owner has seen the change. They are not kept the same as another repository's |

## AGENTS.md sections

| Name in the common files | Here |
| --- | --- |
| *Where you may stop* | The *Stop points* and *Trip-wires* below, and the closed list in `.claude/skills/impl-issue/SKILL.md` |
| *Stop points* | The list below |
| *Trip-wires* | The rows marked **Halt** in `.claude/skills/impl-issue/SKILL.md` Step 4: 1′, 2, 3 and 4. They reach the owner. The owner's answer to that event resumes the work, for that event only. A light finding under 4 follows the row for rejecting a finding, in the table of skill questions below. What no answer crosses is under *Owner's manual steps* |
| *Everything else* | A choice that matches neither list. The worker decides it and records it in the PR; a question with no answer that reaches the lead is the lead's to decide and show, only within this row and `/cluster-lead` §3. When it is unclear whether something matches a list, it does: raise it |
| *What to recommend* | *What to Recommend* |
| *Review arrangement* | *Review Phase Protocol* |
| *A response to review is itself unreviewed* | No section in `AGENTS.md`. The rule is in the common `references/review.md` of `/cluster-worker` |
| *Commands to use* | *Recommended Commands* |
| *Git conventions* | *Git Rules for AI Agents* |
| *Language* | *Language Rules for AI Agents* |
| *Protected documents* | *Protected Documentation*, which covers `AGENTS.md`. For ADRs and the other governing documents, see *Stop points* |

**Stop points.** Each reaches the owner every time, and none becomes a standing answer:

- A design, domain or policy decision, and two authorities that disagree about what may be changed (`AGENTS.md`, its second
  constraint and *Conflicting Authority*).
- An answer with a condition (「問題がなければ X」) whose condition fails. It approves nothing; ask the owner again before going on in any form.
- Editing `AGENTS.md`, or changing a governing document (`docs/rules.md`, `docs/architecture.md`, an ADR) to match code.
- A change outside *AI Modification Scope*, unless the owner approved the paths.
- Rebase, squash, force-push, and a push to an existing PR after an amend.
- The base during a hotfix, and moving a PR to another base.
- A plain link to another repository's issue or PR.
- Installing anything (*Installing Things*).
- Each merge batch. The owner approves the batch before the lead merges it. Only the owner makes an exception, in their own words
  and for what they name.
- Merging a PR that lacks an owner's decision it needed, or one whose base is not a `release/*` line. Approval of a batch does not
  cover either.
- Everything in *Promotion*.
- `make infra-down`, `make db-reinit` with an explicit `DB=`, and releasing a slot outside the owner's wind-down request.
- Anything `.claude/settings.json` denies.

**Plans that go to the owner.** The lead sends back a plan that has no list of checks, or whose list neither includes runtime
verification nor says why no HTTP path changes. The lead approves plans, but raises one to the owner when any of these holds:

1. `Files to touch` goes outside what *AI Modification Scope* permits without an explicit instruction.
2. It hits a trip-wire, a rejected plan-review finding included, or another point where `AGENTS.md` requires a human.
3. It adds a dependency, a tool or an architectural pattern.
4. It settles a design, domain or policy question that the issue left open, or adopts something the issue or an ADR rejected.

**While the owner is away, merge nothing.** Keep verifying and stacking, and prepare the batch question for their return.
「進めておいて」 alone approves neither a merge nor anything in *Stop points*. The only exception is the one
under *Stop points*: the owner's own words name what may merge. It covers what those words name and nothing wider, and only PRs that
pass every check of the merge queue. When it is unclear whether a PR is covered, hold it. Every row below that says "Stays with the owner", and every
standing-answer row the owner did not answer, also waits. The proxy decides none of them.

## Workspace

- **The ledger has two more sections**: 未決 (each question waiting for the owner, and what it blocks; remove it when answered) and
  直列の資源 (the holder and who is next). In the assignments section, record who approved each plan, with the date.
- When the work is a set of existing issues or PRs, show the owner the list before the first briefs, and ask whether automated PRs
  are in it.
- If the check of `tmp/` at the start of `/cluster-worker` fails, write nothing and tell the lead.
- Worktrees live at `<main checkout>/../go-boilerplate.worktrees/<name>`.
- Work that continues an existing PR uses the worktree that already holds its branch (`git worktree list`). Its plan and run record
  are in that worktree's `tmp/`.
- `vendor/` is untracked, and the post-checkout hook creates it. Confirm it with `test -d vendor`; if it is missing, run
  `go mod vendor` there.
- **Lease a database slot only right before the first step that uses a database**, with `make ai-slot-acquire`. It rebuilds the
  slot's databases from the branch's migrations, so do not run it because a session resumed. A second assignment in the same
  worktree leases again before its first such step.
- If `make ai-slot-acquire` fails, read the log of `make ai-slot-status` before retrying; the lease often succeeded.
- By default another worktree can reclaim a lease 1800 seconds after its last heartbeat. `make dev-up` renews it. After a long wait, compare
  `.gobp-db-slot` with the log of `make ai-slot-status`.
- **A worker here keeps one worktree across its assignments**, so `merge 済` normally says that the next assignment goes on in the same
  one, and the cleanup waits until no assignment is left for that window.
- **Removing a worktree** (step 4 of `/cluster-bootstrap` §4). After a merge, the lead removes a finished worktree that holds no slot
  (no `.gobp-db-slot`) without asking, once the PR reads `MERGED` and `git -C "<worktree>" log --oneline "origin/<line>..HEAD"`, after a
  fetch, prints nothing. One that holds a slot is removed only when the owner named it, because the removal releases the
  slot. When a wind-down request leaves the targets unclear, settle them with the owner first.

  ```sh
  git -C "<worktree>" status --short
  git -C "<worktree>" status --short --ignored
  git -C "<worktree>" for-each-ref --contains HEAD --count=1
  make -C "<worktree>" ai-slot-release
  ```

  - Run the last line only when the first prints nothing, the second matches the worker's report, and the third prints a ref.
    It stops the app, frees the slot and removes the worktree, so no `git worktree remove` follows.
  - It frees the slot before git can refuse the removal. Do not use `--force`; return a worktree that is not clean to its worker.
  - When the PR is still open (a cluster that shrinks), the worker's check is that `git log --oneline HEAD --not --remotes=origin`
    prints nothing.
  - Local branches stay, because deleting them is denied to agents. Give the owner the list of those whose PR is `MERGED`.
- Deleting a remote branch by push is denied to agents. Hand it to the owner. When
  `gh api repos/{owner}/{repo} --jq .delete_branch_on_merge` prints `true`, GitHub deletes the head branch at the merge.
- The slot pool is described in `docs/maintenance/db-worktree-pool.md`.

## Checks and load

- **Checks run on CI's compute, as a rule. This takes precedence over what any skill or document says about when to run a check**,
  because the load on this machine multiplies with every worker. What still runs locally is the list of `/cluster-worker` §6. Its forms
  here: the four hooks below, code generation (`make gen-*`), runtime verification, `gofmt` or the pinned `gofumpt` on the files you
  changed, and `go build` / `go vet` on the packages you changed.
- **The number of PRs that run CI at the same time is limited to the number of workers, but never below 3 or above 5.** The runners are shared, so more PRs only make every one of them wait longer. The PR
  whose CI started first keeps its place, and the lead stops the later ones with a command until a place is free. Only the lead
  stops and resumes. The procedure is in `.claude/skills/cluster-lead/references/local-merge.md` §6.
- **That limit is per cluster, and it limits running CI, not PRs.** Clusters in other repositories have their own limit and are not
  counted here. Any number of draft PRs may be open: a worker opens one or pushes without waiting for a free place, and the lead stops
  its CI at once when it exceeds the limit.
- **Call make targets as `make ai-<target>`.** Nothing is printed on success, and the output is in `tmp/ai-logs/<target>.txt`. On
  failure, read the log the command names. The targets to call bare are the closed list in `AGENTS.md`, *Recommended Commands*.
- Run a tool through its make target, not directly on the host (`docs/rules.md`, *Toolchain Execution Rules*).
- **Do not run the Go lint or tests locally, whatever the load**, not even the one run that `/cluster-worker` §6 allows for a failure
  CI reported. CI runs them. `make -s load-status` shows the load band, which no longer decides this.
- The local checks are four: `commitlint` on every commit, and on a push the secret scan plus, when the push touches workflows, the
  action-pin and egress checks. Every other check runs in CI (ADR-0089 (local-hooks-irreversible-only)).
- One heavy job at a time per window, subagents included.
- **Never push with `--no-verify`.** The lead may approve excluding
  one hook stage for one push, never the secret scan; write the reason in the PR.
- Commits run the hooks. Do not put `--no-verify` on any commit, merge commits included. `/commit` has no verification step at the end.
- The declared required check is `ci-gate`, but its green is not the verdict. `make ci-verdict PR=<n>` decides whether the checks that
  `.github/settings/checks.json` declares for the changed files succeeded, and `merge 可` needs it to pass.
  Name the checks the diff should have started and confirm that each ran. After one workflow is rerun, rerun CI Gate as well.
- The rule for a cancelled sibling run covers runs of the CI Gate workflow only (`.github/workflows/ci-gate.yaml`). Editing a PR
  starts it too, and it cancels its older run. A cancelled row of any other workflow sends the PR back, except when the lead stopped
  the PR: its checks are then cancelled on purpose, and they count only after the lead resumed them.
- Workflows that use `.github/actions/upsert-pr-comment` write findings in PR comments: `trivy-fs`, `trivy-config`, `osv-scanner`,
  `grype`, `image-scan`, `checkov`, `opengrep`, `zizmor`, `devskim`, `openapi-security`, `vulnerability-check`, `trufflehog`,
  `secret-scan`, `sonarqube`, `capability-diff` and others. Read the comments even when the checks are green.
- **Runtime verification is a merge gate when an HTTP path changed** (`/impl-issue` Step 8). The PR says which requests were made,
  which of that step's two alternatives was taken, or that no HTTP path changed. If it says none of these, send it back. For an automated PR,
  see `.claude/skills/cluster-lead/references/local-merge.md` §2.
- An open review thread blocks the merge. The worker answers it, and the worker or the lead resolves it only once the answer
  settles it:

  ```sh
  gh api graphql -f query='mutation{resolveReviewThread(input:{threadId:"<id>"}){thread{isResolved}}}'
  ```

- Run helper scripts with `python3 -I`, using the `python3` that `mise.toml` pins. `/usr/bin/python3` can be an older version.

## Serial resources

Only one window may use each at a time. **A worker touches none of these until the lead gives it the turn**, and asks first when it
finds that it needs one. The lead records the holder and the order, and writes in line 5 of the first brief the turns and the open
questions of the issue, with who decides each.

| Resource | Why |
| --- | --- |
| Adding a migration | Two branches can take the same number in files with different names, and git merges both. Take the base in, then choose the number |
| DML under `database/dml/` | `database/gen/*.gen.sql` is a concatenation and goes stale on a clean merge |
| `openapi/` | One edited line regenerates the bundle, the embedded spec and the HTML |
| Append-only tables: the ADR index, the glossary, the pattern ledger | Both sides can claim the same number or term |
| `mise.toml` and the pin lockfiles | Versions propagate to many files |
| Running `make outbox-relay` | Every checkout shares one queue |

## Rows added to the standing answers

Three rules of `.claude/skills/cluster-bootstrap/references/stricter-rules.md` are in force here: *Merge*, *Plans* and *Closing
finished issues*. The others are not.

| Skill and step | Question | Handling in the cluster |
| --- | --- | --- |
| *Merge* (stricter rule) | Each batch | In force. The owner approves each batch in the lead's window, and nothing merges while the owner is away, except what the owner's own words named (*Stop points*) |
| *Plans* (stricter rule) | Which plans the lead may approve | In force. The lead approves a plan that meets none of the four conditions under *Plans that go to the owner*. Every other plan goes to the owner |
| Runtime verification | Destructive requests, against the worker's own slot only | Standing answer if the owner gave it. Otherwise stays with the owner |
| `/impl-issue` Step 0 | The number of issues to be filed under `issues` × `file` | Stays with the owner |
| `/impl-issue` Step 2 | The assignment names a release line other than the resolved one | Stays with the owner |
| `/impl-issue` Step 8 | Runtime verification cannot run | The lead chooses between the two alternatives of that step |
| `/impl-issue` Step 8 | Runtime verification failed | The worker fixes it. If the fix changes the plan, it stays with the owner. Nothing waives the check |
| Review | Skipping a review on a change that is not small | Stays with the owner, with the estimated return of each skill |
| Review | Rejecting a finding, or fixing it another way than proposed | Stays with the owner (trip-wire 4), unless the owner left light findings to the lead for this cluster. A finding of medium weight or above, and any security finding, always stays with the owner |
| `/impl-review` | Inline comments on the PR | Standing answer: post them |
| `/settle-comments` | A move that writes to a document | Stays with the owner |
| `/resolve-merge` | A conflict in implementation code it hands back | The lead, when both sides' intent plainly survives. Otherwise stays with the owner |
| `/resolve-merge` | A key both sides added, or renumbering an ADR | Stays with the owner |
| `/submit-pr` | Setting a Development link in the sidebar | Stays with the owner. The PR proceeds with the link reported as pending |
| *Closing finished issues* (stricter rule) | Closing an issue that triage found already done | In force. The lead puts it to the owner with the grounds |
| Pre-push hook | Excluding one stage for one push | The lead. `secret-scan` and `secret-scan-push` are never excluded |
| `/submit-pr`, the review gate before the push | A draft opened before the reviews | Standing answer: decline, and say that the reviews are still to come. They finish before `merge 可` |
| Automated PRs | Skipping the reviews and the runtime verification | Stays with the owner. The batch question asks for it by PR number |
| Triage results | Transferring an issue to another repository | Stays with the owner |

## Reviews

- Codex: 有り. Codex reviews the plan, the implementation and the tests. The lead gives the model and the effort in the first brief.
- The draft PR may be opened before the reviews (`.claude/skills/cluster-worker/references/local-work.md` §4). Both reviews are finished
  before `merge 可`.
- The boundaries that make a change `高` are layer boundaries, aggregate boundaries, authentication and authorization, and the public
  API contract.
- Before editing a skill to take in know-how, the lead shows the owner the items and the list of files, and gets approval. It goes
  into the ledger as the approved plan.
- The option to see the full text first applies to every governing document, not only to ADRs.
- The test policy is `docs/testing-conventions.md` and the Test Strategy of the README nearest to the code.
- `/test-review` reads Go tests only. When the changed tests are in another language, write 「対象なし（Go のテストの変更が無い）」, have `/impl-review` check
  whether they would catch a regression, and say so in the PR.
- The check `/manage-skill` owns is `make ai-md-skill-lint`. The Markdown and reference checks are `make ai-md-lint` and
  `make ai-md-doc-ref-lint`.

## Checks on the stacked tree

Run the rows that match what the queue contains.

| The queue contains | Run |
| --- | --- |
| Migrations | `make ai-check-migration-up-version ai-check-migration-down-version ai-check-migration-up-gap ai-check-migration-down-gap` |
| DML, `openapi/`, interfaces with mocks, `mise.toml` | The regeneration in `/resolve-merge` Step 4 |
| Workflow or image pins | `make ai-pin-actions-check ai-pin-images-check`, and `make ai-egress-check` for workflows |
| Markdown, skills, ADRs | `make ai-md-doc-ref-lint ai-md-skill-lint` |
| Go in the same packages | `go build` and `go vet` on those packages |

`git status --short` must then print nothing. A diff means that the line would carry a stale artifact after a clean merge: take the
later PR out of the batch. Build the tree as a detached worktree: neither `git merge` nor `git status` works in a `git archive` copy.
Do not lease a slot for the stacked tree and never push from it.

## Lines added to the merge report

Every report carries these lines:

```text
手元で走らせていない検査: <CI に任せたもの。無ければ「無し」>
実行時の検証: <叩いた経路と結果 | integration test で代替 | HTTP の経路に変更なし>
未解決の thread: <数>
生成物・直列の資源: <再生成したもの、持っている順番。無ければ「無し」>
issue の紐付け: <確認済み | 保留（理由）>
```

## Steps added to the cleanup

The worker, before its report:

1. Close this session's window and send the observations. Closed windows sit in the clone's git common directory, so another checkout
   can still send them. What goes with this worktree is its own `tmp/closed-loop/`, the marks a sandbox left there. The command can
   exit 0 with nothing sent, so judge by that directory and not by the log. Do not install a missing runner.

   ```sh
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

If `tmp/closed-loop/` still holds staged marks after the send, copy it beside the other records, confirm the copy with `diff -r`, and
say so in the report. It is a record, not a tool workspace, so `保存対象なし` may not be
reported while it is there.

The docker resources are those of the app's compose project: `gobp-wt-<slot>`, or `gobp-app-<worktree>` without a slot. Run `make
ai-serve-stop` when the runtime verification is over, while the slot is still leased and at the latest before `merge 可`: it
removes the containers and the network. `make ai-slot-release`, which the lead runs, removes the images built for that project. Do
not delete a volume, and leave everything of `gobp-shared`.

The lead follows *Workspace* to remove the worktree. Before the owner removes the lead's own worktree, the lead copies the ledger
to `tmp/worktree-records/` in the main checkout and confirms the copy with `diff`.

## Stamp after the merge

The worker stamps the merge, only if this same window opened the PR:

```sh
.agents/closed-loop/marks.sh --list | grep -q '^prOpenedAt ' && .agents/closed-loop/marks.sh mergedAt || true
```

`/clear`, a manual `/compact` and the end of a session close the observation window; automatic compaction does not (ADR-0010,
`docs/adr/0010-development-window-as-feedback-unit.md`). So do not ask for a manual `/compact` between opening the PR and its merge.

## Owner's manual steps

- Everything in *Promotion*.
- Anything `.claude/settings.json` denies, such as deleting branches, `make apply-branch-protection` and the migrate-down targets.
- GitHub settings, and Development links in the sidebar.
- `make infra-down`, `make db-reinit` with an explicit `DB=`, and releasing a slot outside the wind-down request.
- Installing a tool. Approval of a plan that adds one covers the declaration only. The lead asks for the installation separately,
  naming the command, and the owner runs it unless the answer says otherwise.
- Changing permissions in `.claude/settings.json`. The lead edits on the owner's words given in the lead's own window. A
  worker edits only when the `委任` text of its window names this file.
- Editing `AGENTS.md` or `CLAUDE.md`. The same, and the owner's words must name the change. A forwarded answer is not enough for a
  window whose `委任` text does not name the file.
- Nothing covers hand-editing a generated file, not even the owner's answer: regenerate it.
- Opening and closing windows, and removing the lead's own worktree.

The lead does the read-only checks first. It then hands over one line that works in any shell, with temporary variables behind
`env`, and says where to run it, what success looks like and what to send back.

## Promotion

- **Tags, release lines, release notes and PRs to `develop`, `staging` or `production` are the owner's. None of them is delegated.**
- The lead may report what has merged since the last tag and what is open. To know whether a release is running, ask the owner.
- Once the owner starts a release, merge nothing until the owner says it is done and `make -s base-branch` names the next line.
- When a new line opens, list the open PRs on the old one and ask which move. After the owner decides, each worker merges the new
  line into its branch. Confirm with `make ci-verdict`, which counts only runs created after the base changed,
  and a push or closing and reopening the PR starts new ones (`.github/workflows/README.md`).

## Environment

- All checkouts share one set of infrastructure, the compose project `gobp-shared`. Do not stop it, prune docker resources, pass
  `DB=` to a database target, or run bare `docker compose`.
- When a merge changes a definition of that infrastructure (an image pin, a mounted file), it does not take effect by itself.
  Restarting interrupts every checkout, so propose a time to the owner.
- An unrelated package that fails with `failed to ping DB` usually means load. Confirm that before reporting a defect
  (`docs/maintenance/db-worktree-pool.md`, *Caveats*).
- A missing tool, or one whose version differs from the declaration, is a finding to report. Do not install it.
- After a temporary change to repository settings, compare the live ruleset with `.github/settings/branch-protection.json` before the
  next merge. The two can already differ, so record the live state before the change as well.

## Files to regenerate

- The table in `/resolve-merge` Step 2 is the source: `make gen-api`, `make gen-query`, `make merge-dml` with `make gen-sqlc`,
  `make sync-versions`, and `make pin-actions-resolve` or `make pin-images-resolve` followed by the matching `-apply`. Never merge a
  generated file or a pin lockfile by hand.
- Regenerate after a clean merge too (`/resolve-merge` Step 4).
- For a Dependabot PR that conflicts or fails, comment `@dependabot rebase` or `@dependabot recreate`. If that does not clear it,
  close the PR and report it to the owner. Do not fix it by hand.

## Public-text patterns

| Forbidden | Pattern to search with | Where it applies | Exempt | Why |
| --- | --- | --- | --- | --- |
| The role word for the lead | `統括` | The text of PRs, issues and commits; added lines | PRs that change the cluster skills | An internal role |
| The names of the cluster skills | `cluster-[blw][a-z]+` | The same | The same | The same |
| Window names | `worker ?[0-9]+` | The same | The same. `worker` without a number is a component of this repository and is allowed | Addresses, not records |
| Session names and IDs | `session_[A-Za-z0-9]+\|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-` | The text of PRs, issues and commits | UUIDs that are not sessions | Addresses, not records |
| Tokens | `gh[pousr]_[A-Za-z0-9]{20}\|github_pat_\|AKIA[0-9A-Z]{16}\|-----BEGIN` | The same | None | The secret scans do not read the text of a PR |
| Home directory paths (macOS) | `/Users/` | The same | None | They identify a person or a machine |
| Home directory paths (Linux) | `/home/` | The same | A path inside a container image | The same |
| A plain link to another repository's issue or PR | `https://github\.com/[^/\s]+/[^/\s]+/[ip][a-z]+/[0-9]+` | The same | This repository's own issues and PRs | It posts a public cross-reference that cannot be removed. Use `redirect.github.com` |

In a pattern, `\|` is how the table writes `|`. Do not write that the owner approved something they did not see.

## Local files

| File | Contents |
| --- | --- |
| `.claude/skills/cluster-lead/references/local-merge.md` | Matching a PR to its holder and its files, automated PRs, what follows a merge, the questions to ask before the owner leaves (lead) |
| `.claude/skills/cluster-worker/references/local-work.md` | Continuing an existing PR, an assignment with no issue, a second assignment in the same worktree (worker) |

<!-- boilerplate-only:begin -->
## While this repository itself is developed

This section is in force only while one owner develops this repository itself. Setup removes it, and the stricter rules above then
apply as written. Where it differs from another section of this file or from
`.claude/skills/cluster-lead/references/local-merge.md`, this section wins. What it does not name stays in force.

- **The rules *Merge*, *Plans* and *Closing finished issues* are not in force**, and neither is "Each merge batch" of *Stop
  points*. The defaults of the three cluster skills apply instead: the lead merges a PR that passed every check of the merge queue,
  approves every plan short of a stop point, and closes an issue that triage found already done.
- **The owner answers once per cluster** whether workers push and open PRs and whether the lead merges. The ledger holds the
  answer. Until it does, ask for each batch.
- **These still reach the owner every time**, and the answer on merging covers none of them: a design, domain or policy decision; a
  change to a protected or governing document; a new dependency; a release; an operation that cannot be undone; leaving a security
  finding unfixed; and every item of *Stop points* that this section does not lift.
- **A finding of medium weight that is not about security** may be left unfixed by the lead, but only when a model other than the
  one that raised it judged that it need not be fixed. Write the finding and the reason in the PR. When the two disagree, or
  no other model judged it, ask the owner.
- **The checks and the reviews before a merge do not shrink.** After a batch, report to the owner what merged with the heads, how the
  behavior changed, and which findings were left unfixed.
- **While the owner is away**, "While the owner is away, merge nothing" does not apply.
  `.claude/skills/cluster-lead/references/decisions-and-owner.md` §4 does. When the owner left the running to the lead, the answer
  the owner gave on merging stays valid during the absence, within the same limits. Everything that §4 holds for the owner's return
  waits, and only that one item stops.
<!-- boilerplate-only:end -->
