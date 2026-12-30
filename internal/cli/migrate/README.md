# migrate-up / migrate-down

Manages database schema migrations. `migrate-up` applies pending migrations; `migrate-down` rolls back applied migrations (all by default, or a given number of steps).

## Commands

```text
migrate-up
migrate-down
```

## Flags

|Flag|Default|Description|
|---|---|---|
|`--steps`|`0`|Number of migrations to apply relative to the current position. `0` applies all; a positive integer applies that many steps. Negative values are rejected.|
|`--database`|`""`|Target database name (e.g. `local`, `test`). When empty, the configured default is used.|

`--steps` is a **relative step count**, not an absolute target version. For example `migrate-up --steps 2` advances two migrations from the current position; `migrate-down --steps 2` rolls back two.

## Usage

```bash
# Apply all pending migrations
./server migrate-up

# Apply the next 2 migrations only
./server migrate-up --steps 2

# Roll back all migrations
./server migrate-down

# Roll back the last 2 migrations
./server migrate-down --steps 2

# Target a specific database
./server migrate-up --database test
```

## Notes

- Migration files are located in `database/migrations`.
- **Use `migrate-down` with caution in production** -- it can cause data loss. Always back up the database first.
- Never modify existing migration files; always create a new one.
- A full `migrate-down` (no `--steps`) automatically reconciles a `dirty` database at its current version before rolling back, so a previously failed migration does not block the rollback. The exception is a failure while rolling back the first migration: no version is left to reconcile, and the rollback keeps failing until the `dirty` state is cleared by hand.
- With `--steps 0` (the default), already being at the newest migration, or having none applied to roll back (`ErrNoChange`), is treated as success.
- With a positive `--steps`, the command fails when it cannot move that many steps. If no migration is left in that direction, golang-migrate returns `os.ErrNotExist`. If it runs out partway, it returns `ErrShortLimit`, and the steps already taken stay in place.
- The command connects through golang-migrate's pgx v5 driver, building the connection URL from the same settings as the application (scheme switched to `pgx5`). Give it the role that owns the tables, because the application role cannot change them. It does not share the application's connection pool or transaction management. If the URL cannot be interpreted, the error names the settings to check and leaves out the URL, because the URL contains the password.
- The run function that obtains the migrator closes it once the migration finishes, whether the migration succeeded or not, except after a lock timeout (below). A migration error takes precedence over a close error; a close error alone is logged and does not fail the command. If building the migrator fails partway, it returns nothing to close, and whatever was opened is reclaimed when the process exits.
- An advisory lock keeps concurrent runs from migrating at the same time. It is taken while the migrator is being built and, separately, for each migration operation; between them another run can get in. Waiting while the migrator is being built has no deadline. Waiting for an operation is limited to 15 seconds. What is left to apply after the wait depends on what the other run applied. After the 15-second timeout the command exits without closing the connection, because closing would block until the other run releases the lock; the process exit reclaims it.
