---
name: scaffold-infra-db
description: >-
  Implement the infrastructure (RDB) layer Repository for one feature, derived from the domain Repository interface and the generated DAO (lean A — no spec file), and register its provider in the DI module. It writes only the methods whose key, columns, result and errors all follow from those two; any other method is left as a TODO plus a report. Prerequisites: the domain Repository interface exists and `make gen-query` has run — it does NOT generate SQL or run `make gen-query` itself. Use it once the domain layer for the feature is in place. Standalone-callable; the second scaffold step when chained from `scaffold-endpoint`. Do NOT use it to implement any other layer (`scaffold-domain` / `scaffold-usecase` / `scaffold-controller`).
---

# Scaffold Infra DB

Generate the infrastructure (RDB) layer Repository for a feature. **lean A: no spec file** — the methods whose key, columns, result and errors follow from the domain Repository IF and the generated DAO are written, and the rest are left as TODO stubs.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

## When to Use

- After `scaffold-domain` has created the Repository interface AND `make gen-query` has produced the DAO for the aggregate's tables.
- As the second step of `scaffold-endpoint` (auto-chained after `scaffold-domain`).
- Standalone when only the infra layer needs scaffolding.

Do NOT use for:

- Generating SQL or running `make gen-query` (out of scope; precondition).
- Adding a single new method to an existing Repository impl — edit by hand.
- Implementing non-DB infrastructure.

## What This Skill Reads / Writes

**Reads (always)**:

- `internal/domain/<aggregate>/<aggregate>_repository.go` — target interface to implement (method list + signatures)
- `internal/infrastructure/rdb/dao/gen/` — the generated model and DAO of the aggregate's tables, in the `model` and `query` packages of its `app` set (columns, Go types, nullability)
- `internal/infrastructure/rdb/README.md` — impl rules, and the forms of a DAO query that `make go-dao-typecheck-ci` accepts (its `dao` section)
- `internal/infrastructure/README.md` — infra-layer convention
- `internal/infrastructure/rdb/pgerror/README.md` — error normalization rules (SQLSTATE mapping, single-normalization-point principle)
- `internal/infrastructure/rdb/repository/<sibling>/<sibling>_repository.go` — **de facto reference implementation** (infra READMEs describe principles textually but do not carry full impl snippets, so sibling code is the closest reference; still, if it drifts from README rules the README wins)
- `internal/di/module/persistence.go` — DI registration target

**Writes (with confirmation)**:

- `internal/infrastructure/rdb/repository/<aggregate>/<aggregate>_repository.go`
- `internal/infrastructure/rdb/repository/<aggregate>/<aggregate>_repository_test.go`
- `internal/di/module/persistence.go` (append `fx.Provide(<aggregate>.New)`)

**Triggers (via `make`)**:

- None. Tests and lint are left to CI (see *Verify*).

**Never touches**:

- Migrations or the generated DAO (read-only references)
- Other aggregates' repository directories
- domain layer

## Preconditions

The skill verifies before any write:

1. `internal/domain/<aggregate>/<aggregate>_repository.go` exists with the Repository interface.
2. The `app` set under `internal/infrastructure/rdb/dao/gen/` has the model and the DAO of the aggregate's tables.
3. `internal/infrastructure/rdb/repository/<aggregate>/` does NOT already exist (abort if it does).

If any precondition fails, abort with corrective guidance (`/scaffold-domain`, `make gen-query`, manual cleanup).

> **Environment note:** `make gen-query` reads neither the local nor the test database. It rebuilds a throwaway database from this branch's migrations, so it needs only the shared PostgreSQL running and, in a worktree, a held DB slot. Use the dedicated make targets — **not raw `docker compose`** — to prepare them: `make infra-start`, then in a worktree without a slot `make slot-acquire`. The integration-style tests this skill writes need a migrated and **seeded** test DB when they run. `make slot-acquire` leaves it so for the migrations that existed when it ran; after adding one later, or in the main checkout, run `make db-init`, not a bare `db-*-migrate-up`. It rebuilds both databases of this checkout, and the data they held is lost.
>
> **Toolchain note:** if a target you run locally fails on a tool version mismatch (e.g. `golangci-lint` v1-vs-v2 config error), realign the local toolchain with `make install-tools` (`make sync-versions` first if `mise.toml` changed) rather than hand-editing `PATH` — then re-run.

## First Step: Resolve Identity

This skill **MUST call `AskUserQuestion` immediately after invocation** (unless invoked from `scaffold-endpoint` with the aggregate name in context):

- 質問: 「対象 aggregate 名 (PascalCase, e.g., `User`)」 — resolves to `internal/domain/<aggregate-lower>/` + `internal/infrastructure/rdb/repository/<aggregate-lower>/`

## Step 1. Read Inputs

