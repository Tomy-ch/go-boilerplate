# `.claude/` — Agent configuration for this repository

This directory holds the Claude Code configuration that ships **with the repo**: reusable skills,
subagents, the spec templates the scaffolding reads, helper scripts, and project-scoped permissions /
plugin declarations. Anyone who clones and trusts the repo inherits the same agent behavior.

## Relationship to `AGENTS.md`

`AGENTS.md` (repo root) is the human-maintained **operational contract** — what an agent may touch and
how it must behave. It is the source of truth; this README does not restate its rules. In particular,
`AGENTS.md` treats `.claude/**` as **out of scope for AI edits** unless the user explicitly requests a
change or a running skill relaxes the scope for its own duration. Read `AGENTS.md` first.

## Layout

| Path | What it is |
| --- | --- |
| `settings.json` | Project-scoped permissions (`allow` / `deny`), enabled plugins, and known marketplaces. Generated artifacts are denied for `Edit` / `Write`. Nothing asks for confirmation, so `AGENTS.md` and installations are protected by the rules in `AGENTS.md` only. Shared with everyone who trusts the repo. |
| `skills/<name>/` | Reusable skills. Each has an English-canonical `SKILL.md` (+ a `SKILL.ja.md` reference translation) and optional bundled `scripts/` / `references/`. Invoked as `/<name>`. |
| `agents/` | Subagent definitions used by the skills (e.g. the read-only `arch-auditor-*` / `drift-detector-*` per-layer workers that integrator skills fan out in parallel). |
| `scaffold-spec/` | Spec-format definitions (`domain-spec.md`, `usecase-spec.md`, `verify-rules.md`, …) read **at runtime** by the `scaffold-*` / `verify-spec` / `new-spec-*` skills, so format changes propagate without editing the skills. |
| `scripts/` | Repo-level agent-tooling scripts (not project build tooling — that lives in the root `scripts/`). |

## First-time setup: official plugins

This repo depends on Anthropic's official plugins, declared at **project scope** in `settings.json`
(`enabledPlugins` + `extraKnownMarketplaces`):

- `skill-creator` — wrapped by the local `manage-skill` skill for authoring/updating skills.
- `feature-dev` — guided feature-development workflow (`/feature-dev`) with `code-explorer` /
  `code-architect` / `code-reviewer` agents.

A trusted clone already has them. If they are missing (or you added a new one to the list), run the
idempotent bootstrap:

```bash
bash .claude/scripts/bootstrap-plugins.sh
```

Newly enabled plugins load on the **next** Claude Code session.

## First-time setup: standard external skills

An **external skill** is a third-party skill that is not a marketplace plugin, so the plugin
bootstrap cannot install it. This repo ships one as **standard equipment** — not an opt-in extra:
its commands and the discipline for using them are in `AGENTS.md`, which every agent loads on every
turn.

- `graphify` (`/graphify`) — parses the repo with tree-sitter into a queryable knowledge graph
  under the ignored Graphify output directory, then answers structural questions (`query` / `affected` / `god-nodes`)
  from the graph instead of from repeated greps.

Install it for every assistant this repo supports (Claude Code + Codex CLI) with the idempotent
bootstrap. This is part of setup, not a decision to weigh:

```bash
make graphify-install
```

Three properties differ from the plugins above and are worth knowing before running it:

- **A dependency, not a reviewed file.** The skill lands at `.claude/skills/graphify/` and
  `.codex/skills/graphify/` inside the checkout and is gitignored, the way `vendor/` and
  `node_modules/` hold a dependency's own files: built from a pin, re-made per machine, never
  reviewed. A trusted clone does *not* carry it — every machine runs the bootstrap once. The pin is
  `python/graphify.in`, and the script reads it rather than choosing a version. Standard equipment
  and untracked are not in tension here: the same is true of `vendor/`.
- **`skill-lint` does not check it.** The repository's skill conventions — frontmatter, the
  `SKILL.ja.md` pair, references that resolve — assume a skill this repository writes. This one is
  written upstream and refers to artifacts that only exist after a run, so it is declared in
  `externalSkills` (`scripts/lint/skill-lint/allowlist.go`) and skipped. Holding it to rules nobody here
  can satisfy would only teach readers to ignore the gate.
