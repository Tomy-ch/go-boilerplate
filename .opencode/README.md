# OpenCode project setup

[AGENTS.md](../AGENTS.md) governs this checkout. OpenCode V2 discovers
[`.claude/skills/`](../.claude/skills/) directly. The [Codex versions](../.codex/skills/)
are references for adapting workflows; don't register them as a second skill source
because duplicate IDs would replace the already-discovered definitions.

## Permissions and hooks

- [`opencode.jsonc`](opencode.jsonc) denies direct edits to agent instructions,
  generated artifacts, and the protected Make files. It denies the listed
  destructive Git and Make operations, asks for unlisted shell commands and
  access outside the checkout, and permits routine Git inspection, worktree
  creation, and branch switching. OpenCode checks
  paths and commands it recognizes; these rules are not a host filesystem
  sandbox. `AGENTS.md` still governs other operations and approvals.
  Use the built-in read and grep tools for source inspection. For shell
  inspection, `git diff --no-ext-diff --no-textconv -- <path>` and
  `rg --no-config -n -- <pattern> <path>` do not need approval. Generic
  `git diff`, `rg`, and `sed` still ask because their options can run helpers
  or write files.
  Routine Git and GitHub inspection, explicit staging and commit, supported
  push and PR creation forms, and CI reruns are preapproved at the tool level.
  Keep the separate workflow approvals in `commit` and `submit-pr`.
  Use `sh .codex/scripts/gh-read.sh api-get <path>` for preapproved REST reads.
  The wrapper fixes the method to `GET` and excludes sensitive endpoints.
  Credential-display commands and direct reads of local secret files covered
  by the policy are denied. Use the built-in read tool for the tracked
  `env/.env*` configuration templates. Shell readers with arbitrary file
  arguments are not preapproved. Git clean is allowed only in its exact
  dry-run forms; destructive forms remain denied.
  `~/.agents/COMMAND.md` is preapproved for reading; raw OpenCode logs still
  require confirmation.
- To preserve a worker's single `tmp/cluster-record.md` during cluster
  wind-down, run `sh .opencode/archive-cluster-record.sh` without arguments
  from the worker worktree root. It saves the record under
  `tmp/worktree-records/<worker-name>-<worktree-name>/` in the main checkout.
  It refuses symlinks and existing copies with different content, and reports
  success only after comparing the files.
  If `tmp/closed-loop` exists, follow the full record-preservation procedure.
  This command does not remove a worktree.
- The [repository plugin](plugins/repository/index.js) reports branch, checkout
  type, vendor, and DB-slot status to the model on prompts. It reuses the
  read-only [environment check](../.claude/scripts/session-start-env.sh).
- Before editing known files, use `governing_docs` with the target paths. It uses
  the shared [doc-router](../.agents/doc-router/doc-router.sh). The plugin also
  attaches pointers to existing edit-approval prompts and supplies the model
  with pointers on its next turn. It does not turn advisory routing into a new
  approval gate.
- OpenCode records its development windows in the shared closed-loop store.
  A top-level prompt opens a window, manual compaction rotates it, and archiving
  or deleting the session closes it. An idle turn, UI disconnect, and automatic
  compaction are not work boundaries. A missed event can leave an unclosed window.
  Existing `marks.sh` calls and Git hooks use `OPENCODE_SESSION_ID` to attach
  phase marks to the active window. For a concrete skill, documentation, tool,
  or workflow finding, use the local feedback-note procedure in
  [CODEX.md](../CODEX.md), with the same checkable evidence and publication
  constraints. OpenCode does not export transcripts or invoke the GitHub
  sender automatically.

Run `make ai-opencode-check` for permission examples, local Markdown references,
plugin hooks, shell syntax, and diff whitespace. Use `make ai-<target>` for
other local Make checks, subject to the
[documented exceptions](../.makefiles/README.md).
Before running Go tests or lint, consider the host load and concurrent agent
work, including your own parallel sessions. Prefer CI when other sessions are
active or the host is busy. If a local result is needed to proceed, use the
smallest relevant check as described in [AGENTS.md](../AGENTS.md).
For feature branch creation, use the existing fixed-argument wrapper:
`sh .codex/scripts/git-switch-new.sh feature/<name> origin/release/<version>`.
Resolve the base through the repository Git rules first. Use `submit-pr` to
confirm the destination and PR contents before using a preapproved push.

