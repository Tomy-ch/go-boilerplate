# Database Initialization SQL

`docker/database/sql/` stores SQL files for **initializing the database environment**.

These files are executed on PostgreSQL container startup via `docker-entrypoint-initdb.d` and perform setup required **before** migrations (database creation, extension installation, etc.).

## Current Files

|File|Description|
|---|---|
|`001-create-local-db.sql`|Create the local development database|
|`002-create-test-db.sql`|Create the test database|
|`003-prepare-local-db.sql`|Run `lib/prepare-database.sql` on the local database|
|`004-prepare-test-db.sql`|Run `lib/prepare-database.sql` on the test database|
|`lib/prepare-database.sql`|Create the roles, give the connected database and its tables to `app_owner`, and enable extensions|

`lib/prepare-database.sql` is not run by the container on its own, because the mechanism skips directories. `make db-ensure` and the CI jobs also run it, so a volume created before the roles existed gets them from `make db-init`.

## Roles

|Role|Login|Used by|
|---|---|---|
|`postgres`|yes|Container setup, creating databases, the slot pool, collation fixes|
|`app_owner`|yes|Migrations, seed, DAO and schema generation. Owns the databases and tables|
|`app`|yes|The application (`env/.env`, `env/.env.ci`, `env/.env.dast`). A member of `app_readwrite` only|
|`app_test`|yes|Go tests that use the database. A member of `app_owner`, and can create databases|
|`app_readwrite`|no|Receives the table privileges that the migrations grant|

The passwords are written in the SQL because they are for local and CI databases only.

## Execution Order

Files are executed in **ascending order of their numeric prefix** (e.g., `001-...`, `002-...`).

Execution is handled automatically by PostgreSQL's `docker-entrypoint-initdb.d` mechanism on first container startup.

These scripts create/extension-init only the fixed `local` / `test` databases. The DB worktree
pool (`cmd/db-slot`, core `internal/cli/dbslot`) creates its per-worktree databases
(`wt<N>_local` / `wt<N>_test`) dynamically **after** startup. `make slot-acquire` then prepares each
of them with `lib/prepare-database.sql`, through `make db-ensure`.
See `docs/maintenance/db-worktree-pool.md`.

Timezone is deliberately **not** set here. The `TZ` environment variable of the `database` service
makes it the cluster default at `initdb` time, which every database created later inherits, so no
script or tool has to repeat it. See `env/README.md` (Changing the Timezone).

## What Belongs Here

- Database creation (`CREATE DATABASE`)
- PostgreSQL extension setup (`CREATE EXTENSION`)
- Roles and permissions required for local/CI environments

## What Does NOT Belong Here

- **DDL (table definitions, schema changes)** → `database/migrations/`
- **Queries (data manipulation)** → `internal/infrastructure/rdb/`, written in Go with the generated DAO, or as fixed SQL where neither the DAO nor `daoexpr` can express them, or where they would change them in a way that matters
- **Seed data (test/dev initial data)** → `database/seed/`

## Rules

- Use 3-digit numeric prefixes for ordering (e.g., `001-...`, `002-...`)
- Make scripts **idempotent** where possible (`IF NOT EXISTS`) — scripts run on first startup but idempotency helps troubleshooting
- Do not apply directly to CI/production without following team policies
- Keep files to the **minimum required for environment initialization**
