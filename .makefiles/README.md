# Make Command List

## Role

`.makefiles/` is the central registry for every `make` target used by the project. Each `.mk` file groups related targets by area (application / database / sql / go / openapi / docs / github / tools). The top-level `makefile` simply `include`s them, so adding a new target means dropping it into the right group file — no top-level edits required.

Make targets are mainly organized into the following units.

- `.makefiles/app` : Application startup / Long-running process (worker / outbox-relay) / Job execution / Embedded env materialization
- `.makefiles/database` : DB initialization / Migration / Seed / DML / Schema
- `.makefiles/sql` : SQL Lint / Fix
- `.makefiles/markdown` : Markdown Lint / Fix
- `.makefiles/security` : Trivy dependency vulnerability scan
- `.makefiles/docker` : Compose project / host port definitions / Dockerfile lint (hadolint) / image digest pinning
- `.makefiles/openapi` : OpenAPI bundle / API documentation generation
- `.makefiles/go` : Go code generation / Format / Lint / Test / Tool management
- `.makefiles/python` : PyPI tool lockfile generation
- `.makefiles/agents` : Closed Loop development feedback / agent-facing quiet-run logs
- `.makefiles/graphify` : Knowledge-graph export / tracked-artifact portability check
- `.makefiles/docs` : Portal / Tool information documentation generation
- `.makefiles/gen` : Batch execution of various generation processes
- `.makefiles/github` : GitHub initialization / Release / Labels / Rule configuration

## Conventions