## Skills

Use `@skill-id` in a prompt or load the exact ID with the OpenCode `skill` tool.
`.opencode/skills/<id>/SKILL.md` takes precedence over the same ID in `.claude/skills/`.
Keep OpenCode-specific definitions here only where the workflow actually differs:

| Skill | OpenCode-specific behavior |
| --- | --- |
| [`tool-map`](skills/tool-map/SKILL.md) | Inventory project commands, skills, and agents and compare what OpenCode resolves. |
| [`manage-skill`](skills/manage-skill/SKILL.md) | Author OpenCode overrides and verify discovery and real invocation. |
| [`impl-review`](skills/impl-review/SKILL.md) | Run separate finder and verifier sessions with an approved model through the read-only [`impl-review-worker`](agents/impl-review-worker.md). |
| [`test-review`](skills/test-review/SKILL.md) | Run the five test lenses and independent verification without Claude's reviewer tools. |
| [`full-verify`](skills/full-verify/SKILL.md) | Use the shared resumable background runner or read-only OpenCode subagents for inline review. |
| [`sync-ai`](skills/sync-ai/SKILL.md) | Port one skill to OpenCode through the native authoring workflow. |
| [`cluster-bootstrap`](skills/cluster-bootstrap/SKILL.md), [`cluster-lead`](skills/cluster-lead/SKILL.md), [`cluster-worker`](skills/cluster-worker/SKILL.md) | Use OpenCode sessions in isolated worktrees with explicit owner authorization. |

## Running inherited skills

- Treat `/skill-id`, `$skill-id`, and `Skill` references to repository skills as
  calls to the OpenCode `skill` tool. Use the original definition's directory for
  bundled scripts and references.
- Use OpenCode's question tool or ask in chat at existing confirmation points.
  Read arguments and flags from the user's request when the source says `$ARGUMENTS`.
  Claude and Codex metadata and approval rules do not grant OpenCode permissions.
  If a workflow assumes an automatic hook, check the result explicitly when
  that hook did not run. Check the repository rules before installing anything.
- For `arch-check`, `back-prop`, `ddd-audit`, `verify-spec`, and `settle-comments`,
  map each named Claude worker to [`workflow-reader`](agents/workflow-reader.md)
  with one explicit assignment and its matching `.claude/agents/<id>.md` rubric.
  The main session gathers the diff, selected paths, and any deterministic tool
  results first; the worker cannot run shell or write. Preserve each workflow's
  concurrency, verdicts, documented fallbacks, and approval gates.
  For `settle-comments`, also pass its `references/audit-prompt.md`; that
  skill's audit rubric takes precedence over the agent's generic rubric.
- For `scaffold-domain`, `scaffold-usecase`, `scaffold-infra-db`, `scaffold-controller`,
  `scaffold-test`, and `scaffold-integration-test`, send the mandatory test-viewpoint
  assignment to `workflow-reader` before writing. For `scaffold-endpoint`, use the
  same reader for exploration and design proposals, in separate sessions. Use the
  repository's own workflow; no `feature-dev` plugin is needed for these phases.
- For `impl-issue`, use `workflow-reader` for planning research and independent
  plan review. The parent writes the plan and owns approvals and all edits.
  Resolve model IDs with OpenCode's model catalog and use the actual models
  required by the plan mode. OpenCode session metadata is the source for actual
  model/variant when available; keep unknown values unknown. Follow the repo's
  isolated worktree and slot procedure; a continuation must not reinitialize
  its database. When setting up or resuming, move the OpenCode session to the
  assigned worktree, then verify the session location before dispatching any
  workers. For implementation and test quality, invoke their separate OpenCode
  skills only as approved under `AGENTS.md`.
- Use an available OpenCode reviewer only if it satisfies the workflow's independence
  and model requirements. If the client cannot select the requested model or
  a required operation is unavailable, report the blocked step.

See the [OpenCode V2 skills documentation](https://opencode.ai/docs/skills/) for
discovery, precedence, and permissions.