1. Read `internal/domain/<aggregate>/<aggregate>_repository.go` and extract Repository interface method list (each with signature).
2. Under `internal/infrastructure/rdb/dao/gen/`, read the `<table>.gen.go` of the `app` set's `model` package for the aggregate's tables and extract the columns, their Go types and which of them allow `NULL`.
3. Read `internal/infrastructure/rdb/README.md` for the impl rules and, in its `dao` section, the forms of a query that the checker accepts.
4. Read `internal/infrastructure/README.md` for layer rules.
5. Read `internal/infrastructure/rdb/pgerror/README.md` for SQLSTATE → apperror mapping and the single-normalization-point principle (every database error MUST flow through `pgerror.NormalizeError`).
6. Read 1 sibling repository (`internal/infrastructure/rdb/repository/<sibling>/<sibling>_repository.go` etc.) as **concrete reference** — tracer wiring, `query.Use(driver.Gorm(ctx, r.db))` and `driver.WithQueryName` usage, pgerror normalization placement, conversion helper pattern. The infra READMEs do not carry a full code snippet, so sibling code is the closest concrete reference; on any conflict the READMEs win.

## Step 2. Derive Mapping (lean A core)

A Repository method is **mapped** only when all four of these follow from its signature, its doc comment and the generated model:

- the key: each argument is one column, compared by equality
- the columns it reads or writes
- the result: one row, or every row that matches
- the errors: what a missing row and a violated constraint mean

Typical mapped methods insert one row or read one by its key. A method that locks rows, handles a conflict, checks a version, joins, searches, or has a condition or an order of its own is **unmapped**, even when its name looks familiar.

For each unmapped Repository method:

- Do NOT halt. **Generate the method stub with a TODO** explaining what's missing:

  ```go
  func (r *repository) CountByActive(ctx context.Context, status user.ActiveStatus) (int, error) {
      ctx, endSpan := r.tracer.Start(ctx)
      defer endSpan()

      // TODO: CountByActive の問い合わせを書いてください（独自の条件があるため、自動では作りません）。
      // 書ける形は internal/infrastructure/rdb/README.md の dao の節に在ります。
      // 実 DB の試験も一緒に足してください。
      return 0, errors.New("not implemented")
  }
  ```

- Surface in final report which methods got TODO stubs.

This differs from scaffold-controller (which halts) because partial Repository implementation can still compile + run for the methods that ARE mapped.

## Step 3. Test-Perspective Subagent

Invoke the Agent tool to enumerate infra-layer test viewpoints BEFORE writing code.

- `subagent_type: general-purpose`
- Prompt (Japanese): pass the derived mapping + `internal/infrastructure/rdb/README.md` `Test Strategy` + expected infra viewpoints:
  - real DB + rollback isolation per test
  - DAO query correctness (keys, columns, and what a missing row returns)
  - pgerror normalization paths (unique violation, no rows, connection error)
  - observability span emission
  - parallel execution safety (Tx serialization)
- Output: structured list of test cases per method.

## Step 4. Plan and Confirm

Display a Japanese summary:

- Files to be created + DI module update
- For each Repository method: signature + the table and the columns it uses (or TODO marker with the reason if unmapped)
- Test method list from subagent

Ask:

- 「以下の構成で infra-db 層を生成しますか？」
- Options: 「生成する」 / 「修正したい箇所を指摘する」 / 「キャンセル」

## Step 5. Write Files

Order:

1. `<aggregate>_repository.go` — main implementation
2. `<aggregate>_repository_test.go` — testkit-backed integration tests
3. Update `internal/di/module/persistence.go` — append `<aggregate>.New` under `repository` module

Implementation file conventions:

- `package <aggregate>`
- `type repository struct { db driver.DatabaseDriver; tracer observability.LayerTracer }`
- `func New(db driver.DatabaseDriver, tf observability.TracerFactory) <domain>.Repository { return &repository{db: db, tracer: tf.Infra()} }`
- Each method (mapped):
  - `ctx, endSpan := r.tracer.Start(ctx); defer endSpan()`
  - `q := query.Use(driver.Gorm(ctx, r.db))` (SQL logging / tracing is applied at the driver connection level; no per-repository wrapper)
  - Start the query with `q.<Table>.WithContext(driver.WithQueryName(ctx, "<aggregate>.<method_in_snake_case>"))`; the name is a constant
  - Compare and set generated columns only (`q.<Table>.<Column>.Eq(...)`); in a `Create`, set each column that has a database default, or leave it out with `Omit`
  - Convert model rows → domain entity per sibling pattern
  - Wrap every database error with `pgerror.NormalizeError(err)`; for a write where 0 affected rows means that the target does not exist, return `pgerror.NormalizeExecResult(result.RowsAffected, err)` instead (single-normalization principle — see Step 1 / `pgerror/README.md`)
- Each method (unmapped): TODO stub as in Step 2
- Complex helpers (multi-row → slice): follow sibling pattern (helper function in same file)

Test file conventions:

- Use `testkit` for real DB + rollback
- Japanese subtest names
- Tests only for mapped methods; unmapped TODO methods get a skipped test stub