- Target names use dash-separated lower case (`make new-migrate-<name>`, `make gen-api`).
- Targets are split into two flavors:
  - **Normal targets**: invoked by developers locally; run inside Docker containers for reproducibility. A few resolve their tool on the host instead — `lint` / `fix` (`golangci-lint`), `actions-zizmor` (`zizmor`), `go-cooldown-gate` / `go-cooldown-audit`, `tool-cooldown-gate` / `tool-cooldown-audit`, `pnpm-cooldown-check` — because the tool-runners are Alpine and upstream publishes no musl build. That is the documented last resort in [Toolchain Execution Rules](../docs/rules.md#toolchain-execution-rules), not an exception to the convention: `make install-tools` provisions those tools, and the `mise.toml` pin carries the reproducibility the image otherwise would.
  - **`-ci` targets**: low-level commands intended to run on bare metal (CI runners, or developers who already have the tool installed).
  - **`ai-` targets**: an `ai-%` pattern rule wrapping any of the above. `make ai-<target>` runs `<target>` with stdout and stderr captured to a separate file for each invocation under `tmp/ai-logs/`. Successful invocations print nothing. A failure names that invocation’s log and the child Make exit status in one line. It exists because an AI agent reads a command's whole output into its context, and the harness excerpts a *failing* command without saving it — so the noise is paid for on every run and the diagnosis is the part that gets cut. The `ai-` goes in front for a reason: a `%-ai` suffix is ambiguous wherever the base target is itself a pattern rule (`new-migrate-add-ai` matches both `new-migrate-%` and `%-ai`), which rule wins depends on whether the competing rule's prerequisites are satisfiable, and the loser fails silently rather than erroring. Not for targets whose output is the deliverable (`help`, `load-status`, `base-branch`, `graphify-query`, `ci-queue`, `ci-verdict`) or that never return (`worker`, `outbox-relay`), and do not name a new target with an `ai-` prefix. A doubled prefix (`ai-ai-<target>`) is refused, because it would reach a target whose `ai-` form is denied to agents.
- Every target should be `.PHONY` and self-documenting via a trailing `##` comment so `make help` can pick it up.

## Notes

- `tmp/ai-logs/` is git-ignored and per-worktree. Logs are kept for both successful and failed invocations. The fixed path `tmp/ai-logs/<target>.txt` points to the most recently published completed log. Use the path printed on failure to read that specific invocation. Run `make clean-ai-logs` after active invocations finish to remove the saved logs.
- Adding a new target to an existing group file needs no top-level edit. Adding a new `.mk` file, however, requires appending its `include` line to the top-level `makefile` — files are included individually, not by wildcard.
- Prefer `make new-migrate-<name>` (and similar helpers) over manual file creation; the helpers enforce naming conventions and number sequences.
- For one-off operational commands (`make setup-repo`, etc.) keep them under `.makefiles/github/operation/` so they stay separate from developer-facing targets.

## `.makefiles/app` group

This is a group of targets related to application development environment startup and Job execution.

Compose services are split into two layers (see `.makefiles/docker` group below): the shared **infra**
layer (`database` / `observability` / `garage` / `elasticmq` / `dynamodb_local` / `goaws`) lives once in the fixed `gobp-shared` project, and the
per-checkout **app** layer (`api_server` / `mock_auth_server`) runs in this checkout's `APP_PROJECT`.

### Application startup related

| Command | Description | Main Use |
| --- | --- | --- |
| `make serve` | For humans, as are `serve-build` / `serve-build-clean` / `infra-up` / `infra-down` / `tools` / `all`: they can re-create or stop the infra every checkout shares. Brings up the shared infra (`infra-up`), then starts this checkout's app services through `app-up` and refreshes the DB slot heartbeat. | Start normal local development |
| `make serve-build` | Rebuilds the app images (cache enabled), brings up the shared infra, then starts the app services through `app-up`. | Reflect Dockerfile or dependency changes |
| `make serve-build-clean` | Cleanly rebuilds the app images with `--no-cache --pull`, brings up the shared infra, then starts the app services through `app-up`. | Pick up base image updates (e.g., Go version upgrade) |
| `make dev-up` | Runs `serve` with `INFRA_NO_RECREATE=--no-recreate`, so a running shared-infra container is never re-created. | Start the app in a worktree, or from an AI agent |
| `make dev-up-build` | Runs `serve-build` the same way. | Rebuild the app images without re-creating the shared infra |
| `make dev-up-build-clean` | Runs `serve-build-clean` the same way. | Pick up base image updates without re-creating the shared infra |
| `make app-up` | Starts this checkout's app services and waits for the `api_server` healthcheck (`up --wait`), so the caller's success message means the API can answer rather than that a container exists. On failure prints the last `APP_LOG_TAIL` (default `50`) lines of the `api_server` log and exits non-zero. | Internal — called by the three `serve` targets and, through them, by `dev-up*`. Useful on its own to restart just the app after a startup failure, skipping the infra and provisioning steps |
| `make serve-stop` | Stops this checkout's app project only. | Stop the API without touching the shared infra or other checkouts |
| `make infra-up` | Starts the shared infra services (`--wait`) plus the one-shot `garage_init` in the `gobp-shared` project. | Bring up the shared infra alone (called by `serve` / `job` / `worker`) and bring it in line with this checkout's definition. A running container is kept as it is in a worktree and while another checkout is in use; see `INFRA_NO_RECREATE` below |
| `make infra-start` | Runs `infra-up` with `INFRA_NO_RECREATE=--no-recreate`. | Start what is missing or stopped, without re-creating a running container |
| `make infra-down` | Stops the shared infra project (named volumes are kept). | Shut the infra down — **affects every checkout / worktree** |
| `make tools` | Starts development support tools with the `tools` profile in the shared infra project. | When using development tools (SQL editor `:2000` / documentation server `:2001`). Follows `INFRA_NO_RECREATE` as `infra-up` does — the profile covers `database` / `garage` too. When a running container is kept, a rebuilt `docs_server` image takes effect with `make tools INFRA_NO_RECREATE=` |
| `make all` | Starts everything: `tools` followed by `serve-build`. | Bring up the whole local stack at once |
| `make tool-runners-build` | Builds the on-demand tool runner images (go/node/python, cache enabled, no startup). | Not needed in ordinary work: a target that uses a runner builds its image when it is missing. Use it to build all three ahead of time |
| `make tool-runners-build-clean` | Cleanly builds the tool runner images with `--no-cache --pull` (no startup). | Pick up a change that the [image name](../docker/tools/README.md#image-names) does not cover, such as a newer distribution package |

#### `make job NAME=<job_name> ARGS="<arguments>"`

Executes an application Job.
Brings up the shared infra, then runs `cmd/main.go job` in a one-off `api_server` container
(`run --rm`) of this checkout's app project.

- `NAME`: Job name to execute
- `ARGS`: Additional arguments passed to the Job (optional)

Example:

```sh
make job NAME=sample-job
make job NAME=batch-import ARGS="--target=local --dry-run"
```

### Long-running process (worker / outbox-relay) related

Both are long-running daemons that reside until `SIGTERM` / `Ctrl-C`. They run in a one-off
`api_server` container of this checkout's app project after the shared infra is brought up
(same mechanism as `make job`, via `go run ./cmd/`).

#### `make worker NAME=<worker_name>`

Starts a pull-ack worker. `NAME` is required. Remove `ARGS` from existing start scripts because a nonempty value now causes an error.

> No worker is registered by default (`WorkerModule()` is an empty seam), so
> this fails with `unknown worker` until you wire a real worker. It is kept as the
> entry point for local verification once a worker is added.

```sh
make worker NAME=sampleworker
```

#### `make outbox-relay ARGS="<arguments>"`

Starts the outbox relay (periodically polls the outbox table and publishes pending
messages). `ARGS` is required — the relay serves exactly one delivery channel and has no
default one — and also reaches the `replay` subcommand.

```sh
make outbox-relay ARGS="--channel=http"
make outbox-relay ARGS="replay --message-id=<id>"
```

### Embedded env materialization related

The server binary embeds `env/.env`. CI and the Docker build materialize the
per-environment file into `env/.env` before building, so these targets centralize
that step (and its undo for drift checks).

| Command | Description | Main Use |
| --- | --- | --- |
| `make materialize-env` | Copies `env/.env.$(APP_ENV)` over `env/.env` (defaults to `APP_ENV=ci`). | Materialize the embed target in CI / build before `go build` / `go run` |
| `make restore-env` | Restores `env/.env` to its git-tracked content via `git restore`. | Undo materialization before a generated-artifact drift / commit check |

### Realtime Delivery smoke related

| Command | Description | Main Use |
| --- | --- | --- |
| `make realtime-init` | Brings up the shared infra, then creates the Realtime Delivery tables (EventLog / StreamTicket / InstanceLease) in DynamoDB Local and the fan-out topic on GoAWS from inside the app container (`go run ./cmd/ realtime-init`). Idempotent — re-running converges on the same state. Requires a database owner, for the same reason `serve` does: a slot-less worktree would otherwise converge the main checkout's namespace. | Provisioning without starting the app. `make serve` runs the same one-shot itself (`realtime-provision`), so the ordinary path needs no separate call |
| `make realtime-reset` | Brings up `dynamodb_local`, then runs `scripts/app/realtime-reset` from the host to delete this checkout's three tables and wait until each is gone. Creation stays with `realtime-provision`. Requires a database owner, and refuses a host-less `-endpoint` or an AWS host — the dummy signing credential is the second control, so the deny list is not the only guard. | Run by every path that rebuilds a local database — `slot-acquire`, `db-local-reinit`, `db-init-local` — so the sequence allocator and its EventLog are reset together; see [db-worktree-pool.md](../docs/maintenance/db-worktree-pool.md). Also useful by hand when a local stream is wedged behind a stale sequence |
| `make realtime-smoke` | Brings up the shared infra, then runs `scripts/app/realtime-smoke` against DynamoDB Local and GoAWS with the AWS SDK Go v2 and prints one verdict per call (互換 / 非互換 / 未対応 / 検証不能). Resources are created under a per-run random name and deleted afterwards. `ARGS` passes flags through (`-format markdown` / `-subscribers N` / `-keep` / `-strict`). | Confirm the emulators still accept the calls Realtime Delivery makes — e.g. after bumping either image |
| `make realtime-provision` | Creates only the Realtime Delivery resources, assuming the shared infra is already up. | Internal — `serve` calls it. Runs `go run ./cmd/ realtime-init` in the `api_server` container and discards its output. Requires a database owner. |
| `make realtime-contract-test` | Runs the Realtime Delivery contract tests. | Runs `go test` on the host, against DynamoDB Local / GoAWS by default; `REALTIME_TEST_*` points them at real AWS instead. `ARGS` passes flags through. |

## `.makefiles/database` group

This is a group of targets that handle all DB operations.
Provides migration, seed insertion, DML merge, schema generation, DB initialization, etc.

### DB initialization related

| Command | Description | Notes |
| --- | --- | --- |
| `make db-init` | Executes initialization for both the owned local and test databases. | Calls `db-init-local` and `db-init-test` sequentially. |
| `make db-init-local` | Initializes the owned local database. | Executes `db-local-migrate-down` → `db-local-migrate-up` → `db-local-seed`. |
| `make db-init-test` | Initializes the owned test database. | Executes `db-test-migrate-down` → `db-test-migrate-up` → `db-test-seed`. |
| `make db-reinit` | Rebuilds the database named by `DB`: `db-drop-tables` → `db-migrate-up` → `db-seed`. | Does not go through `migrate-down`, so it recovers a database whose migration history no longer matches this branch. |
| `make db-local-reinit` | Rebuilds the `local` database this checkout owns that way, then runs `realtime-reset`. | Uses `$(DB_LOCAL)`. A `DB` that names another database is refused, not ignored; the same goes for every `db-local-*` / `db-test-*` target. |
| `make db-test-reinit` | Rebuilds the `test` database this checkout owns that way. | Uses `$(DB_TEST)`. |
| `make db-drop-tables` | Drops every table in `public`, keeping extensions. | Feeds `database/maintenance/drop-all-tables.sql` to `psql` with `ON_ERROR_STOP=1`. For maintenance where `migrate-down` cannot be used. Requires a database owner. |
| `make require-db-owner` | Verifies that this checkout owns a database. | Prerequisite of every target that resolves a database name. Fails in a linked worktree that holds no DB slot, instead of falling back to the main checkout's `local` / `test` — see `docs/maintenance/db-worktree-pool.md`. The decision lives in `internal/cli/dbslot`: a directory that is no repository passes through, while a repository fails when `git` is not installed or will not report its layout. The targets that take `DB` also check that name inside their recipes, right before they write. Refuses `make -i`, which would carry on past a failed check. |

### DB migration related

| Command | Description | Notes |
| --- | --- | --- |
| `make new-migrate-<name>` | Generates a new migration file. | Creates numbered `.up.sql` / `.down.sql` under `database/migrations`. |
| `make check-migration-up-version` | Checks duplicate versions in `up` migrations. | Runs `scripts/lint/migration-lint`; the numbering rules live there with tests, not in a shell snippet. |
| `make check-migration-down-version` | Checks duplicate versions in `down` migrations. | Runs `scripts/lint/migration-lint`. |
| `make check-migration-up-gap` | Checks sequence gaps in `up` migrations. | Runs `scripts/lint/migration-lint`. Passes when there are no migrations at all, so an empty migration set does not trip the gate. |
| `make check-migration-down-gap` | Checks sequence gaps in `down` migrations. | Runs `scripts/lint/migration-lint`. |
| `make db-migrate-up DB=<database>` | Applies all migrations to the specified DB up to the latest. | Example, in a main checkout without a slot: `make db-migrate-up DB=local` |
| `make db-migrate-up-<steps> DB=<database>` | Applies the given number of migrations relative to the current position. | Example: `make db-migrate-up-2 DB=local` |
| `make db-migrate-down DB=<database>` | Downgrades all migrations to the initial state. | None |
| `make db-migrate-down-<steps> DB=<database>` | Rolls back the given number of migrations. | None |
| `make db-local-migrate-up` | Applies all migrations to the owned local database. | Alias for `db-migrate-up` with `DB=$(DB_LOCAL)` (`local`, or `wt<N>_local` while a slot is held). |
| `make db-local-migrate-up-<steps>` | Applies the given number of migrations on LocalDB. | None |
| `make db-local-migrate-down` | Downgrades the owned local database to initial state. | Alias for `db-migrate-down` with `DB=$(DB_LOCAL)`. |
| `make db-local-migrate-down-<steps>` | Rolls back the given number of migrations on LocalDB. | None |
| `make db-test-migrate-up` | Applies all migrations to the owned test database. | Alias for `db-migrate-up` with `DB=$(DB_TEST)` (`test`, or `wt<N>_test` while a slot is held). |
| `make db-test-migrate-up-<steps>` | Applies the given number of migrations on TestDB. | None |
| `make db-test-migrate-down` | Downgrades the owned test database to initial state. | Alias for `db-migrate-down` with `DB=$(DB_TEST)`. |
| `make db-test-migrate-down-<steps>` | Rolls back the given number of migrations on TestDB. | None |
| `make db-migrate-ci-up DB=<database>` | Executes `cmd/main.go migrate-up` directly without Docker. | CI target |
| `make db-migrate-ci-up-<steps> DB=<database>` | Executes `migrate-up` for the given number of steps without Docker. | CI target |
| `make db-migrate-ci-down DB=<database>` | Executes `cmd/main.go migrate-down` directly without Docker. | CI target |
| `make db-migrate-ci-down-<steps> DB=<database>` | Executes `migrate-down` for the given number of steps without Docker. | CI target |

Example:

```sh
make new-migrate-create_users_table
make db-migrate-up DB=local
make db-migrate-up-10 DB=local
```

### DB seed related

| Command | Description | Notes |
| --- | --- | --- |
| `make db-seed DB=<database>` | Inserts seed data into the specified DB. | Executes `cmd/main.go db-seed` inside a Docker container. |
| `make db-seed-ci DB=<database>` | Executes seed insertion directly without Docker. | CI target |
| `make db-local-seed` | Inserts seed data into the owned local database. | Alias for `db-seed` with `DB=$(DB_LOCAL)`. |
| `make db-test-seed` | Inserts seed data into the owned test database. | Alias for `db-seed` with `DB=$(DB_TEST)`. |

### DB generation / helper related

| Command | Description | Notes |
| --- | --- | --- |
| `make gen-db-schema` | Generates SchemaCrawler HTML from this branch's migrations into `docs/db-schema/`, which is committed. | Runs `schema-gen-db`, then `gen-db-schema-pages-ci` against that database. The shared PostgreSQL must be up (`make infra-up`). `DB=` is ignored, and a worktree without a slot is refused. |
| `make gen-db-schema-pages-ci` | Generates SchemaCrawler HTML from migrated PostgreSQL. | CI target for GitHub Pages and the drift check. Set the absolute output path in `SCHEMA_DOCS_DIR` and the PostgreSQL service network in `SCHEMA_DOCS_NETWORK`. |
| `make schema-gen-db` | Rebuilds the owner's throwaway database (`gen_schema`, or `gen_schema_wt<N>` while a slot is held) from this branch's migrations. | Prerequisite of `dump-schema`, `gen-db-schema` and `gen-dao`. Drops the whole database. The name comes from the held slot (`db-slot env`), and no `make` variable changes it. Waits while another generation uses the database. |
| `make dump-schema` | Executes schema dump. | Used as preprocessing for SQLC generation and DML merge. Runs `schema-gen-db` and dumps that database. |
| `make dump-schema-ci` | Executes `cmd/main.go dump-schema` directly without Docker. | CI target |
| `make gen-dao` | Regenerates the GORM Gen models and DAOs under `internal/infrastructure/rdb/dao/gen/`. | Runs `schema-gen-db` and reads every table of that database except `schema_migrations`, so a new migration needs no list to be edited. Also run by `gen-query`. |
| `make gen-dao-ci` | Regenerates them from the database named by `DB_NAME`, without Docker. | CI target |
| `make sql-fix-collation` | Reindexes one database this checkout owns and refreshes its collation version. | Uses the local database unless `DB=<name>` names another one this checkout owns; a worktree without a slot is refused. For `template1`, run `fix-collation --database template1` directly. |
| `make sql-fix-collation-ci` | Executes collation fix directly without Docker. | CI target. Takes `DB=<name>` without checking who owns it. |
| `make db-ensure` | Creates the database named by `DB` if it does not exist, then initializes the `pg_trgm` extension. | Idempotent. Requires a database owner. |

### DML merge related

| Command | Description | Notes |
| --- | --- | --- |
| `make merge-dml` | Executes all DML merge processes. | Executes `merge-dml-repo` → `merge-dml-qs` → `merge-dml-sysq` → `merge-dml-cs`. |
| `make merge-dml-repo` | Merges DML for Repository. | None |
| `make merge-dml-qs` | Merges DML for Query Service. | None |
| `make merge-dml-cs` | Merges DML for Command Service. | None |
| `make merge-dml-sysq` | Merges DML for System Query. | None |
| `make merge-dml-core type="<type>" work-dir="<dir>"` | Executes DML merge for specified type. | Calls `make merge-dml-ci-core` via Docker container. |
| `make merge-dml-ci` | Executes all DML merge processes directly. | CI target |
| `make merge-dml-ci-repo` | Merges DML for Repository. | CI target |
| `make merge-dml-ci-qs` | Merges DML for Query Service. | CI target |
| `make merge-dml-ci-cs` | Merges DML for Command Service. | CI target |
| `make merge-dml-ci-sysq` | Merges DML for System Query. | CI target |
| `make merge-dml-ci-core type="<type>" work-dir="<dir>"` | Executes `cmd/main.go merge-dml` directly. | CI target |

Example:

```sh
make merge-dml-core type="repository" work-dir="/app"
```

### DB slot pool (worktree) related

A single shared Postgres serves every checkout, and a worktree leases a *slot* in it — its own
`wt<N>_local` / `wt<N>_test` databases plus the host ports the app binds. Without a lease the targets
fall back to `local` / `test` on the default ports, which is the single-checkout arrangement. The
invariants live in [db-worktree-pool.md](../docs/maintenance/db-worktree-pool.md).

| Command | Description | Notes |
| --- | --- | --- |
| `make slot-acquire` | Leases a DB slot and rebuilds the databases it hands out. | Runs `go run ./cmd/ db-slot acquire`, then `db-reinit` once per slot database. The two rebuilds are separate `make` invocations on purpose: `make` runs a target once per invocation, so a single one would run `db-reinit` once and leave the second database untouched. |
| `make slot-free` | Releases the held slot only, leaving the worktree in place. | The databases are kept, so re-acquiring is warm. Refused while a database target or a schema generation is using the slot. |
| `make slot-release` | Retires the worktree: stops the app and removes its local images, frees the slot, then removes the worktree, in that order. | Runs only in a linked worktree, as `db-slot env` reports it. When the release fails or its stop reaches the time limit, the worktree is not removed. |
| `make slot-status` | Shows what the slot pool is currently holding. | Useful after a failed `slot-acquire`, where the lease often succeeded even though the rebuild did not. |

## `.makefiles/sql` group

This group handles static analysis and auto-fix for SQL files.
Targets include Migration / DML / Seed SQL.

### SQL Lint related

| Command | Description | Notes |
| --- | --- | --- |
| `make sql-lint` | Executes SQL lint in batch. | Executes `sql-lint-migrations` → `sql-lint-dml` → `sql-lint-seed`. |
| `make sql-lint-migrations` | Lints migration SQL. | None |
| `make sql-lint-dml` | Lints DML SQL. | None |
| `make sql-lint-seed` | Lints seed SQL. | None |
| `make sql-lint-ci` | Runs every SQL category's lint in one container. | CI target. Depends on `sql-lint-migrations-ci` / `sql-lint-dml-ci` / `sql-lint-seed-ci`. |
| `make sql-lint-migrations-ci` | Executes `sqlfluff lint` on `database/migrations/`. | CI target |
| `make sql-lint-dml-ci` | Executes `sqlfluff lint` on `database/dml/`. | CI target |
| `make sql-lint-seed-ci` | Executes `sqlfluff lint` on `database/seed/`. | CI target |

### SQL Fix related

| Command | Description | Notes |
| --- | --- | --- |
| `make sql-fix` | Executes SQL auto-fix in batch. | Executes `sql-fix-migrations` → `sql-fix-dml` → `sql-fix-seed`. |
| `make sql-fix-migrations` | Auto-fixes migration SQL. | None |
| `make sql-fix-dml` | Auto-fixes DML SQL. | None |
| `make sql-fix-seed` | Auto-fixes seed SQL. | None |
| `make sql-fix-ci` | Runs every SQL category's auto-fix in one container. | CI target. Depends on `sql-fix-migrations-ci` / `sql-fix-dml-ci` / `sql-fix-seed-ci`. |
| `make sql-fix-migrations-ci` | Executes `sqlfluff fix` on `database/migrations/`. | CI target |
| `make sql-fix-dml-ci` | Executes `sqlfluff fix` on `database/dml/`. | CI target |
| `make sql-fix-seed-ci` | Executes `sqlfluff fix` on `database/seed/`. | CI target |

## `.makefiles/markdown` group

This group handles linting and auto-fixing of Markdown files.

| Command | Description | Notes |
| --- | --- | --- |
| `make md-lint` | Lints Markdown (markdownlint + mermaid syntax + skill-definition lint + document references). | Runs the Node checks inside the `node_tool_runner` container and the Go ones on the host. |
| `make md-fix` | Auto-fixes Markdown files. | Invokes `make md-fix-ci` inside the `node_tool_runner` container. |
| `make md-mermaid-lint` | Validates only the ` ```mermaid ` fences. | Invokes `make md-mermaid-lint-ci` inside the `node_tool_runner` container. |
| `make md-skill-lint` | Checks `.claude/**` definitions with `scripts/lint/skill-lint` (frontmatter / translation-pair structure / reference existence) and their `.codex/**` correspondence (skill / agent existence parity, Codex skill structure). Scope: [Skill Lint](../scripts/lint/README.md#skill-lint). | Runs on the host with `go run`. markdownlint never checks whether the prose matches reality, and nothing else notices a skill that landed on only one of the two environments. |
| `make md-premise-lint` | Mechanises the *No premise the document will outlive* rule from [docs/rules.md](../docs/rules.md) with `scripts/lint/premise-lint`. Fails when a document that survives template instantiation carries a self-reference that stops being true there; the phrases it looks for are declared in `scripts/lint/premise-lint/rules.go`. | Runs on the host with `go run`. A premise may be stated in `README*` / `docs/get-started/**`, which the setup rewrites or deletes, or inside a `boilerplate-only` / `sample-api` marker. Other senses of the same words are declared with a reason in `scripts/lint/premise-lint/allowances.go`.  <!-- boilerplate-only:line --> |
| `make md-doc-ref-lint` | Checks that ADR references and translation pairs actually resolve. | Runs `scripts/lint/doc-ref-lint` on the host with `go run`. |
| `make md-doc-ref-fix` | Fills the canonical slug into ADR references. | Runs `scripts/lint/doc-ref-lint -write` on the host with `go run`. |
| `make md-lint-ci` | Runs formatting and reference checks together. | CI target. |
| `make md-format-lint-ci` | Checks Markdown formatting and Mermaid syntax. | Selected by CI Gate for Markdown and lint-tool inputs. |
| `make md-reference-lint-ci` | Checks skill and documentation references and documentation premises. | Selected separately from formatting, including when referenced paths are removed or renamed. |
| `make md-markdownlint-ci` | Runs `markdownlint-cli2` over `MD_GLOBS` directly. | CI target |
| `make md-mermaid-lint-ci` | Validates ` ```mermaid ` fences with `scripts/lint/mermaid-lint/index.ts` (real `mermaid.parse`). | CI target. markdownlint never checks diagram grammar. |
| `make md-fix-ci` | Fixes `**/*.md` directly with `markdownlint-cli2 --fix`. | CI target. Excludes `vendor/`, `node_modules/`, `.git/`. |

## `.makefiles/security` group

This group runs local security scans (Trivy dependency / secret scan, gitleaks secret scan, zizmor Actions audit), mainly to reproduce a CI security finding on the developer's machine. Image scanning is CI-only (`image-scan.yaml`).

| Command | Description | Notes |
| --- | --- | --- |
| `make trivy-fs` | Scans library dependencies with Trivy fs. | Invokes `make trivy-fs-ci` inside the `go_tool_runner` container. |
| `make trivy-fs-ci` | Runs `trivy fs` directly. | CI target. Skips `vendor/` to match CI. |
| `make trivy-fs-release-ci` | Runs `trivy fs` including unfixed vulnerabilities. | CI target for the promotion gate; differs from `trivy-fs-ci` only by dropping `--ignore-unfixed`. |
| `make trivy-config` | Scans the Dockerfiles for misconfiguration. | Invokes `make trivy-config-ci` inside the `go_tool_runner` container. |
| `make trivy-config-ci` | Runs `trivy config` directly. | CI target. Gates at `CRITICAL,HIGH`; accepted exceptions live in `.trivyignore.yaml`. |
| `make trivy-license` | Lists dependency licences. | Invokes `make trivy-license-ci` inside the `go_tool_runner` container. |
| `make trivy-license-ci` | Runs `trivy fs --scanners license` directly. | CI target. Report-only; no severity threshold until a prohibited-licence policy exists. |
| `make trivy-secret` | Scans the working tree for secrets with Trivy. | Invokes `make trivy-secret-ci` inside the `go_tool_runner` container. |
| `make trivy-secret-ci` | Runs `trivy fs --scanners secret` directly. | CI target. The vulnerability targets pass `--scanners vuln` explicitly, so the secret scanner is a check of its own rather than a second view of theirs. No severity threshold; accepted detections are pinned per path in `.trivyignore.yaml`. Deliberately overlaps gitleaks: Trivy's curated rules false-positive less, gitleaks' regex / entropy net catches more. |
| `make trivy-image-ci` | Scans a built image for vulnerabilities. | CI target. Pass the image with `TRIVY_IMAGE=`. |
| `make trivy-image-gate-ci` | Fails on fixable `CRITICAL` / `HIGH` in a built image. | CI target. Pass the image with `TRIVY_IMAGE=`. |
| `make trivy-sbom-ci` | Matches a pre-generated SBOM against the vulnerability database. | CI target. Pass the file with `TRIVY_SBOM_FILE=`. |
| `make secret-scan` | Scans the working tree for secrets with gitleaks. | Invokes `make secret-scan-ci` inside the `go_tool_runner` container. |
| `make secret-scan-push` | Scans the lines added by each commit that the remote does not have yet, so a secret added in one commit and removed in a later one is found too. | Builds the diff with the host's git (`scripts/workflow/push-additions`) and pipes it to `make secret-scan-push-ci` inside the `go_tool_runner` container. The pre-push hook passes the pushed refs on standard input; run by hand, it scans `HEAD`. Set `REMOTE` (default `origin`) to push elsewhere. It fails when the range cannot be determined. For a false positive, add the printed fingerprint to `.gitleaksignore`. |
| `make secret-scan-push-ci` | Unpacks the tar on standard input and runs `gitleaks dir --redact` on it. | Called by `make secret-scan-push`. Uses the same `.gitleaks.toml` and `.gitleaksignore`. |
| `make secret-scan-ci` | Runs `gitleaks dir . --redact` directly. | CI target. Generated files are allowlisted in `.gitleaks.toml`. |
| `make secret-scan-history-ci` | Runs `gitleaks git . --redact` directly. | CI target, used by the weekly run. `dir` only sees the working tree, so it misses a secret that was committed and later deleted; `git` walks the whole history. |
| `make go-cooldown-gate BASE=<ref>` | Fails when the `go.mod` diff against `BASE` adds or upgrades a **direct** module published inside the cooldown window. | Runs on the host. `BASE` has no default on purpose: a stale one would silently narrow the diff until the gate inspects nothing. Go has no resolver-side cooldown, so this check is the guard rather than a detector for one. |
| `make go-cooldown-audit` | Reports every module in `go.mod` published inside the window, and fails on a bypass entry that has expired, reaches beyond three months, or matches nothing. | Runs on the host. The window itself never fails here — existing dependencies are grandfathered — but a lapsed bypass does, since its deadline arrives without `go.mod` changing. |
| `make tool-cooldown-gate BASE=<ref>` | Fails when the declaration diff against `BASE` — `mise.toml`, `mise.tool.toml`, and `python/*.in` — pins a tool version published inside its backend's window (14 days for a GitHub release, 7 for a package registry). Also fails when a `python/*.in` declaration and its `python/*.txt` lockfile name different versions. | Runs on the host; needs `mise` on PATH to resolve a short name's backend, and a `GITHUB_TOKEN` because the unauthenticated API cannot carry one run. Language runtimes are excluded as an accepted risk. |
| `make tool-cooldown-audit` | Reports every declared tool published inside its window, and fails on a bypass entry that has expired, reaches beyond three months, or matches nothing. | Runs on the host. Same grandfathering and same lapsed-bypass failure as the Go counterpart. |
| `make pnpm-cooldown-check` | Fails on a `minimumReleaseAgeExclude` entry with no deadline in `.github/pnpm-cooldown-bypass.toml`, a deadline that has expired or reaches beyond three months, a bypass entry matching no exclusion, or an exclusion naming a version the sibling `pnpm-lock.yaml` no longer resolves. | Runs on the host. There is no `gate` counterpart because pnpm's resolver already enforces the window on every install; what this checks is the exemption, whose deadline arrives without either file changing. |
| `make actions-zizmor` | Audits the workflow / composite-action definitions with zizmor and fails on a `high` finding. | Runs on the host. `--offline`, so it needs no network and no `GH_TOKEN`; the online audits are left to CI. Exceptions live in `.github/zizmor.yml`. |
| `make actions-zizmor-sarif-ci` | Writes every zizmor finding to stdout as SARIF. | CI target. Not filtered by severity, so code scanning keeps the full picture; call it with `make -s`. |
| `make actions-zizmor-gate-ci` | Fails on a `high` zizmor finding. | CI target. Same gate as `actions-zizmor` but with the online audits, which need `GH_TOKEN`. |

## `.makefiles/docker` group

This group holds the compose project / host port definitions shared by every target, lints
Dockerfiles with hadolint via the `go_tool_runner` container, and pins the `FROM` base images to
an immutable digest (supply-chain hardening).

### Compose project definitions (`compose.mk`)

`compose.mk` declares no target — it defines the variables the app / database groups build on, so it
is `include`d at the top of the top-level `makefile` (the "depended-on files" section). Defaults are
overridden by `.gobp-db-slot` when a DB slot is held (see `internal/cli/dbslot/README.md`).

| Variable | Default | Description |
| --- | --- | --- |
| `INFRA_PROJECT` | `gobp-shared` | Fixed compose project holding the single shared infra instance. |
| `APP_PROJECT` | `gobp-app-<directory name>` in a main checkout without a DB slot | Per-checkout compose project for the app layer, resolved by `db-slot env`. `gobp-wt-N` while a DB slot is held; empty in a linked worktree without one, where `COMPOSE_APP` stops. |
| `INFRA_SERVICES` | `database observability garage elasticmq dynamodb_local goaws` | Services that can only run on fixed ports, hence shared. |
| `APP_SERVICES` | `api_server mock_auth_server` | Services started per checkout. |
| `COMPOSE_INFRA` | `docker compose -p $(INFRA_PROJECT)` | Compose invocation for the infra layer. |
| `INFRA_NO_RECREATE` | `--no-recreate` in a worktree, while another checkout is in use, and when that cannot be determined; empty otherwise | Keeps a shared-infra container another checkout is using instead of re-creating it. Resolved inside the recipe by `db-slot infra-flag`, right before each `up` on the shared project (`infra-up` / `tools` / `realtime-reset`). A value on the command line wins over the check: an empty one (`make infra-up INFRA_NO_RECREATE=`) applies a definition change even while others are running. From the environment only `--no-recreate` is read, so a leftover empty value cannot drop the protection. |
| `COMPOSE_APP` | `docker compose -p $(APP_PROJECT) -f docker-compose.yaml -f docker-compose.attach.yaml --profile development` | Compose invocation for the app layer. `docker-compose.attach.yaml` points the app services at the shared infra via `host.docker.internal`. |
| `APP_LOG_TAIL` | `50` | Lines of the `api_server` log `app-up` prints when the API fails to come up. Raise it when the failure is older than the tail. |
| `API_HOST_PORT` / `MOCK_AUTH_HOST_PORT` | `8080` / `2010` | Published host ports of the API / mock auth server. |
| `DLV_HOST_PORT` / `PPROF_HOST_PORT` | `2345` / `6060` | Published host ports of the dlv debug / pprof endpoints. |
| `COMPOSE_PROJECT_NAME` | `$(INFRA_PROJECT)` | Default project for compose calls that don't pass `-p`, so DB tooling shares the infra network. |

### Dockerfile lint / image pin related

| Command | Description | Notes |
| --- | --- | --- |
| `make docker-lint` | Lints `docker/*/Dockerfile` with hadolint. | Invokes `make docker-lint-ci` inside the `go_tool_runner` container. |
| `make docker-lint-ci` | Runs `hadolint docker/*/Dockerfile` directly. | CI target. Ignored rules are in `.hadolint.yaml`. |
| `make compose-lint` | Checks the compose service declarations against the rules in [`scripts/lint/compose-lint`](../scripts/lint/README.md) — that every `APP_SERVICES` member declares a `healthcheck`, and that the tool runner override only names local images. Also checks that the inputs of the tool runner images can be read. | Runs on the host (`go run`), like `migration-lint`, because the decision is our own tool rather than an installed linter. Also runs in CI (`compose-lint.yaml`). |
| `make pin-images-resolve` | Resolves every registry reference — `FROM`, `docker-compose*.yaml` `image:`, and a workflow's `uses: docker://` and `services.*.image` — to its current digest and updates the `docker/images-pin.toml` lockfile. | Quarantines digests younger than `PIN_IMAGES_MIN_AGE_DAYS` (default 14; 0 disables). `PIN_IMAGES_ONLY` limits resolution to comma-separated `image:tag` keys and retains other existing pins; apply uses the same selection. `PIN_IMAGES_EXPECT` requires exact digests for every selected key. `PIN_IMAGES_ALLOW_FRESH` accepts comma-separated exact `image:tag=sha256:<64-hex>` exceptions. Needs registry access (`docker`). |
| `make pin-images-apply` | Pins those same four reference forms to `image:tag@sha256:...` from the lockfile (quarantined images stay tag-only). | None |
| `make pin-images-check` | Verifies those same four reference forms are pinned per the lockfile (no write). An `image:` built from a `${{ }}` expression is not a fixable reference and is skipped. | CI gate. |

## `.makefiles/openapi` group

| Command | Description | Notes |
| --- | --- | --- |
| `make gen-bundle-oapi` | Bundles split OpenAPI definitions into a single file. | Generates `openapi/openapi.gen.yaml` from `openapi/openapi.yaml`. |
| `make gen-api-docs` | Generates API documentation from OpenAPI definition. | None |
| `make oapi-lint` | Validates the OpenAPI definition with `redocly lint`. | Invokes `make oapi-lint-ci` inside the `node_tool_runner` container. |
| `make gen-bundle-oapi-ci` | Generates `openapi/openapi.gen.yaml` via `redocly bundle`. | CI target |
| `make gen-api-docs-ci` | Generates `docs/openapi/index.html` via `redocly build-docs`. | CI target |
| `make oapi-lint-ci` | Runs `redocly lint openapi/openapi.yaml` directly. | CI target |
| `make stamp-openapi-version` | Rewrites `info.version` from a release branch name. | Runs `scripts/codegen/stamp-openapi-version` on the host. Takes `REF=release/vX.Y.Z`, falling back to `GITHUB_REF_NAME`; any other ref is a no-op. |
| `make oapi-security-lint-ci` | Runs Spectral with the OWASP API Security ruleset. | CI target. Runs outside `node_tool_runner` so a spec-only check does not build the tool image; run `pnpm install --dir scripts --frozen-lockfile` first. |
| `make openapi-client-check` | Confirms the frontend generator (orval) can generate the SSE contract types (`DeliveryEvent` / `ControlEvent` / `StreamCursor`) from the bundled spec. | Invokes `make openapi-client-check-ci` inside the `node_tool_runner` container. Output goes to `tmp/openapi-client/` and is never committed. |
| `make openapi-client-check-ci` | Runs `tsx scripts/codegen/openapi-client-check` directly. | CI target. Same preparation as `oapi-security-lint-ci`. |

## `.makefiles/load` group

Host CPU is finite, but the number of checkouts working against it is not. When several worktrees each
run a gate sized for the whole host, the machine saturates and the gates start failing for reasons that
have nothing to do with the change under test — an untouched test times out, `golangci-lint` takes
17 minutes, `docker` stops answering. The cost is not the wall time; it is that a gate failure stops
being evidence about the code.

`.makefiles/load.mk` sizes the heavy gates from the number of open windows (`git worktree list`), so the
throttling happens without anyone remembering to ask for it. Three bands:

| Band | Trigger (default) | Behaviour |
| --- | --- | --- |
| `full` | fewer than 3 worktrees | Unchanged from before — tools use their own defaults and the whole host |
| `low` | 3 or more | Heavy gates get `CPU / windows` of parallelism and run at `nice -n 10` |
| `ci-first` | 5 or more | Throttled like `low`. `gate-fix` does nothing and leaves formatting to CI, and the heavy gates are meant to be left to CI as well |

The git hooks are the same in every band: they hold only the checks that are too late to fix after a push
([ADR-0089](../docs/adr/0089-local-hooks-irreversible-only.md)), and CI runs the rest.

| Command | Description | Notes |
| --- | --- | --- |
| `make load-status` | Prints the resolved band, window count, CPU share and the flags each tool will receive. | Start here when a gate is behaving unexpectedly |
| `make gate-fix` | The delegation point for auto-formatting; paths that run on every commit call this rather than `fix` directly. | Runs `make go-fix` unless the band resolved to `ci-first`, where it prints what it skipped instead. Formatting drift is one of the few things CI's lint catches without ambiguity, which is why this one may be delegated. |

Override the band explicitly with `GOBP_LOAD=full|low|ci-first` (e.g. `make go-lint GOBP_LOAD=low` to run
one heavy gate by hand while the band stays `ci-first`). The thresholds are `GOBP_LOW_THRESHOLD` and
`GOBP_CI_FIRST_THRESHOLD`. Their defaults, and the band resolution itself, live in
`scripts/agent/load-band` and are evaluated when a gate recipe runs rather than when make parses.

Only the Go lint, format and test targets are throttled. One-shot heavy work (image builds, code
generation, Trivy scans) is left alone — it is not what saturates a host, because nobody runs it in a loop.

## `.makefiles/go` group

### Go generation related

| Command | Description | Notes |
| --- | --- | --- |
| `make gen-go-code` | Executes Go code generation. | Runs `go generate ./...` inside a Docker container. |
| `make gen-go-code-ci` | Executes `go generate ./...` directly without Docker. | CI target |
| `make gen-sqlc` | Executes SQLC code generation in batch. | Executes `remove-generated-sqlc` → `sqlc-generate`. |
| `make remove-generated-sqlc` | Deletes existing SQLC generated code. | None |
| `make sqlc-generate` | Executes SQLC code generation. | None |
| `make remove-generated-sqlc-ci` | Deletes `*.gen.sql.go` under `$(SQLC_OUT)`. | CI target |
| `make sqlc-generate-ci` | Executes `sqlc generate -f sqlc.yaml` directly. | CI target |

### Go format / lint / dependency update related

| Command | Description | Notes |
| --- | --- | --- |
| `make fmt` | Formats Go code. | Executes `go fmt ./...`. |
| `make go-lint` | Executes static analysis via GolangCI-Lint. | None |
| `make go-lint-config-check` | Verifies that all three golangci configs parse (`golangci-lint config verify`). | CI runs it before the heavy lint. Only `.golangci.yaml` is consumed by a gate, so this is the one check the other two get (ADR-0088). |
| `make go-dao-typecheck-ci` | Checks, down to the types, that every package depending on GORM uses the generated DAO only in the allowed forms. Packages that generate or connect the DAO, and the PoC, are excluded by name. | CI target (`.makefiles/go/dao-typecheck.mk`), run by `go-lint.yaml` and `sample-removal-check.yaml`. Needs no DB. Fails when it finds no DAO operation, unless `DAO_TYPECHECK_FLAGS` has `-allow-empty`. |
| `make go-dao-typecheck-cover-ci` | Fails when the coverage of `scripts/lint/gormpoc-typecheck` alone is below `SCRIPTS_COVERAGE_THRESHOLD`. | CI target (`.makefiles/go/dao-typecheck.mk`), run by `go-test.yaml`. `cover-scripts` measures all tools together, which would hide it. |
| `make go-lint-fast` | Static analysis with `.golangci-fast.yaml` — only the rules whose violation propagates. | Not a gate; `go-lint` / CI decide. With `go-test-arch`, the light pair for when you need a local answer (ADR-0088). |
| `make go-fix` | Executes auto-fix via GolangCI-Lint. | None |
| `make tidy-lib` | Cleans Go module dependencies and updates `vendor`. | Executes `go mod tidy` and `go mod vendor`. |
| `make vendor-sync` | Regenerates `vendor` when it has drifted from `go.mod`. | Runs `go mod vendor` only when Go's own vendor consistency check fails, so it is a no-op in the normal case. Called by the `post-merge` / `post-checkout` hooks: `vendor` is gitignored, so the checkout that breaks is the one merely receiving someone else's `go.mod` change. |

### Go test related

| Command | Description | Notes |
| --- | --- | --- |
| `make go-test-arch` | Runs only `internal/architest`. | No DB required, ~1s. Carries the checks depguard cannot express (cross-aggregate import isolation, DI parity, route parity). With `go-lint-fast`, the light pair for when you need a local answer. |
| `make go-test` | Executes tests for CI. | Runs `go test` on packages excluding `gen` / `cmd` / `mock` / `apperror` / `scripts` (the `internal/cli` core is now included). |
| `make go-test-cached` | Executes tests locally with the test cache enabled. | For repeated local runs. Same excluded packages as `test`, but omits `-count=1` so cached results are reused. |
| `make gen-test-repo` | Executes tests and generates HTML coverage report. | Output is `docs/coverage/index.html`. |
| `make go-test-cover-ci` | Executes tests with coverage. | CI target, outputs `coverage.out`. |
| `make go-test-apperror-ci` | Runs the `internal/apperror` tests, which are left out of the coverage targets and run nowhere else. | CI target, run by `go-test.yaml`. |
| `make cover-gate` | Fails if total coverage is below the threshold. | CI gate. `COVERAGE_THRESHOLD` (default 90). Requires `coverage.out` (run `go-test-cover-ci` first). |
| `make gen-gormpoc` | Reverse-generates the PoC's GORM Gen models and DAOs from the test database of the slot this checkout owns: `idempotency_keys` and `outbox` from the migrated tables, and `gen/pg/` from the tables `txpoc/testdata/pg/schema.sql` creates in a temporary schema. Stops before connecting unless the resolved `DB_TEST` equals the slot's `DB_NAME_TEST`. | Runs the generator on the host against `localhost:5432` (`.makefiles/go/gormpoc.mk`). Needs `make slot-acquire`. |
| `make gen-gormpoc-ci` | Overwrites `internal/infrastructure/rdb/gormpoc/gen/` from the database named by both `GORMPOC_DB_TEST` and `GORMPOC_DB_NAME_TEST`. `gen/model/` and `gen/query/` are written only after the host, `current_database()` and both tables have been checked; `gen/pg/` comes from a temporary schema that is dropped afterwards. `GORMPOC_PG_DROPPED_OUT` instead writes only the DAO of the tables without one column, to an existing empty directory outside `gen/`. | CI target. CI requires the result to equal what is committed. |
| `make go-test-txpoc-ci` | Runs the tx-ownership PoC measurements (`^TestTxPoC` in `internal/infrastructure/rdb/txpoc` and `internal/di/module`) with `-json`, writing raw evidence under `TXPOC_RAW_DIR` (default `tmp/txpoc/raw`), then runs the `gormpoc/dbguard` tests. | CI target (`.makefiles/go/gormpoc.mk`). The raw evidence is never uploaded. |
| `make txpoc-evidence-verify-ci` | Checks the raw PoC evidence against `txpoc/testdata/expectations.json` — every required case present, none unexpected, no secret in any raw file — and only then writes the allowlisted copy to `TXPOC_VERIFIED` (default `tmp/txpoc/verified.json`). The verifier itself exits 2 when incomplete and 3 when a secret was found; `make` reports any failure as 2, so read the log for the reason. | CI target, run after `go-test-txpoc-ci`. |
| `make gormpoc-typecheck-ci` | Runs `scripts/lint/gormpoc-typecheck` on the PostgreSQL feature PoC's two DAO test files, and stores under `PGPOC_BUILD_DIR` (default `tmp/pgpoc/build`) what building and checking the deliberately wrong samples in `txpoc/testdata/pgneg` gave, including a build against a DAO generated without one column. Only a violation in the two DAO files, or a step that could not run, fails the target; the measurements compare the samples. Stops when `PGPOC_BUILD_DIR` already exists. | CI target (`.makefiles/go/gormpoc.mk`), run before `go-test-pgpoc-ci`. Reads the same variables as `gen-gormpoc-ci` and needs `jq`. |
| `make go-test-pgpoc-ci` | Runs the PostgreSQL feature PoC measurements (`^TestPgPoC` in `internal/infrastructure/rdb/txpoc`) with `-json`, writing raw records under `PGPOC_RAW_DIR` (default `tmp/pgpoc/raw`) and the test log to `PGPOC_TEST_LOG` (default `tmp/pgpoc/go-test.json`). Reads the samples' results from `PGPOC_BUILD_DIR`. | CI target (`.makefiles/go/gormpoc.mk`). The raw records are never uploaded. |
| `make pgpoc-verify-ci` | Classifies every expected case of `txpoc/testdata/pg_expectations.json` as `satisfied`, `conditional`, `failed` or `unverified` from the raw records and the test log, and writes the result to `PGPOC_VERIFIED` (default `tmp/pgpoc/verified.json`). The verifier itself exits 2 when a case is `failed` or `unverified`, and 3, writing nothing, when a raw file holds a secret; `make` reports any failure as 2, so read the log for the reason. | CI target, run after `go-test-pgpoc-ci` even when it failed. |
| `make go-test-auditpoc-ci` | Runs the SQL audit PoC (`^TestAuditPoC` in `internal/infrastructure/rdb/txpoc/audit/live`), writing what the libraries were measured to do under `AUDITPOC_RAW_DIR` (default `tmp/auditpoc/raw`) and one record per audited section under `AUDITPOC_RECORDS_DIR` (default `tmp/auditpoc/records`). | CI target (`.makefiles/go/auditpoc.mk`). Both output streams go to files beside the raw directory, never to the console. |
| `make auditpoc-records-verify-ci` | Fails when a value planted by the secrecy case appears in any output file, then checks the records against `txpoc/audit/testdata/audit_expectations.json` and writes `AUDITPOC_VERIFIED` (default `tmp/auditpoc/verified.json`) only when every one of them matches. A mismatch is printed as its reason and location, without the observed value. | CI target, run after `go-test-auditpoc-ci`. |
| `make go-test-txpoc-traced-ci` | Runs the `go-test-txpoc-ci` measurements again with the production query tracer attached and checks them against the same expectations, under `AUDITPOC_TRACED_DIR` (default `tmp/auditpoc/traced`). | CI target. Measurements that build their own connection keep running without the tracer. |
| `make go-test-scripts` | Executes the `scripts/` tool tests for CI. | `scripts/` is excluded from the coverage targets above, so its tests need their own entry point. Not part of `cover-gate`. `actions-shellcheck`'s tests need `shellcheck` on the host (installed by `install-tools`) and skip themselves without it; CI sets `REQUIRE_SHELLCHECK` so those skips fail instead. |
| `make go-test-fails` | Prints a `go test` log with everything that only reports success removed — `ok` lines, `[no test files]` lines, and every standalone `coverage:` line — with absolute paths shortened to repo-relative and the per-line `<job>/<step>/<timestamp>` prefix that `gh run view --log` adds stripped, which both shrinks each line and restores the line anchors the prefix would otherwise defeat. `LOG=` selects the log (default `tmp/ai-logs/go-test.txt`, the most recently published completed `ai-go-test` log); `LOG=-` reads stdin, so `gh run view --log-failed \| make go-test-fails LOG=-` narrows a CI log the same way. | The `coverage:` lines are the reason this exists: `go-test-cover-ci` and `gen-test-repo` pass every target package to `-coverpkg`, and `go test` repeats that whole list on each coverage report, so one failing run prints megabytes in which the failure is a handful of bytes. Dropping them costs nothing — `cover-gate` reads `coverage.out`, not stdout. A deny list, not an allow list: only lines that say nothing but "passed" go, so an unanticipated panic, build error, or race report still comes through, and the full log stays on disk. Reads a log; runs nothing. |
| `make cover-scripts` | Measures the total coverage of the `scripts/` tools and fails when it falls below `SCRIPTS_COVERAGE_THRESHOLD`. | Kept apart from `make cover-gate`: the tools have their own profile and threshold, so neither total can hide a drop in the other. Needs `shellcheck` on PATH: without it those tests skip and the total drops. The profile is deleted afterwards. |
| `make build-scripts` | Builds the `scripts/` tools into `scripts/bin/`. | The `-o scripts/bin/` is fixed here because `go build ./scripts/<tool>` run at the repository root drops a package-named binary of tens of MB into it, untracked. The output directory is git-ignored. |

### Go tool installation related

| Command | Description | Notes |
| --- | --- | --- |
| `make go-update` | Installs the Go runtime pinned in `mise.toml` via mise. See `docs/maintenance/go-upgrade.md`. | mise required |
| `make install-tools` | Installs the host tools pinned in [`mise.toml`](../mise.toml). | Uses the default mise environment. Docker and CI load the extra tools in [`mise.tool.toml`](../mise.tool.toml) with the `tool` environment. |
| `make activate-tools` | Executes `lefthook install` to set up Git hooks. | None |
| `make sync-versions` | Propagates the `mise.toml` go / node / python versions into `go.mod` and the Dockerfile `FROM` lines. | Referenced by the `docs/maintenance/go-upgrade.md` procedure. Runs `scripts/toolchain/sync-versions`. |

## `.makefiles/node` group

Two helper scripts are TypeScript, because each runs a library that exists only in JavaScript:
`mermaid-lint` and `openapi-client-check`. They run through `tsx` from `scripts/node_modules/.bin`.
Their decision logic lives beside each entry point so it can be tested without a repository to scan —
both are gates, and a broken gate reports a clean run rather than an error.

| Command | Description | Notes |
| --- | --- | --- |
| `make scripts-test` | Runs the unit tests for `scripts/**/*.ts` with coverage and no cache. | Invokes `make scripts-test-ci` inside the `node_tool_runner` container. Fails when coverage drops below the thresholds in `scripts/vitest.config.mts`. |
| `make scripts-typecheck` | Type-checks `scripts/**/*.ts`. | Invokes `make scripts-typecheck-ci` inside the `node_tool_runner` container. |
| `make scripts-test-ci` | Runs `pnpm --dir scripts run test` (`vitest run --coverage --no-cache`). | CI target |
| `make scripts-typecheck-ci` | Runs `pnpm --dir scripts run typecheck` (`tsc --noEmit`). | CI target |

## `.makefiles/python` group

The CLI tools this repository installs from PyPI are declared in `python/*.in` and locked, with a
sha256 hash per package, in `python/*.txt` ([ADR-0084 (mise-ssot-drift-gate)](../docs/adr/0084-mise-ssot-drift-gate.md)).
These targets regenerate the lockfiles; nothing installs from a `.in` file directly.

| Command | Description | Notes |
| --- | --- | --- |
| `make py-lock` | Recompiles every `python/*.txt` from its `python/*.in`. | Invokes `make py-lock-ci` inside the `python_tool_runner` container. Run it after changing a pin, and commit both files. |
| `make py-lock-ci` | Runs `uv pip compile --generate-hashes --universal` per declaration, resolving against the Python version `mise.toml` declares. | CI target |

## `.makefiles/agents` group

Targets that serve AI-assisted development itself rather than the application: the Closed Loop
feedback cycle, and the log directory the `ai-` targets described under [Conventions](#conventions)
write into.

Marks are written by `.agents/closed-loop/marks.sh` from hooks, skills and git hooks; the targets
here are the reading and the sending half. All of them run on the host, because a container does not
reach what they read: the marks live in the Git common directory, which is outside a linked worktree,
the transcripts are under the user's home directory, and `gh` needs the user's credentials.

| Command | Description | Notes |
| --- | --- | --- |
| `make closed-loop-report` | Reports the phase spans and the anomalies of the marked development windows. | Runs `scripts/agent/closed-loop` on the host. |
| `make closed-loop-send` | Sends the windows that have closed but have not been sent yet to the Feedback Issue. | Runs `.agents/closed-loop/send.sh` on the host. |
| `make closed-loop-send-dry` | Prints what would be sent without sending it. | `send.sh --dry-run`. |
| `make closed-loop-weekly` | Aggregates the Feedback Issues in a period and lists the questions they raise. Covers the latest completed Monday-to-Sunday week in JST by default; `FROM=` / `TO=` set the period. | Runs on the host: it calls `gh` with the user's credentials. |
| `make clean-ai-logs` | Removes `tmp/ai-logs/`, where `make ai-<target>` leaves the output it kept out of the console. | The directory is git-ignored and per-worktree, so this affects only the checkout it runs in. |

## `.makefiles/graphify` group

[graphify](https://github.com/graphify/graphify) turns the repository into a knowledge graph under
the ignored Graphify output directory. Actions publishes a reader bundle and a regeneration seed.
The seed carries the manifest and the pinned semantic cache. The AST cache and machine-specific
state stay on the machine that produced them. The artifact check rejects unexpected files and
machine-local paths before publication.

The extraction prompt ships with the locked Graphify version.
[`.agents/graphify/spec-pin.toml`](../.agents/graphify/spec-pin.toml) records its fingerprint,
which identifies the semantic cache namespace accepted by the artifact check.
Graphify Check compares the pin with the Claude extraction prompt in the hash-locked wheel.
When that prompt changes, the next Graphify Sync on the branch does not reuse the earlier seed. It
logs the old and new pins, regenerates structure without a model, and publishes a seed with no
semantic commit. Every reader of that branch then fetches a graph without semantics until Graphify
Extract rebuilds the semantic cache for the new fingerprint, which it does by starting from
structure and extracting every document.

The build splits along what needs a model, and the two halves are produced in different places.
`graphify update` re-extracts changed code with tree-sitter, is deterministic, and runs unattended on
the release line (`graphify-sync.yaml`). Semantic extraction over docs needs a model and is driven by
an assistant, so it is manual: dispatch the `Graphify Extract` workflow, which is the canonical route
and runs on the repository's own token.

The publish targets are `production`, `release/*`, and `hotfix/*` once the workflow is present on the
branch. Actions retains the artifacts for 90 days. The authenticated host GitHub CLI can fetch the
shared graph without a model API key:

```sh
make graphify-source-branch
make graphify-fetch
```

`GRAPHIFY_BRANCH` takes precedence. Otherwise the tool uses the current public branch, follows open
same-repository PR bases from the worktree, or uses that worktree's public `origin` upstream when no
PR exists. Detached HEAD, ambiguous PRs, cycles, and lookup failures require an explicit branch.
An explicit branch must be one of the publish targets above. Any other value fails before GitHub is
queried.
The normal source target emits the branch on stdout. The `ai-` wrapper captures it in
`tmp/ai-logs/graphify-source-branch.txt`.

Check that the branch printed by the fetch matches the worktree base before querying the graph.
`graphify-out/shared/provenance.json` records the verified source commit, the actual graph
generation commit, and the confirmed semantic commit when available. The download prints the Actions
run ID and the freshness of the graph against HEAD, and writes the graph
under `graphify-out/shared/`, which is already ignored. When a newer run has no usable artifact, the
download names each run it skipped and the reason. A failed download preserves the previous
copy.

Freshness compares the graph's generation commit with HEAD:

| Value | Meaning |
| --- | --- |
| `一致` | The graph was built from HEAD. |
| `古い` | The graph was built from an ancestor of HEAD. |
| `先行` | The graph was built from a descendant of HEAD. |
| `分岐` | Neither commit is an ancestor of the other. |
| `不明` | A commit is missing, Git cannot compare the two, or a shallow clone shows neither as an ancestor of the other. |

`provenance.json` carries a `version`. Version 2 adds `graphifyVersion`, the version of the tool that
built the graph, and `generatedAt`, the UTC time at which the provenance was written. That time is for
display and does not enter the freshness. Version 1 artifacts stay readable. A checkout that predates
a version rejects it, and taking in the base branch resolves that. `promptPin`, `semanticCommit`, and
`semanticDiffBaseCommit` are null when the project keeps no semantic layer. To drop that layer,
delete the pin file and change `graphify-check`, which requires the pin in every mode.

Ask the graph through `make graphify-query`:

```sh
make graphify-query Q="transaction boundary"
make graphify-query Q="transaction boundary" GRAPH=graphify-out/shared/graph.json
```

It reads the local graph and falls back to the shared one, unless `GRAPH` names a file. It runs the
Graphify installed on this machine by `make graphify-install`, and fails naming that command when the
build is missing or differs from `python/graphify.txt`. `make graphify-fetch` downloads only the
graph data, so asking a question needs this local install as well. The
answer goes to stdout. The graph, its generation commit, and the freshness go to stderr. `Q` and
`GRAPH` are passed through the environment as written, so neither make nor the shell expands a `$` in
them; quote the question for your own shell as usual. Call it without the `ai-` prefix, because the
answer is the output. A question that matches nothing exits non-zero after printing that it did.

If no artifact remains, dispatch Graphify Sync against the public branch to regenerate
structure without a model. A manual Sync can start from structure
when the recent run search reaches its limit without a usable seed. A push-triggered Sync stops in
that case instead, so a usable seed in an older run is never discarded silently. Graphify Extract
has no such override: when the search reaches its limit, dispatch Sync first. Extract remains the
manual path to refresh semantics.

Running it locally instead is the escape hatch, not the default — the extraction is `/graphify
--update` in your own assistant session, so it spends *your* plan quota rather than the project's,
and there is deliberately no make target for it because make cannot invoke an assistant command. A
local run refreshes your working copy. The manifest keeps an `ast_hash` and a `semantic_hash`
per file precisely so the deterministic half can run as often as it likes without stamping the
semantic side — pending doc work accumulates rather than being masked. `make graphify-pending`
reads that accumulation and reports it in changed lines rather than file count, because a typo fix
and a rewritten ADR are not the same amount of work to re-extract.

| Command | Description | Notes |
| --- | --- | --- |
| `make graphify-source-branch` | Prints the public source branch for the worktree. | Accepts `GRAPHIFY_BRANCH` for an explicit source. |
| `make graphify-fetch` | Fetches the latest valid successful shared graph and matching metadata. | Uses the host Git and GitHub CLI. Saves to `graphify-out/shared/`. |
| `make graphify-install` | Installs the pinned Graphify on this machine, or replaces another version. | Runs `.claude/scripts/bootstrap-external-skills.sh`, which downloads packages from PyPI. The install is shared by every checkout on the machine and is unavailable while it is being rebuilt. Also writes the ignored `graphify` skill directories of this checkout. |
| `make graphify-query Q="<question>"` | Asks the graph with the pinned Graphify, using a budget of 8000 tokens. | Runs on the host and calls no model. `GRAPH=<path>` selects another graph. |
| `make graphify-update` | Re-extracts the code files whose content changed into `graph.json`. Deterministic and needs no model. | Invokes `make graphify-update-ci` inside the `python_tool_runner` container. The graph is updated on the release line by `graphify-sync.yaml`; locally this keeps your own working copy current. |
| `make graphify-export` | Converts `graphify-out/graph.json` into the deterministic `nodes.json` / `edges.json` / `metadata.json` triple. | Invokes `make graphify-export-ci` inside the `go_tool_runner` container. |
| `make graphify-check` | Verifies that Git tracks no Graphify output. | Runs on the host: the subject is the git index, not a toolchain. Called from the `Graphify Check` workflow. |
| `make graphify-check SPEC=<path>` | Also fingerprints the given `extraction-spec.md` and fails when it differs from the pin. | Run before an extraction. The prompt lives in the assistant's skill directory, which `bootstrap-external-skills.sh` writes into the checkout, so the extraction workflow verifies it there as well. |
| `make graphify-pending` | Reports how much semantic extraction is waiting: which documents changed since the last extraction, and by how many lines. | Reports only, never fails. The threshold is `GRAPHIFY_PENDING_THRESHOLD` (default 3000 changed lines, about 3% of the ~92,500-line document corpus) and exists to inform the decision to run `/graphify --update`, which needs a model. The count and the per-file breakdown are printed on every run regardless, so a small but consequential rewrite is still visible below the threshold. |
| `make graphify-update-ci` | Runs `graphify update .` directly. | CI target. The scan root is passed explicitly because graphify would otherwise recover it from `graphify-out/.graphify_root`, which holds a host path and is not tracked. |
| `make graphify-export-ci` | Runs the export directly with `go run ./scripts/agent/graphify-export`. | CI target |

## `.makefiles/docs` group

| Command | Description | Notes |
| --- | --- | --- |
| `make gen-portal-docs` | Generates Portal documentation. | Runs on the host with the Go toolchain, without a container. The same holds for the two targets below. |
| `make gen-docs-json` | Generates Portal documentation link JSON. | None |
| `make gen-portal-build` | Generates the static Portal index under `docs/portal/`. | Set `GITHUB_REPOSITORY=owner/repo` if `origin` uses a GitHub SSH host alias. |
| `make gen-portal-docs-ci` | Runs `go run ./scripts/docs/portal guides` directly. | CI target |
| `make gen-docs-json-ci` | Runs `go run ./scripts/docs/portal docs-json` directly. | CI target |
| `make gen-portal-build-ci` | Runs `go run ./scripts/docs/portal docs-json`, then `index`, directly. | CI target |
| `make gen-godoc` | Generates static godoc HTML into `docs/godoc/`. | None |
| `make gen-godoc-ci` | Runs godoc-static directly to generate static HTML. | CI target |

## `.makefiles/gen` group

| Command | Description | Notes |
| --- | --- | --- |
| `make gen` | Executes all code and documentation generation in batch. | Executes `gen-api` → `gen-query` → `gen-docs`. |
| `make gen-api` | Executes API-related generation in batch. | Executes `gen-bundle-oapi` →  `gen-api-docs` → `gen-go-code`. |
| `make gen-docs` | Executes documentation-related generation in batch. | Executes `gen-portal-docs` and `gen-docs-json`. Use `gen-portal-build` to preview the static index. |
| `make gen-all-docs` | Generates local documentation previews. | Executes `gen-api-docs`, `gen-db-schema`, `gen-docs`, and `gen-test-repo`, in that order: the portal index links the DB report only when it already exists. Pages CI generates its own copy of the DB report. |
| `make gen-query` | Executes SQLC and DAO code generation and the DB schema page in batch. | Executes `dump-schema`, `gen-db-schema` and `gen-dao` → `merge-dml` → `gen-sqlc` → `fmt`. The narrower `gen-query-*` targets leave the schema page alone. |
| `make gen-query-repo` | Executes SQLC code generation for Repository. | Executes `dump-schema` → `merge-dml-repo` → `gen-sqlc`. |
| `make gen-query-qs` | Executes SQLC code generation for Query Service. | Executes `dump-schema` → `merge-dml-qs` → `gen-sqlc`. |
| `make gen-query-sysq` | Executes SQLC code generation for System Query. | Executes `dump-schema` → `merge-dml-sysq` → `gen-sqlc`. |

## `.makefiles/github` group

### GitHub Actions lint / pin related

| Command | Description | Notes |
| --- | --- | --- |
| `make actions-lint` | Lints workflow definitions with actionlint, shellchecks the `run:` scripts of every composite action, compares the pull request triggers with their declaration, then runs the five workflow checks: no job posting a PR comment receives a secret, no comment body is wrapped in a fixed-length fence, every job defines what happens when it is cut off, `setup-mise`'s pins agree, and the ruleset's required checks always start. | Runs `make actions-actionlint-ci`, `make actions-shellcheck-ci`, `make shell-lint-ci` and `make pr-checks-check` in `go_tool_runner`, which carries the pinned actionlint and shellcheck, and `make actions-workflow-lint-ci` on the host. |
| `make actions-comment-secret-lint` | Runs the PR-comment secret check alone. | Runs on the host, the same as `make actions-comment-secret-lint-ci`. |
| `make actions-comment-fence-lint` | Runs the PR-comment fence check alone. | Runs on the host, the same as `make actions-comment-fence-lint-ci`. |
| `make actions-cutoff-lint` | Runs the job cut-off check alone. | Runs on the host, the same as `make actions-cutoff-lint-ci`. |
| `make actions-shellcheck` | Extracts `runs.steps[].run` from every composite action under `.github/actions/**` and checks each `bash` / `sh` script with `shellcheck`; a step on any other shell is reported as skipped (`scripts/workflow/actions-shellcheck`). | Invokes `make actions-shellcheck-ci` inside the `go_tool_runner` container. Covers what `actionlint` cannot see: it only walks `.github/workflows`, and an `action.yaml` handed to it directly is parsed as a workflow. A `run:` written as a folded scalar (`>`) is rejected — write it as a literal (`\|`) — because folding drops the line breaks a finding's position is mapped back through. |
| `make shell-lint` | Checks every `*.sh` in the repository with shellcheck. | Invokes `make shell-lint-ci` inside the `go_tool_runner` container. |
| `make actions-mise-pin-lint` | Checks that `setup-mise`'s version, digest and cache key agree with each other. | Runs on the host, the same as `make actions-mise-pin-lint-ci`. |
| `make required-check-lint` | Checks the jobs that report the ruleset's required contexts, and the `pull_request` conditions that start them. | Runs on the host, the same as `make required-check-lint-ci`. |
| `make actions-lint-ci` | Runs actionlint, the composite-action shellcheck, the shell lint, the pull request trigger check, then the bundled workflow checks directly. | CI target. actionlint runs first on purpose: the workflow checks take job IDs, keys and expression syntax as written, and `actionlint` is what verifies them. |
| `make actions-workflow-lint-ci` | Runs the five workflow checks (secret / fence / cut-off / mise pin / required check) directly. | CI target. |
| `make actions-actionlint-ci` | Runs `actionlint` directly. | CI target. |
| `make actions-shellcheck-ci` | Runs `scripts/workflow/actions-shellcheck` directly. | CI target. |
| `make actions-comment-secret-lint-ci` | Fails when a job using `upsert-pr-comment` is passed a secret other than `GITHUB_TOKEN` (`scripts/workflow/pr-comment-secret-lint`). | CI target. Why the rule exists: [`.github/workflows/README.md`](../.github/workflows/README.md). |
| `make actions-comment-fence-lint-ci` | Fails when a `run:` block emits a fixed-length Markdown fence around a PR comment body, or the duplicated `fence_for` helpers diverge (`scripts/workflow/pr-comment-fence-lint`). | CI target. Why the rule exists: [`.github/workflows/README.md`](../.github/workflows/README.md). |
| `make actions-cutoff-lint-ci` | Fails when a job carries no `timeout-minutes`, or a step calling `upsert-pr-comment` has an `if:` a cancelled job cannot reach (`scripts/workflow/actions-cutoff-lint`). | CI target. Why the rule exists: [`.github/workflows/README.md`](../.github/workflows/README.md). |
| `make shell-lint-ci` | Runs `go run ./scripts/workflow/shell-lint` directly. | CI target |
| `make actions-mise-pin-lint-ci` | Runs `go run ./scripts/workflow/actions-mise-pin-lint` directly. | CI target |
| `make required-check-lint-ci` | Runs `go run ./scripts/workflow/required-check-lint` directly. | CI target |
| `make pin-actions-resolve` | Resolves each `uses:` tag to its commit SHA and updates the `.github/actions-pin.toml` lockfile. | Quarantines refs younger than `PIN_ACTIONS_MIN_AGE_DAYS` (default 14; 0 disables). `PIN_ACTIONS_ONLY` limits resolution to comma-separated `owner/repo@tag` keys and retains other existing pins; apply uses the same selection. `PIN_ACTIONS_EXPECT` requires exact SHAs for every selected key. `PIN_ACTIONS_ALLOW_FRESH` accepts comma-separated exact `owner/repo@tag=<40-hex-sha>` exceptions. |
| `make pin-actions-apply` | Pins `uses:` to `@<sha> # <tag>` from the lockfile. | None |
| `make pin-actions-check` | Verifies `uses:` are pinned per the lockfile (no write). | CI / pre-push gate. |
| `make egress-apply` | Writes `.github/egress.toml` into the `with:` block of every job's bullfrog step. | The classes and how to add a host: [`.github/workflows/README.md`](../.github/workflows/README.md) § Runner Hardening. |
| `make egress-check` | Verifies every bullfrog step's `with:` block matches the SSOT and every `actions/checkout` step sets the committer email (no write). | CI / pre-push gate. |
| `make pr-checks-apply` | Writes `.github/settings/checks.json` into the `on.pull_request` block of each workflow it names. | How to declare a check: [`.github/workflows/README.md`](../.github/workflows/README.md) § Pull Request Triggers. |
| `make pr-checks-check` | Verifies every workflow's `on.pull_request` block matches the SSOT, every path it declares exists, and no declared check can be skipped on a pull request (no write). The SSOT can give a reason for a missing path or a skipped check. | CI gate. |
| `make line-checks-start` | Starts, on the tip of the checked-out branch, every check that `.github/settings/checks.json` does not exclude from the unfiltered run. Skips the ones that succeeded or are still running on that commit. | Uses your `gh` login. When to run it: [`.github/workflows/README.md`](../.github/workflows/README.md) § Unfiltered Run Before a Promotion. |
| `make line-checks` | Lists the result of each of those checks on the same commit, and fails unless every one succeeded. | Read-only. |
| `make ci-verdict PR=<n>` | Decides once, without waiting, whether every check that pull request needs has succeeded, and prints the head SHA when it has. | Read-only, on GitHub and in the working tree. Uses your `gh` login. Fails on a failed, cancelled or unfinished check, one that never started, a conflict, or a head or base that moved during the reading. A green CI Gate does not count. Does not look at review threads, reviews, checks outside GitHub Actions, or new static analysis findings. |
| `make ci-queue [WORKERS=<n>]` | Lists every open pull request in the order its CI started, with the state and the number of runs on its current head, then the number of runs waiting across the repository. With `WORKERS`, also prints how many pull requests may run CI at once (`WORKERS` kept between 3 and 5) and how many of those slots are free; a negative number is the excess. | Read-only. Uses your `gh` login. States: `scripts/workflow/README.md`. |
| `make ci-hold PR=<n>` | Cancels the unfinished runs on the current head of that pull request, CI Gate first, and waits until they have stopped. | Uses your `gh` login. `make ci-verdict` does not pass while a check it counts is cancelled. |
| `make ci-resume PR=<n>` | Reruns the cancelled runs on the current head of that pull request, CI Gate last. Successful runs are kept. | Uses your `gh` login. A rerun tests the merge commit of the original run, so a base that moved in the meantime is not covered. |

### Commit message lint related

| Command | Description | Notes |
| --- | --- | --- |
| `make commitlint COMMIT_MSG_FILE=<file>` | Lints a commit message with commitlint. | Invokes `make commitlint-ci` inside the `node_tool_runner` container. Wired to the `commit-msg` hook. The message file is copied under `tmp/` and handed over as a relative path, because in a `git worktree` the path git gives the hook lies outside the container's `.:/app` mount. `COMMIT_MSG_FILE` defaults to `git rev-parse --git-path COMMIT_EDITMSG`. |
| `make commitlint-ci COMMIT_MSG_FILE=<file>` | Runs `commitlint --edit <file>` directly. | CI target. |
| `make commitlint-range-ci COMMITLINT_FROM=<ref> COMMITLINT_TO=<ref>` | Lints every commit message in the range. | CI target, and the only route that reaches a message the `commit-msg` hook was bypassed for. Exits 2 when either ref is missing or the range is empty, so a broken ref cannot pass as a clean run. Has no `node_tool_runner` wrapper: the container mounts `.:/app` only, which leaves a worktree's gitdir outside it, and history cannot be copied in the way a message file can. |

### GitHub configuration related

| Command | Description | Notes |
| --- | --- | --- |
| `make gh-login` | Logs in to GitHub using `gh` command. | Uses browser-based authentication. |
| `make delete-all-labels` | Deletes all existing labels in the GitHub repository. | None |
| `make create-default-labels` | Creates default labels based on `.github/settings/labels.json`. | None |
| `make apply-branch-protection` | Creates or updates each named ruleset in `.github/settings/branch-protection.json`. | Other rulesets stay in place. See `.github/settings/README.md` for what to confirm before applying. |
| `make enable-workflows` | Enables every workflow left in `disabled_fork` state. | Idempotent. A newly created repository starts with all workflows disabled. |

### GitHub repository initialization related

#### `make setup-repo`

Executes repository initialization in batch.
Performs the following in order.

- `gh` login
- Create and push initial tag `v0.0.0`
- Create branches `develop` / `staging` / `production`
- Set GitHub default branch
- Apply branch rule set
- Initialize labels

The `git` / `gh` parts run through `scripts/repo/repo-setup` (`preflight` / `bootstrap` /
`prune-release-notes`); the label, rule set, and workflow steps stay as their own `make` targets, so
this target is the chain of the two.

This is the initial setup command when launching a new repository.

#### Setup helper commands

| Command | Description | Notes |
| --- | --- | --- |
| `make setup-replace-module OLD_MODULE=<old> NEW_MODULE=<new>` | Replaces Go module name in batch. | Updates `go.mod` and import paths.  <!-- setup-localize:line --> |
| `make setup-replace-app-metadata APP_NAME=<name> OPENAPI_TITLE=<title> COPILOT_TITLE=<title>` | Replaces application name and OpenAPI title in batch. | Reflected in README and OpenAPI definitions.  <!-- setup-localize:line --> |
| `make setup-replace-repository-reference REPOSITORY=<org/repo>` | Replaces repository references (GitHub URLs, etc.) in batch. | Updates links in README and documentation.  <!-- setup-localize:line --> |
| `make setup-replace-license-copyright COPYRIGHT_HOLDER=<name> [COPYRIGHT_YEAR=<year>]` | Updates LICENSE copyright notation. | Year is optional.  <!-- setup-localize:line --> |
| `make setup-replace-codeowners OWNERS='<owners>'` | Replaces the owner of every rule in `.github/CODEOWNERS` in batch. | Takes `@user` / `@org/team` / an email, space-separated for several. Comment lines are left untouched, so the header keeps its example.  <!-- setup-localize:line --> |
| `make setup-verify` | Verifies the localization landed, then removes the localization tooling. | Runs `scripts/setup/verify-setup`; expects the Phase 5 values in the environment.  <!-- setup-localize:line --> |
| `make setup-remove-boilerplate-identity` | Removes what only holds while this repository is a boilerplate. | Scans the repository for `boilerplate-only` markers and resolves each, deletes the boilerplate-only conventions doc, then removes itself. Preview with `DRY_RUN=1`. <!-- boilerplate-only:line --> |
| `make setup-remove-sample-api` | Removes the sample API (`user`/`product`/`order`) in batch. | Deletes, then runs `db-local-reinit` / `db-test-reinit` → `gen-api` → `gen-query` → `tidy-lib` → `fix` → `lint`, and verifies the removal. The DB rebuild drops every table in the `public` schema of the local and test DBs, and `tidy-lib` drops the direct dependencies the sample API was the only user of. **Requires the DB container (`database`) running**. Preview without changing anything with `DRY_RUN=1` (any non-empty value counts as preview, `0` included, so omit the variable entirely for a real run). <!-- sample-api:line --> |
| `make setup-remove-doc-language` | Resolves the documentation / skill translation pairs against `LANG_CHOICE` — `en` / `ja` fold into that language, `both` keeps the pairs and resolves the markers. | Runs on the host, not through the tool runner: it commits the whole fold at once and needs the host's git. Run it **before** every other removal — each removal tool carries paired declarations and prunes its own pair when the fold resolves it, while `make setup-verify` deletes a workflow this tool declares a string in, so a fold to one language attempted afterwards aborts. Preview with `DRY_RUN=1` (works on a dirty tree; the real run requires a clean one). <!-- lang-choice:line --> |
| `make setup-remove-licensed-scanners` | Removes the two scanners that need credentials or billing, committing once per product. | `SETUP_DRY_RUN_FLAG` reports what it would remove without writing. |

### Base branch resolution related

| Command | Description | Notes |
| --- | --- | --- |
| `make base-branch` | Prints the branch name of the latest release line (`release/vX.Y.Z`) on one line. | Reads `origin`'s live state with `git ls-remote` (`scripts/release/base-branch`), so a stale local `refs/remotes/origin/HEAD` — which `git fetch` never updates — and a GitHub default branch still pointing at an earlier release line both leave the answer unchanged. "Latest" means the numeric version comparison, not the commit date; the reasoning is in the package comment. Output carries no decoration so a caller can take it with `$(make base-branch)`; where a pull request already exists, its `baseRefName` is the authority and this is the fallback. |

### Release branch related

| Command | Description | Notes |
| --- | --- | --- |
| `make hotfix-patch` | Creates a hotfix branch from `production` and sets it as the default branch. | Advances patch by one based on the latest tag. Runs `scripts/release/release branch`, which aborts when the branch already exists on `origin` or the worktree is dirty. |
| `make branch-patch` | Creates a patch release branch from `production` and sets it as the default branch. | Advances patch version based on the latest tag. Runs `scripts/release/release branch`. |
| `make branch-minor` | Creates a minor release branch from `production` and sets it as the default branch. | Advances minor version based on the latest tag. Runs `scripts/release/release branch`. |
| `make branch-major` | Creates a major release branch from `production` and sets it as the default branch. | Advances major version based on the latest tag. Runs `scripts/release/release branch`. |

### Release tag related

| Command | Description | Notes |
| --- | --- | --- |
| `make tag-patch` | Creates a tag with incremented patch version and creates a GitHub Release. | Uses `.github/release/<version>.md` for release notes. Runs `scripts/release/release tag`, which syncs `production` to `origin` **before** looking for that file — the tag is cut from `production` HEAD, so the note has to exist there. |
| `make tag-minor` | Creates a tag with incremented minor version and creates a GitHub Release. | Based on the latest tag. Runs `scripts/release/release tag`. |
| `make tag-major` | Creates a tag with incremented major version and creates a GitHub Release. | Based on the latest tag. Runs `scripts/release/release tag`. |
