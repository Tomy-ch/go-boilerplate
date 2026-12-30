# scripts/lint

Gates over documents, conventions, migrations, and coverage.

|Script|Description|Invoked By|
|---|---|---|
|`mermaid-lint/`|Extract every ` ```mermaid ` fence from the repo's Markdown (same exclusions as `markdownlint-cli2`) and validate each with the real `mermaid.parse` (DOM provided by `linkedom`). Reports every broken diagram, then exits non-zero if there was any. Fills the gap that `markdownlint` only checks Markdown shape, never the diagram grammar.|`make md-lint` / `make md-mermaid-lint`|
|`markdown-format-needed/`|Decide whether a pull request's merge commit changes anything the Markdown format check reads, and print `skip` when it does not|`md-lint.yaml`|
|`skill-lint/`|Check frontmatter, translation pairs (`SKILL.ja.md` exists, carries no frontmatter, opens with a sync note, and its heading-level sequence matches `SKILL.md`), and parity between Claude and Codex, including the Make targets each one forbids. Resolve inline Make targets, paths, and cross-skill section references against the repository. See [Skill Lint](#skill-lint) for scope and the ignore directive.|`make md-lint` / `make md-skill-lint`|
|`doc-ref-lint/`|Check ADR filename/H1/reference consistency and the existence of English/Japanese documentation pairs. Every ADR reference carries its filename slug with the number, so a renumbering cannot silently retarget it. `docs/spec/**` is intentionally excluded from translation existence checks until its Japanese specification set is introduced.|`make md-lint` / `make md-doc-ref-lint`|
|`premise-lint/`|Mechanises the *No premise the document will outlive* rule from [docs/rules.md](../../docs/rules.md). Reads every Markdown file that survives template instantiation — `docs/adr/**`, `docs/design/**`, `docs/rules.md`, the layer READMEs, … — with the marked regions removed, and fails on a self-reference that stops being true once a repository is created from the template. A premise belongs in `README*` / `docs/get-started/**`, which the setup rewrites or deletes, or inside a `boilerplate-only` / `sample-api` marker. Other senses of the same words are declared with a reason in `allowances.go`.|`make md-premise-lint` <!-- boilerplate-only:line -->|
|`marker-baseline/`|Pin the number of removal-marker (`boilerplate-only` / `sample-api` / `doc-pair` / `lang-choice`) lines per file in `baseline.json`, and fail when the count moves. A marker that fires and a marker shown as an example look identical, so the removers carry a `markerLiteralFiles` declaration for the latter; forgetting it either aborts the removal (loud) or silently deletes the illustrated passage (not loud — an emptied code fence is valid Markdown). An added marker line is the only signal either way, so it is made a decision: update the baseline, or declare the file. Regenerate with `go run ./scripts/lint/marker-baseline --write`.|`md-lint.yaml`, `make go-test-scripts` <!-- boilerplate-only:line -->|
|`migration-lint/`|Check the sequence numbers under `database/migrations` for duplicates (`-check duplicate`) and gaps (`-check gap`), reading the number before the first `_` of `<seq>_<name>.<kind>.sql` and selecting up / down with `-kind`. The decision lives in Go rather than in the shell recipe because this check fails towards *inspecting nothing*, which a test can pin and a shell pipeline cannot.|`make check-migration-up-version` / `check-migration-down-version` / `check-migration-up-gap` / `check-migration-down-gap`|
|`compose-lint/`|Check the service declarations in `docker-compose.yaml` against the rules this repository wants held, rather than against compose's own schema. There are two rules, and each file must hold a single YAML document, because compose merges later ones. The first: every service started as the app layer declares a `healthcheck`. The list of those services is read from `APP_SERVICES` in [`.makefiles/docker/compose.mk`](../../.makefiles/docker/compose.mk) rather than restated here, so the two cannot drift. The second covers the tool runners, listed in `TOOL_RUNNERS` in the same file. Each is built from `docker/tools/Dockerfile` with the repository root as its context, so that the image name covers what the build reads. The override [`docker/tools/compose.yaml`](../../docker/tools/compose.yaml) sets only a local image name, `pull_policy: never`, and `build: !reset null`, because `pin-images` does not read that file. Fills the gap that nothing judged these files at all — `shell-lint` reads only `*.sh`, `trivy config` ships no compose checks ([`trivy-config.yaml`](../../.github/workflows/trivy-config.yaml) says so itself), `pin-images-check` only verifies image digests, and no CI job starts the app layer. A service named in `APP_SERVICES` but absent from the compose file is an error rather than a pass, as are an unreadable file and one declaring no services — a run that looked at nothing must not read as clean. Syntax and interpolation stay with docker compose itself.|`make compose-lint` / CI `compose-lint.yaml`|
|`cover-gate/`|Compute the total coverage from the statement counts in the profile and exit non-zero when it is below the `-threshold` value. The comparison uses the value before rounding, because the `total:` line of `go tool cover -func` is rounded to one decimal place and would let 94.95% pass a threshold of 95. A block listed more than once counts once, as in `go tool cover`. Every statement in the profile counts, including those in a package-level function literal, which `go tool cover -func` leaves out of its total. A malformed or empty profile, or one with more than 2,147,483,647 statements, fails as a tooling error, not as low coverage.|`make cover-gate` / `make cover-scripts`|
|`dao-typecheck/`|Check, down to the types, that Go code uses the generated GORM Gen DAO only in the allowed forms. It reads `go list -export -deps -test -json ./...` output, takes each column's PostgreSQL type from the generated model's `type:` tag, and reports every other use of a DAO value, such as comparing a uuid column with a numeric one, passing a column through a variable, or updating no column. A listed file that cannot be read, an untagged column, or an unreadable schema fails as a tooling error rather than passing. It checks every package of the module that depends on GORM, tests included, except those named by `-skip` and the packages below them, and adds the rules listed in the [`rdb` README](../../internal/infrastructure/rdb/README.md#dao); column defaults come from the dumped schema. It also checks the SQL written by hand against the `fixed_sql.yaml` of its package; an unreadable list, or one under `internal/infrastructure/rdb/` outside the checked packages, is a tooling error.|`make go-dao-typecheck-ci` / `go-lint.yaml`|

## Skill Lint

`skill-lint/` only asserts what can be derived mechanically from the Makefile target list, the
filesystem, and heading extraction. Reference checks read **inline code spans outside fenced
blocks** in Claude Markdown and in Codex canonical Markdown.

For Make references, an explicit target or a matching pattern takes precedence. The generic
`ai-%` rule resolves one level of indirection to the target it wraps, including a pattern or
placeholder reference. The Codex command wrapper owns the list of commands it permits.

A path reference is checked only when it is unambiguously a path: its first segment is an existing
repo-root entry, and it either ends with `/` or has a dotted basename. That deliberately leaves Go
import paths (`database/sql`), package-qualified symbols (`pkg/ptr.Copy`), ellipses
(`internal/controller/handler/...`), and context-relative filenames (`SKILL.md`) unchecked — none of
them resolve to a unique path. `<placeholder>` / `*` / `**` / `{a,b}` are resolved as patterns, and a
path is also tried relative to the referencing file so a skill can point at its own bundled
`scripts/`.

For a reference that is intentionally absent — a hypothetical example, an optional location, a file
that lives in the counterpart AI tool's repository — put the ignore directive anywhere on that line:

```markdown
- `internal/controller/handler/debug/README.md` → `docs/portal/guides/controller-handler-debug.md` (if it were added) <!-- skill-lint-ignore -->
```

A **cross-skill section reference** — `` `repo-ops` §19 ``, `` `repo-ops` section 19 ``, or
`` `repo-ops` の §19 `` — is resolved against the numbered `## N.` headings that skill's `SKILL.md`
declares. Each tree has its own index so references resolve against the copy in the same
environment while the two are mid-sync.

Unlike a make target or a path, a renumbered section leaves the reference syntactically intact — it
just points somewhere else, which surfaces as an agent executing the wrong step. Two cases are
deliberately **not** judged: a name that is not an installed skill (it may be an unrelated word in a
code span), and a skill that declares no numbered sections at all (it may use a different heading
convention). Requiring the skill name to sit in a code span is what keeps `RFC 7235 section 3` out.

For definitions across the two AI environments the script checks **existence only**: every `.claude/skills/<name>/`
has a `.codex/skills/<name>/` and vice versa, every `.claude/agents/<name>.md` has a
`.codex/agents/<name>.toml` and vice versa, and every Codex skill carries the `SKILL.md` +
`agents/openai.yaml` pair its README documents. A Codex skill also needs a
`SKILL.ja.md`, which is checked as a translation pair.

Body correspondence is deliberately **not** checked. `sync-ai` performs a semantic port, not a
verbatim copy, so `CLAUDE.md` ↔ `AGENTS.md` rewording, adaptation of Claude-only mechanisms, and
condensed rewrites leave permanent intentional differences — for a substantial minority of the
shared skills the two heading sets do not overlap at all. Existence parity has few enough
exceptions to declare, and still catches the failure that matters: a skill merged into one
environment only.

A skill that intentionally lives in one environment goes in the `platformOnlySkills` list in
`skill-lint/allowlist.go` **with a reason**. An entry with an empty reason fails, and so does one whose skill
has since appeared in both environments (or in neither) — so the exception list cannot outlive the
exception. **This is the canonical description of the mechanism; other documents link here rather
than restating it.**

Agent roles have no such escape hatch: their parity is unconditional. No agent has ever been
deliberately one-sided, so an exception map for them would carry no entries — add the mechanism
when a real case appears, not before.

The Make targets that `.claude/settings.json` denies and those that `.codex/rules/*.rules` forbids must
be the same, so **change both files together**. Every target the Makefiles declare is compared under its
own name and its `ai-` name. A `-%` target counts as forbidden only when a rule covers every value of
`%`. A deliberate difference goes in the `oneSidedDenies` list in `skill-lint/allowlist.go`, with the side
that forbids it and a reason. An entry fails when its reason is empty, when the difference is gone, or
when the target does not exist. A `setup-` target may be absent, because `make setup-verify` removes the
setup targets.

The comparison covers `make <target>` alone. It does not see a target that neither side forbids, a Codex
rule that asks for confirmation, or a word placed before the target, as in `make -s <target>`: a Codex rule
matches words from the start and cannot express that form. A Codex rule file that uses anything other than
`prefix_rule` with literal strings and lists fails instead of being skipped.

A skill this repository does not write is excluded from every check above through the
`externalSkills` list in `skill-lint/allowlist.go`, also with a reason. Those skills are installed from
a pinned package by [`.claude/scripts/bootstrap-external-skills.sh`](../../.claude/README.md) and are
gitignored, so their frontmatter, their translation pair, and the paths they reference are all
decided upstream — most of those paths are artifacts that exist only after a run. Checking them
would produce findings nobody here can act on, and a gate that reports unfixable findings stops
being read. Absence from a checkout is normal for these entries, which is why they carry no
staleness check of their own. A path reference *to* one of those landing directories resolves as
present rather than missing — every document describing the arrangement has to name the directory,
and none of them could pass a check that requires it to exist. Only the declared names resolve this
way, so a misspelling still fails.
