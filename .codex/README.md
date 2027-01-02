# `.codex/` — Codex configuration for this repository

This directory contains the Codex configuration distributed with the repository: project defaults,
reusable skills, read-only agent roles, and the spec templates used by scaffold and validation
workflows. A trusted clone receives the same repository-level development workflow without receiving
any personal credentials or account settings.

## Relationship to `AGENTS.md`

[`AGENTS.md`](../AGENTS.md) is the human-maintained operational contract. It defines what an agent may
change, protected targets, architecture boundaries, Git rules, and validation expectations. Read it
before using or modifying this directory.

Current Codex CLI versions load project configuration, hooks, and command rules from trusted
`.codex/` layers. User settings, command-line overrides, and managed requirements also affect
the session. Start a new session in the checkout and use `/status` to check the active approval
policy, sandbox, and writable roots. See [Codex configuration](https://developers.openai.com/codex/config-basic)
for trust and precedence.

Use `codex execpolicy check` to verify command arguments against explicit rule files. Check both
an allowed and a prohibited invocation when you change a rule. The checker evaluates the files
you pass. Session trust and managed requirements are evaluated separately.

```sh
codex execpolicy check --rules .codex/rules/routine-approvals.rules --rules .codex/rules/local-safety.rules -- sh .codex/scripts/git-switch-new.sh feature/example
codex execpolicy check --rules .codex/rules/routine-approvals.rules --rules .codex/rules/local-safety.rules -- git switch --discard-changes feature/example
```

## Layout

| Path | Purpose |
| --- | --- |
| `config.toml` | Project defaults for a trusted checkout, including sandbox policy, approval policy, and enabled capabilities. |
| `hooks.json` | Project hooks. The doc-router hook sends `apply_patch` paths to the shared router, which names the documents governing them. |
| `skills/<name>/` | Reusable workflows. Each skill has an English-canonical `SKILL.md`; `agents/openai.yaml` provides Codex UI metadata. Some skills bundle `scripts/` or `prompts/`. |
| `agents/` | Role definitions for read-only parallel work, such as layer auditors and review verifiers. Integrator skills use them when delegation is available and otherwise execute the same role instructions inline. |
| `rules/` | Shared Codex command policy. Safe Make and GitHub reads use the checked scripts under `scripts/`. |
| `scripts/` | Fixed-argument entry points for command classes that prefix rules cannot safely validate on their own. |
| `scaffold-spec/` | Runtime spec-format definitions used by `new-spec-*`, `verify-spec`, and `scaffold-*` skills. Updating these files changes the shared format without duplicating it into skills. |

## Graphify

Follow [graphify-code](skills/graphify-code/SKILL.md) to select a graph, check its freshness, and
look up callers and impact. The query wrapper shows results directly and accepts a search question
and one of the two graph paths:

```bash
sh .codex/scripts/make-ai.sh graphify-query Q="transaction boundary" GRAPH=graphify-out/shared/graph.json
```

## First-time setup

Install and authenticate personal tools outside this repository. Do not commit credentials, tokens,
or user-specific MCP settings here.

```bash
codex login
gh auth login       # required by GitHub-aware skills
make install-tools  # installs the repository-pinned host tools
```

Docker is required for workflows that run the repository's containerized tools or database. Follow
the repository root documentation and `AGENTS.md` for project verification commands.

MCP servers, personal model preferences, and account-specific plugins belong in the user's Codex
configuration. Add a project-level integration only when every trusted clone needs it and its setup
contains no secret or machine-specific value.

### Recommended external skills

This repo officially recommends `graphify` (`/graphify`); see
[`.claude/README.md`](../.claude/README.md) for what it does. It installs into user scope
(`~/.codex/skills/graphify/`), so a trusted clone does not carry it.

One bootstrap covers both Codex and Claude Code, and reads the pinned version from `python/graphify.in`:

```bash
make graphify-install
```

The script lives under `.claude/` only because that is where this repo keeps agent-tooling scripts;
it installs for every supported assistant. Operational notes — what the graph excludes, which
commands stay local versus call an LLM API, and the uninstall caveat — are in
[`.claude/README.md`](../.claude/README.md); the version-bump procedure is in
[`docs/design/security.md`](../docs/design/security.md).

## Conventions

Use `sh .codex/scripts/git-switch-new.sh BRANCH [START_POINT]` for the preapproved branch creation
path. It accepts a branch and an optional starting point and rejects options and extra arguments.

For runtime verification in a worktree with an owned DB slot, use
`sh .codex/scripts/runtime-check.sh` with one operation per invocation:

- `start` runs the normal `serve` flow, keeping existing shared infrastructure containers in place.
- `ps`, `port`, `logs`, and `stop` operate on the worktree's app project. `port` shows the API
  container's published ports. Logs are limited to the last 100 API container lines.
- `get /PATH [SEEDED_SUBJECT]` and `head /PATH [SEEDED_SUBJECT]` target the worktree's published
  API port. Omit the subject for an anonymous request. Supplying it obtains a token from the
  worktree's mock provider. The HTTP response goes to stdout and its trace ID to stderr.
- `get-trace /PATH [SEEDED_SUBJECT]` prints the GET response followed by its trace from the local
  Tempo API. It generates a fresh trace ID for that request and retries briefly for export.

This preapproval covers the operations above. Endpoint mutations and shared infrastructure
maintenance follow their existing authorization procedures.

Run `sh .codex/scripts/gh-pr-merge.sh PR_NUMBER HEAD_SHA` for a requested GBP pull request merge,
where `HEAD_SHA` is the full SHA of the head that was approved. The script requires a GBP checkout
with GBP as its `origin`, and uses a merge commit under GitHub's branch protection. It runs
the check behind `make ci-verdict` first and merges only the approved head: it stops when the
verdict does not pass, when the head or the base has moved, or when `scripts/workflow/pr-checks` or
`.codex/scripts` of the checkout differ from the pull request's base, because the merge runs that
code.
After GitHub confirms the merge, the wrapper surfaces operations explicitly approved in at least
two distinct work items for review under [`CODEX.md`](../CODEX.md#approval-review).

For the Make targets approved in `rules/routine-approvals.rules`, invoke
`sh .codex/scripts/make-ai.sh ai-<target>` (and pass `BASE=origin/release/vX.Y.Z` only for the
two cooldown gates). The script accepts one approved `ai-` target per call and rejects additional
targets, Make options, and arbitrary variable assignments. It clears inherited Make option
overrides for every target. Direct Make restrictions in `rules/make-safety.rules` carry over the
prohibited operations in `../.claude/settings.json`, including their Codex `ai-` forms. Use the same
script with `help`, `load-status`, `base-branch`, or `slot-status` to keep the output visible. For `graphify-query`, use the fixed `Q` and `GRAPH` arguments above. The same
entry point allows slot acquisition and the owner-scoped DB targets without extra arguments; it clears DB and Make
overrides and requires a valid slot owner before running an owner-scoped target. Migration rollback,
generic `DB=...` targets, and shared infrastructure shutdown stay blocked.

The approval review in [`CODEX.md`](../CODEX.md#approval-review) records operation identifiers
in ignored `tmp/closed-loop/` files. The report combines records from registered worktrees and
counts a repeated operation once per work item. The `candidates` output includes operations
recorded in two or more work items.

Use `sh .codex/scripts/gh-read.sh api-get <path>` for REST GET endpoints that do not expose
credentials, secrets, contents, blobs, artifacts, or logs. The script fixes the HTTP method to GET
and rejects sensitive path names. `graphql-query` accepts a named `query` operation and rejects
mutation and sensitive field names. GraphQL responses and ordinary issue or PR bodies can still
contain user-written sensitive text; inspect only the resource needed for the task. For toolchain
setup, `sh .codex/scripts/install-locked.sh mise` installs the host tools in
[`mise.toml`](../mise.toml) via `make install-tools`. The wrapper also supports the
pinned Go runtime, the two pnpm frozen-lockfile installs, and `go mod download`. Both scripts
reject extra arguments.

- **English is canonical.** Skill and configuration bodies are written in English. User-visible
  runtime output follows `AGENTS.md` and is Japanese by default.
- **Use `$manage-skill` to author or revise a repository skill.** Keep the skill concise and place
  reusable deterministic work in bundled scripts rather than duplicating it in prompts.
- **Make skill choices answerable by number.** When a skill asks a human to choose, show the options
  as a numbered list in the user-facing response. Put the recommended option first as
  `1. (推奨) <choice>`, followed by `2. <choice>` and so on, so a numeric reply is unambiguous even
  when no separate choice UI appears.
- **Keep agent roles narrow and read-only.** The integrating skill owns user confirmation and any
  writes, so delegated work can safely run in parallel.
- **Skills and agent roles correspond one-to-one with `.claude/`, and `make md-skill-lint` enforces
  it.** Only existence is checked — bodies are semantic ports, not copies. Registering a
  deliberately one-sided skill is described in [`scripts/lint/README.md`](../scripts/lint/README.md)
  (Skill Lint).
- **Discover the available workflow set with `$tool-map`.** It inventories repository-local skills,
  agent roles, and their cross-references.
- **Do not put personal configuration here.** Use `~/.codex/` for model preferences, credentials,
  personal MCP servers, and other machine-specific defaults.