## Step 6. Verify

Do not run tests or lint as a step of this skill: `AGENTS.md`, *Recommended Commands*, says when to run them locally. Formatting is left to `/commit` and CI. CI decides whether the tests pass and measures what they cover.

Do confirm that what you wrote compiles, once, over the packages you touched. `go vet` also type-checks the test files. If either command fails, fix it before going on. If you cannot fix it within this skill's scope, report it and stop, without rolling back:

```bash
go build ./path/to/pkg/...
go vet ./path/to/pkg/...
```

Infra layer targets ≥85%. Read the mapped methods against their tests, and add a test for any path they miss. If a test you ran locally fails: TODO + FB; no auto-rollback.

> **DI verification (runtime):** `go build` / `make go-test` do NOT construct the Fx graph — a missing provider, an unregistered `New`, or a mismatched constructor signature only fails at **app startup**, not at compile/test time. After the DI registration (`fx.Provide(<aggregate>.New)`), confirm the app actually boots: with `make dev-up` running, `air` rebuilds on save — verify the `api_server` logs reach `[Fx] RUNNING` ("http server started") with no Fx `provide` / `invoke` errors. Fresh-env caveat: the container builds in **vendor mode**, so run `make tidy-lib` (generates `vendor/`) first — otherwise it fails with `inconsistent vendoring` before Fx even runs.

## Step 7. Closing

```text
<Aggregate> infra-db 層を生成しました。<N> ファイル作成 + DI 1 行追加。
  mapped: <X> methods (生成した DAO を使用)
  unmapped: <Y> methods (TODO stub、問い合わせと実 DB の試験を手で書く)
コンパイルは確かめました。テストと lint は手元で走らせていません。合否と coverage は CI で確かめます。
次は scaffold-usecase で application service、または scaffold-endpoint で残層を続行できます。
```

If you did run some of them locally, replace the sentence about tests and lint with the scope you ran and its result.

Do NOT commit.

## AI Modification Scope

Per the "Exception: Skill Execution" clause:

- Write scope: `internal/infrastructure/rdb/repository/<aggregate>/` (new directory) + `internal/di/module/persistence.go` (1 entry append).
- Aborts if the aggregate directory already exists.

Remains protected:

- Migrations and the generated DAO (read-only references)
- Other repository / query_service / system_query directories
- domain layer

## Constraints

- ❌ Add comments that restate the code or explain *why* a choice was made — keep code comments minimal (behavior / contract only); rationale belongs in the commit message / README, not the code. One-line declaration godoc stays (even on unexported symbols). **Volume counts too**: what this skill scaffolds is idiomatic by construction, so a multi-line explanation of a constructor / Params struct / row-to-entity mapping / handler template is noise. State the contract in one line and stop; never restate a repo-wide rule `docs/rules.md` already carries. Suppression, not elimination — a genuinely non-obvious Why still stays.
- ❌ Invent business logic in Repository (data orchestration only)
- ❌ Generate SQL or run `make gen-query` (out of scope)
- ❌ Hand-edit generated files under `dao/gen/`
- ❌ Skip the test-perspective subagent
- ❌ Skip the identity-confirmation `AskUserQuestion`
- ❌ Overwrite an existing aggregate repository directory
- ❌ Touch other aggregates' repositories
- ❌ Auto-rollback on failure (TODO + FB instead)
- ❌ Guess a query for an unmapped method (TODO stub + hand-off)
- ✅ Japanese user-facing output + Japanese test case names
- ✅ Use existing `repository/<sibling>/` as concrete reference (infra READMEs do not include a full impl snippet); READMEs still win on any rule conflict
- ✅ Map a method only when its key, columns, result and errors all follow from the domain IF and the generated model
- ✅ Update DI registration in same skill run
- ✅ Partial implementation OK — mapped methods generate, unmapped methods get TODO stubs

## Checklist

- [ ] Identity (aggregate name) confirmed
- [ ] Preconditions verified (domain IF exists, the DAO of its tables exists, target directory does NOT exist)
- [ ] Domain Repository IF read for authoritative signatures
- [ ] Columns of the aggregate's tables extracted from the generated model
- [ ] `internal/infrastructure/rdb/README.md` + `pgerror/README.md` + sibling repo read (READMEs canonical, sibling concrete reference)
- [ ] Mapping derivation done (mapped + unmapped lists ready)
- [ ] Test-perspective subagent invoked
- [ ] Plan displayed (mapped + unmapped clearly distinguished) and confirmed
- [ ] Implementation file written; mapped methods use the generated DAO, unmapped methods have TODO stub
- [ ] Test file written; tests only for mapped methods
- [ ] `internal/di/module/persistence.go` updated with new `fx.Provide`
- [ ] `go build` and `go vet` passed over the touched packages
- [ ] Tests and lint not run as a step; the final summary says what was not run locally
- [ ] Final summary clearly lists mapped count + unmapped count + next-step guidance
- [ ] No commits / pushes
