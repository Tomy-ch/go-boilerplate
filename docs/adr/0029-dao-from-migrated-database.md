---
status: accepted
date: 2026-12-30
deciders: [maintainers]
tags: [persistence, codegen, tooling]
---

# ADR-0029: Generate the DAO from a database built by the migrations

## Status

accepted

## Context

GORM Gen ([ADR-0027](0027-gorm-gen-dao.md)) reads tables from a live database. What it
generates is only as correct as that database. A development database can hold tables from
another branch or columns changed by hand, and generating from it would commit those
differences as code.

The schema is defined by a sequence of SQL migrations. Applying them in order is what the
migration tool does; a second reader of the same files would have to do that job again.

## Decision

`make gen-dao` generates from a **throwaway database**. The database is dropped, created again
with the extension the migrations need, and built by running every migration. The generator then
reads its tables and writes the models and the DAO.

- **Every base table of the default schema is generated**, except the migration tool's own
  `schema_migrations`. A new application table needs no registration.
- **The output is split in two**: `dao/gen/system/` for the tables that idempotency, the
  outbox and realtime delivery use, and `dao/gen/app/` for the rest. The first builds without
  the second, so removing every application table does not break it. The `system` tables are
  named in the generator, which fails if one is missing.
- **The output is replaced as a whole, after everything has been generated.** An error during
  generation leaves the previous output as it was, and a completed run leaves no file for a
  dropped table. If the replacement itself is interrupted, whoever ran it
  restores the directory from git.
- **The generator stops instead of guessing.** It fails on a column type that is not on its
  list, and when two tables of the same half would get the same Go name.

The same throwaway database is dumped to `database/gen/schema.gen.sql`. The dump is not an
input of the generator. The checker reads it to confirm that the DAO has the same tables and
columns and to learn which columns have a database default, and a reviewer reads it to see the
schema as a whole.

Both outputs are committed and never edited by hand. When a pull request changes a
path the check watches, such as the migrations or the generator, CI deletes the generated DAO
files, generates everything again from its own migrated database, and fails on any difference
([ADR-0096](0096-generated-artifact-drift-gate.md)).

## Consequences

### Positive Consequences

- The DAO always describes the schema the migrations produce, whatever the state of a
  developer's own database.
- The models, the DAO, the dump and the schema page are generated from the same migrated
  database, so they describe the same schema.
- Changing a query needs no generation. Only a change to the schema, the generator or its
  dependencies does.
- The committed dump lets a reviewer check the generated code without running a database.

### Negative Consequences

- Generation needs a running PostgreSQL. The migration files alone are not enough.
- Two branches that change the schema both change generated files. After one is merged, the
  other has to generate again even when nothing conflicts.
- A PostgreSQL type used for the first time has to be added to the generator's list, with a
  mapping when the default one would lose the value.

## Alternatives Considered

### Merge the SQL files and generate from them with a dumped schema

The position this decision replaces. A step joined the query files of each category into one
file, and sqlc read those files with the dumped schema. It was dropped together with sqlc:
queries are no longer files, so there is nothing to join. The dump remains, for the uses
above.

### Generate from the development database

Rejected: it is faster, but whatever was left in that database would be committed as code.

### Generate from the dump or the migration files, without a database

Rejected: the generator reads a database, and a second interpretation of the DDL could
disagree with PostgreSQL.

### Write the models by hand

Rejected: they would drift from the migrations.

## Notes

- Commands: `make gen-dao` generates the DAO; `make gen-query` also rebuilds the dump and the
  schema page.
- Generator: `scripts/app/dao-gen/` and `internal/infrastructure/rdb/dao/generator/`.
- Why the database is a throwaway one:
  [`docs/maintenance/db-worktree-pool.md`](../maintenance/db-worktree-pool.md).
- Related: [ADR-0026](0026-sql-schema-generated-queries.md),
  [ADR-0030](0030-append-only-immutable-migrations.md).
