# migrations

`database/migrations` stores **database migration files managed by golang-migrate**.

## File Generation

Generate new migration files with:

```bash
make new-migrate-<name>
```

Example:

```bash
make new-migrate-create_orders
```

This auto-generates a numbered up / down pair:

```text
000011_create_orders.up.sql
000011_create_orders.down.sql
```

## File Naming Convention

```text
{6-digit sequence}_{description}.up.sql    # Upgrade (apply)
{6-digit sequence}_{description}.down.sql  # Downgrade (rollback)
```

- Sequence starts at `000001`, zero-padded to 6 digits
- Description uses snake_case to briefly describe the change
- up and down must always be created as a pair

## Running Migrations

|Command|Description|
|---|---|
|`make db-migrate-up DB=<name>`|Apply all pending migrations|
|`make db-migrate-down DB=<name>`|Roll back every migration, also when the database is dirty|
|`make db-migrate-down-<n> DB=<name>`|Roll back the last `<n>` migrations|

Also available via CLI:

```bash
./server migrate-up
./server migrate-down
```

The command connects with `DB_USER` and `DB_PASSWORD`. Set them to the role that owns the tables (`app_owner` locally); the values in `env/.env` are for the application.

## Rules

- **Keep existing migrations' executable SQL and version identifiers immutable.** For
  formatting flagged by a lint or formatter, follow the mechanical comparison required in
  [Database Migration](../../docs/rules.md#database-migration).
- **Always create new files** — schema changes must be done via new migrations
- **Create up and down as pairs** — rollback is impossible without down
- **down must be the exact inverse of up** — table creation → DROP, column addition → DROP COLUMN. A role is the exception: it belongs to the whole cluster, so down revokes its privileges and leaves the role in place.
- **Be idempotent where possible** — use `IF NOT EXISTS` / `IF EXISTS`, except for a concurrent index build (below)
- **No gaps in sequence numbers** — CI detects gaps (`migration-check.yaml`)

## Building an index without blocking writes

Use `CREATE INDEX CONCURRENTLY` for an index on a table that running code writes to, and `DROP INDEX CONCURRENTLY` in its down file. A plain `CREATE INDEX` blocks writes to the table until it finishes. In the migration that creates the table, use the plain form.

- Put exactly one statement in the file. Two statements are sent as one transaction, in which `CONCURRENTLY` is not allowed.
- Leave out `IF NOT EXISTS` in the up file. A failed build leaves an invalid index of that name, and the clause would report it as success.
- Never run two migrators against one database at once, retries and manual runs included. They can deadlock.
- The build waits for transactions that write to the table, and later for older snapshots. A long transaction delays it but does not break it.
- Apply the migration and check that the index is valid before you deploy code that relies on it.

### Recovering from a failed run

Do not start with `migrate-down`: without `--steps` it rolls back every migration, even from a dirty database.

1. Stop automatic retries. Check in `pg_stat_activity` that no migration session is still running; it can outlive a killed migrator.
2. Take the direction from the command that failed, and the file from its log. If the log names no file, work it out from the direction and `version`: with `dirty` true, a failed up of N leaves N, and a failed down of N leaves the version before N; with `dirty` false, it is the next file in that direction. If you still cannot tell which file failed, do not clear the flag. Also work out the version the run was meant to reach: with `--steps`, that many files from the version before the run; for a `migrate-up` without it, the last file; for a `migrate-down` without it, no version, with every file rolled back.
3. Read `version` and `dirty` in `schema_migrations`.
   - `dirty` is true and `version` is the one step 2 gives for the failed file: go on to step 4.
   - `dirty` is false and `version` is still the one from before that file: its statement never ran, and the log may name no file. Go to step 7.
   - `dirty` is false and `version` is the one step 2 gives: the file finished. Change nothing for it, and go to step 7.
   - Anything else: stop and find out why.
4. Compare the index with the file: its table and definition (`pg_get_indexdef`), and `indisvalid` in `pg_index`. If an index of that name has another definition, stop and find out why.
5. Failed up: if the index is missing, run the up file's statement. If it is invalid, drop it with `DROP INDEX CONCURRENTLY`, then run the statement. Failed down: if the index is still there, run the down file's statement. With `psql`, set `ON_ERROR_STOP=1` so that a failure is not missed.
6. Check the index again. After a failed up it must be valid and have the file's definition; after a failed down it must be gone. Only then run `UPDATE schema_migrations SET dirty = false WHERE version = <version> AND dirty;` and check that it changed one row.
7. If `version` is not yet the one the run was meant to reach, run the files that are left in the same direction, with `--steps` set to their number. If it is, stop here. After a failed down, do not run `migrate-up`: it would apply the migration again.

## Reference-master table shape

A reference master (a table whose rows are fixed by migration and have no write API) carries these columns:

```sql
id UUID, name VARCHAR(100), code SMALLINT, sort_key SMALLINT, created_at TIMESTAMPTZ, updated_at TIMESTAMPTZ
```

`code` and `sort_key` both hold a small integer, which is exactly why the split has to be stated rather than
inferred. They answer different questions and move for different reasons:

|Column|What it is|Exposed by the API|
|---|---|---|
|`code`|A **static alias** for the row. Application code, SQL and API clients refer to the row by this, and its value never moves once assigned.|**Yes** — this is what a client sends and receives|
|`sort_key`|The **key that makes ordering idempotent**. `ORDER BY sort_key` is what fixes the display order, and it is free to move whenever the intended order changes.|**No** — the response's array order already carries it|

Both are `UNIQUE`. The consequence worth stating: **never order by `code`**. Ordering by `code` fuses the two
roles, so the only way to change the display order becomes renumbering `code` — which silently breaks every
client holding it as a constant and every query under `internal/infrastructure/rdb/` that matches on `code`.

A column that is not a reference master's ordering, but an order the *user* chooses and the API returns,
is neither of these — it is named `display_sort` to keep it out of the pair
above.

## CI Check

The `migration-check.yaml` workflow automatically verifies:

- No duplicate sequence numbers
- No gaps in sequence numbers
- up / down pairs are complete

## Notes

- Place only DDL (table definitions, schema changes), the grants on those tables and the rows of reference masters in this directory
  ([ADR-0032](../../docs/adr/0032-master-data-via-migration.md))
- Queries (data manipulation) belong in `internal/infrastructure/rdb/`, written in Go with the generated DAO, or as fixed SQL where neither the DAO nor `daoexpr` can express them, or where they would change them in a way that matters
- Seed data belongs in `database/seed/`
- Initialization SQL (DB creation, extension setup) belongs in `docker/database/sql/`