- **`graphify uninstall` does not reach it.** The uninstaller looks in the home directory; remove
  the two directories above by hand. `--purge` additionally deletes the Graphify output directory.

**The bootstrap never lets the installer write into the checkout.** Every mode the tool offers
writes something this repository keeps hard-protected: `install --project` appends a `## graphify`
section to `CLAUDE.md` — a symlink to `AGENTS.md` here — and registers PreToolUse hooks in
`.claude/settings.json`; the default user-scope mode edits `~/.claude/CLAUDE.md`; and the
similarly named `<name> install` subcommands (`graphify claude install`, `graphify codex install`,
also `opencode` / `aider` / `kilo`) plus `graphify hook install` write `AGENTS.md`, git hooks and a
merge driver. So the bootstrap runs the install against a throwaway `HOME` and copies out only the
skill directory. No permission entry stops those subcommands. Run one only when the user names that
installation (`AGENTS.md`, *Installing Things*).

Fetch the shared graph for the current worktree with `make graphify-fetch`. It requires GitHub
read access and writes to the ignored shared-output directory. Check the resolved branch and generation
commits as described in [the Graphify Make targets](../.makefiles/README.md#makefilesgraphify-group).
`make graphify-query` and the affected wrapper use the downloaded graph when a local graph is absent.
Both report the selected graph's `built_at_commit` and the worktree's HEAD on stderr, with one of the
five freshness values defined in [the Graphify Make targets](../.makefiles/README.md#makefilesgraphify-group).
For any other command, pass `--graph graphify-out/shared/graph.json` to query the downloaded graph.
A direct Graphify CLI user can read `built_at_commit` in the selected
graph JSON and compare it to the same HEAD.

To refresh the local structural graph, use `update`. It and the query commands need no API key;
the docs / PDF / image extraction, `--mode deep`
inference, `--wiki`, and community *naming* call an LLM API and send content off the machine, so
keep those opt-in.

```bash
make graphify-update
```

**Run the pinned build, not `mise exec "pipx:graphifyy[sql]"`.** That form resolves whatever pipx
hands back rather than going through `python/graphify.txt`, so it drifts from the lock. The two
pinned installs are the `python_tool_runner` image (what the make target above uses) and the
bootstrap's venv at `${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify`, which is
what `make graphify-query` and `graph-affected.ts` invoke. The bootstrap installs that venv once per
machine, so it stays behind when the pin moves; `make graphify-query` refuses a version that differs.
Run `make graphify-install` again to replace it.
`AGENTS.md` carries the commands and the rest of the discipline.

What the graph excludes (committed generated artifacts, Japanese mirrors, vendored code) is
declared in `.graphifyignore`. Changing it requires a full re-extraction — an incremental `update`
is fail-closed and keeps the now-excluded nodes.

### What the graph is good for here, and what it is not

Measured on this repository, not inherited from upstream's claims:

- **`affected` is the paying command** — reverse traversal from a symbol gives the call sites that
  break if you change it, each with a relation label and `file:line`. Reach for it when planning a
  change whose blast radius is unknown. It takes a node **id**, not a symbol name, so go through
  the wrapper, which resolves the name and lists the candidates when a name is ambiguous:

  ```bash
  node .claude/scripts/graph-affected.ts NormalizeError --depth 2
  ```

- **Raise `--budget` on `query`, or read the truncation warning.** The default (~2000 tokens) cuts
  the result on a repo this size and says so in the output; the answer may be in the cut part.
- **Ignore `god-nodes` here.** It ranks by edge count, and the 1:1 test-mapping rule this repo
  enforces means test scaffolding (`Any()`, `NewTestFromSalt()`, `NewNoopTracerFactory()`) outranks
  production code. It answers "what has the most edges", which in this repo is not "what is
  central".
- **The graph is only as fresh as the last `update`.** For a question about uncommitted work,
  rebuild first or use `grep` — for a small diff, `grep` is the cheaper of the two.

## Token proxy: `rtk`

`rtk` compresses shell output before it reaches the agent's context. Its version is pinned in
`mise.toml` like every other mise-resolved tool (`mise install github:rtk-ai/rtk`). Nothing in the build, test, or
CI path invokes it, so a checkout without it behaves identically — only the agent's context is larger.

### What pays here, and what does not

- **`rtk read` saves nothing by default.** Its default `--level none` is full content; the reduction
  comes from `-l minimal` / `-l aggressive`, which drop lines. Do not read source that way — a
  filtered file that still looks complete is worse to reason from than a long one.
- **`rtk diff <rev>` returns an empty result.** It takes file paths, not git revisions. Use
  `rtk git diff`.
- **`go test` / `golangci-lint` are unmeasured here.** Both run inside the tool-runners through
  `make`, where `rtk` never sees the real invocation; upstream's filters describe a bare one.
- **Never report a deterministic check through a lossy filter.** `AGENTS.md` requires reporting what
  the test / lint / gate said, and `rtk` shows failures only, dropping counts and coverage. When the
  number itself is the subject, take the raw output with `rtk run <command>`.

### Limit RTK to local shell output compression

Use the pinned `rtk-oss` release for this repository. The mise environment sets
`RTK_TELEMETRY_DISABLED=1` to stop usage pings even when the machine previously opted in.
It also sets `RTK_ONRAMP_DISABLED=1` to suppress interactive setup that offers remote pipeline
downloads or proxy configuration. Use only local filters. Do not enable telemetry, set up
`rtk-proxy`, or download a remote RTK pipeline for this repository.

Start Codex or Claude Code through the checkout's mise environment, for example
`mise exec -- codex` or `mise exec -- claude`. If a home hook is started another way, it
must inherit both settings and resolve the pinned OSS binary before using RTK here.
The OSS binary includes the hooks and filters and omits the engine that offers the proxy.

### Machine-local setup, and why the pin does not reach it

The auto-rewrite hook (`rtk init -g`) and the exclusion list live in the user's home directory, not in
the checkout, so neither ships with the repo. Two consequences:

- **The hook resolves `rtk` from `PATH`, so it does not honor the `mise.toml` pin.** A separately
  installed `rtk` will differ from the pinned version; invoke the pinned build where the version
  matters.
- **The exclusion criterion is not how verbose a command is, but whether its output is read as an
  exact value.** What this repository excludes, and why:

  | Excluded | Why |
  | --- | --- |
  | `gh` | `--json` output drives decisions (`mergeable`, `baseRefName`, `state`) |
  | `make` | Some targets' output *is* the value (`base-branch`, `slot-status`). Quiet Make keeps the command output in its log for inspection. |
  | `psql` | Row values are what is being verified |
  | `curl` | API response bodies are verified against the spec |

### Check which RTK will run

Run the read-only diagnostic from the checkout. Pass the hook's actual `PATH` and run from its
working directory if that path contains relative entries. Use an absolute script path when running
outside the checkout root. A terminal's login-shell path may
differ from the hook's. Use the explicit unknown mode when you cannot establish the hook's path.

```sh
sh scripts/agent/rtk-diagnose.sh
sh scripts/agent/rtk-diagnose.sh --hook-path "$HOOK_PATH"
sh scripts/agent/rtk-diagnose.sh --hook-path-unknown
```

The first command compares the RTK you invoke explicitly in the current shell environment. The
diagnostic prints the repository pin, the executable selected by mise, and the version resolved
by the selected PATH. It disables mise auto-installation and leaves home hook settings alone.
For exact output from GitHub CLI, Make, SQL queries, or HTTP verification, run the original
command and consult the quiet Make log when applicable.

## Conventions

- **English is canonical.** Skill/README bodies are written in imperative English; the paired
  `*.ja.md` is a human reference translation kept in sync via the `canonicalize-doc` skill. Runtime
  output to the user still follows `CLAUDE.md` (Japanese).
- **Authoring skills.** Use `/manage-skill` to create or update a skill — it wraps `skill-creator` and
  applies this repo's placement, frontmatter, translation-pair, and eval-artifact conventions.
- **Discovering what exists.** Run `/tool-map` for a full inventory of skills / agents / commands and a
  dependency map, instead of maintaining a hand-written list here.
- **Definitions are linted against reality.** `make md-skill-lint` (part of `make md-lint`, so it runs
  in CI) checks frontmatter, translation-pair heading structure, and the existence
  of every `make` target and path this directory's prose references. A skill is an instruction sheet —
  a reference that has rotted makes an agent execute the wrong step. Scope and the
  `<!-- skill-lint-ignore -->` directive are documented in [`scripts/lint/README.md`](../scripts/lint/README.md).
