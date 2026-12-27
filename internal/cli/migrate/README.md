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
- A full `migrate-down` (no `--steps`) automatically reconciles a `dirty` database at its current version before rolling back, so a previously failed migration does not block the rollback.
- `ErrNoChange` (already at the target position) is treated as success.
- The command connects through golang-migrate's pgx v5 driver, using the same connection URL as the application (scheme switched to `pgx5`). It does not share the application's connection pool or transaction management.
- The run function that obtains the migrator closes it once the migration finishes, whether the migration succeeded or not, except after a lock timeout (below). A migration error takes precedence over a close error; a close error alone is logged and does not fail the command. If building the migrator fails partway, it returns nothing to close, and whatever was opened is reclaimed when the process exits.
- Concurrent runs are serialized by an advisory lock, taken once while the migrator is being built and again for the migration itself. A run that starts while another is migrating waits at the first lock, without a deadline. If both have already been built, the later one waits at the second lock, for at most 15 seconds. What is left to apply after the wait depends on what the other run applied. After the 15-second timeout the command exits without closing the connection, because closing would block until the other run releases the lock; the process exit reclaims it.
