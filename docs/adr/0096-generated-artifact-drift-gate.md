---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [ci, codegen]
---

# ADR-0096: Generated-artifact drift gate + release-branch-centralized auto-generation bot

## Status

accepted

## Context

The project generates several categories of artifacts from source:

- **Go code**: OpenAPI server stubs, mocks, and embedded validation spec
  (`make gen-go-code`).
- **Database artifacts**: the GORM Gen models and DAO, the schema dump, and the schema page with
  its ER diagram (`make gen-query` and related targets).
- **Documentation**: the OpenAPI HTML page, which is committed; the documentation portal,
  generated when the site is built; and test coverage HTML and godoc, generated on demand and
  not committed.

When a developer modifies a source (`.go`, `.sql`, OpenAPI definition) and forgets to
regenerate, the committed generated files lag behind the source. Tests may still pass
because they test the stale generated code, while runtime or API consumers see the
un-regenerated version. Detecting this drift requires re-running the generators in CI
and checking for uncommitted differences.

At the same time, building the whole documentation site on every PR would require a full
database setup and a portal build — too heavy for routine PR verification. The version of
the API contract also has a cadence tied to releases: it comes from the name of the release
branch, so an ordinary PR cannot settle it.

## Decision

Split the generated-artifact CI story into two complementary mechanisms:

### 1. PR-time drift gate (three workflows)

**`gen-go-artifacts-check.yaml`**: On every PR that touches Go source, the OpenAPI
definition, templates, `go.mod`, `go.sum`, or makefile files, delete the generated Go files, run
`make gen-go-code-ci` on the runner, then `git add -A` and inspect the diff. Deleting first makes a
file that no generator writes any more show up as a deletion. If generated files changed:

- Guess the likely cause from the files the PR changed since its branch was cut. A hand-written `.go`
  file or the OpenAPI definition changed: the regenerated output was probably not committed. The
  generator changed: its output has to be regenerated. Only a drifted file itself changed: it may
  have been edited by hand. None of them: the drift may come from outside the PR, such as stale
  output on the base. When the PR's changes could not be read, say that the cause is unknown. The
  guess can be wrong, and it never decides the result of the check.
- Post an upsert PR comment with that diagnosis and the list of drifted files.
- Exit non-zero unconditionally if any diff exists.

**`gen-db-artifacts-check.yaml`**: Same pattern for database artifacts. Runs the full
DB generation pipeline (migrate, dump the schema, delete the generated `.gen.go` files of the DAO
and generate them again, render the schema page, format), then checks for drift. The comment
guesses the cause in the same way, with the SQL as the source.

**`gen-oapi-artifacts-check.yaml`**: Same pattern for the OpenAPI bundle and its HTML page.

All three workflows post a persistent upsert comment on the PR so the diagnosis is visible
without reading workflow logs.

### 2. Release-branch auto-generation bot (`auto-generate-docs.yaml`)

Triggered on a push to a `release/**` branch (not PRs), except one made by
`github-actions[bot]` or one whose head commit message contains `[skip ci]`. Stamps the
contract version taken from a `release/vX.Y.Z` branch name into the OpenAPI definition, then
regenerates what derives from it: the OpenAPI bundle, its HTML page, and the Go code with
the embedded validation spec. If the result differs from HEAD, opens (or updates) a PR
targeting the same release branch via `peter-evans/create-pull-request`. The PR is safe to
merge once CI passes. With the auto-PR app configured, CI starts on it by itself; with
`GITHUB_TOKEN` it does not.

This keeps the version and everything that embeds it in step with the release branch. A PR
that changes `openapi/` still commits its own regenerated output, which the drift gate
checks. The documentation site is outside this bot: `deploy-docs.yaml` generates the
database report and the portal when it builds the site.

## Consequences

### Positive Consequences

- Generated code drift is caught at PR time, with the drifted files and a likely cause in the
  comment.
- Nobody edits the contract version by hand; the bot takes it from the release branch and
  regenerates what embeds it.
- The PR comment pinpoints exactly which files drifted, reducing investigation time.

### Negative Consequences

- The DB drift gate needs a real Postgres container, every migration, the DAO generator and the
  rendering of the schema page.
- The auto-generation bot requires `contents: write` and `pull-requests: write`
  permissions on the release branch, which is a broader scope than read-only CI checks.
- The gate shows only that generation succeeds and that its result equals what is committed. It
  does not show that the result is correct: when an update of a generator changes its output and
  the new output is committed, the gate passes. Compilation, the DAO checker and the database tests
  have to catch that.

## Alternatives Considered

### Commit generated artifacts manually as part of every PR

Currently attempted but error-prone: developers forget, and there is no systematic
feedback until another developer or reviewer notices the stale file.

### Run full doc generation on every PR

Too slow. The portal build, godoc generation, and test coverage pipeline require several
minutes and a full database. The cost is not justified for every PR when the site is
published only from production.

### Store generated artifacts outside the repository (e.g. release assets)

Possible but breaks IDE tooling and `go build` flows that depend on generated `.go`
files being present in the tree.

## Notes

- Sources: `.github/workflows/gen-go-artifacts-check.yaml`,
  `.github/workflows/gen-db-artifacts-check.yaml`,
  `.github/workflows/gen-oapi-artifacts-check.yaml`,
  `.github/workflows/auto-generate-docs.yaml` (the `Create PR` step),
  `.github/workflows/deploy-docs.yaml`.
- Related: [ADR-0012](0012-openapi-first.md) — the OpenAPI-first contract that drives Go
  code generation.
- Related: [ADR-0029](0029-dao-from-migrated-database.md) — how the database artifacts are
  generated.
