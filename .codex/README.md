# `.codex/` — Codex configuration for this repository

This directory contains the Codex configuration distributed with the repository: project defaults,
reusable skills, read-only agent roles, and the spec templates used by scaffold and validation
workflows. A trusted clone receives the same repository-level development workflow without receiving
any personal credentials or account settings.

## Relationship to `AGENTS.md`

[`AGENTS.md`](../AGENTS.md) is the human-maintained operational contract. It defines what an agent may
change, protected targets, architecture boundaries, Git rules, and validation expectations. Read it
before using or modifying this directory.

`config.toml` records this scaffold's intended Codex posture; it is not a loaded repository-level
configuration. As measured with `codex-cli 0.145.0`, Codex does not auto-load project-level
configuration. Apply its values with `-c key=value`, layer them through `--profile`, or reflect them
in `~/.codex/config.toml`. `hooks.json` is separate: as measured with `codex-cli 0.147.0`, Codex
discovers `.codex/hooks.json` at session start. Nothing is presently mis-set because the effective
Codex defaults already coincide with this intended posture. The fine-grained safety rules remain
canonical in `AGENTS.md`: generated-file protection, prohibited Git operations, and repository
modification scope are not duplicated here.

## Layout

| Path | Purpose |
| --- | --- |
| `config.toml` | Recorded Codex posture: sandbox policy, approval policy, and enabled capabilities. Codex does not auto-load it; apply it with `-c`, `--profile`, or `~/.codex/config.toml`. |
| `hooks.json` | Project hooks. The doc-router hook sends `apply_patch` paths to the shared router, which names the documents governing them. |
| `skills/<name>/` | Reusable workflows. Each skill has an English-canonical `SKILL.md`; `agents/openai.yaml` provides Codex UI metadata. Some skills bundle `scripts/` or `prompts/`. |
| `agents/` | Role definitions for read-only parallel work, such as layer auditors and review verifiers. Integrator skills use them when delegation is available and otherwise execute the same role instructions inline. |
| `rules/` | Shared Codex command policy. Safe Make and GitHub reads use the checked scripts under `scripts/`. |
| `scripts/` | Fixed-argument entry points for command classes that prefix rules cannot safely validate on their own. |
| `scaffold-spec/` | Runtime spec-format definitions used by `new-spec-*`, `verify-spec`, and `scaffold-*` skills. Updating these files changes the shared format without duplicating it into skills. |

## First-time setup

Install and authenticate personal tools outside this repository. Do not commit credentials, tokens,
or user-specific MCP settings here.

```bash
codex login
gh auth login       # required by GitHub-aware skills
mise install        # installs the repository-pinned toolchain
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
bash .claude/scripts/bootstrap-external-skills.sh
```

The script lives under `.claude/` only because that is where this repo keeps agent-tooling scripts;
it installs for every supported assistant. Operational notes — what the graph excludes, which
commands stay local versus call an LLM API, and the uninstall caveat — are in
[`.claude/README.md`](../.claude/README.md); the version-bump procedure is in
[`docs/design/security.md`](../docs/design/security.md).

## Conventions

For the Make targets approved in `rules/routine-approvals.rules`, invoke
`sh .codex/scripts/make-ai.sh ai-<target>` (and pass `BASE=origin/release/vX.Y.Z` only for the
two cooldown gates). The script accepts one approved `ai-` target per call and rejects additional
targets, Make options, and arbitrary variable assignments. Direct `make ai-<target>` remains the
ordinary Make interface, but an execpolicy prefix for it would also approve extra targets appended
to the same command. Use the same script with `help`, `load-status`, or `base-branch` to read the
Make outputs that must remain visible instead of going to an `ai-` log. The same entry point allows
slot acquisition and the owner-scoped DB targets without extra arguments; it clears DB and Make
overrides and requires a valid slot owner before running an owner-scoped target. Generic `DB=...`
targets and shared infrastructure shutdown stay blocked.

Use `sh .codex/scripts/gh-read.sh api-get <path>` for REST GET endpoints that do not expose
credentials, secrets, contents, blobs, artifacts, or logs. The script fixes the HTTP method to GET
and rejects sensitive path names. `graphql-query` accepts a named `query` operation and rejects
mutation and sensitive field names. GraphQL responses and ordinary issue or PR bodies can still
contain user-written sensitive text; inspect only the resource needed for the task. For toolchain
setup, `sh .codex/scripts/install-locked.sh` accepts only the declared `mise.toml` tools, the two
pnpm frozen-lockfile installs, and `go mod download`. Both scripts reject extra arguments.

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
  deliberately one-sided skill is described in [`scripts/README.md`](../scripts/README.md)
  (Skill Lint).
- **Discover the available workflow set with `$tool-map`.** It inventories repository-local skills,
  agent roles, and their cross-references.
- **Do not put personal configuration here.** Use `~/.codex/` for model preferences, credentials,
  personal MCP servers, and other machine-specific defaults.
