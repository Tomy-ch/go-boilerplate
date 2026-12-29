# driver

Overview: **Base driver layer for RDB (PostgreSQL / pgx) connections. Provides connection management, transaction boundaries, and sqlc execution adapters.**

This package is the **lowest-level DB access foundation in the Infrastructure layer**.

The Repository layer accesses the DB through this driver.

## Architectural Position

```mermaid
flowchart TB
    Usecase --> Repo["Repository"] --> Driver["Driver (this package)"] --> DB["PostgreSQL"]
```

Driver is the **lowest-level adapter for RDB connections**.

## Responsibilities

This directory provides the following functionalities:

- **DatabaseDriver abstraction** wrapping `pgxpool.Pool`
- **Transaction management (`tx.Manager`)**
- **Provision of pgx-based DBTX interface (sqlc compatible)**
- **Connection pool configuration**
- **Connectivity check at DB startup (fail fast)**

With this, the Repository layer can execute the same query code with either:

```mermaid
flowchart TB
    A["pgxpool.Pool"]
    B["Transaction (through Bridge)"]
```

## DB Initialization

Two constructors initialize the DB connection:

```go
func NewDB(...) (DatabaseDriver, error)                         // no query tracer
func NewTracedDB(..., tracer pgx.QueryTracer) (DatabaseDriver, error) // with query tracer
```

`NewTracedDB` is used by the application (DI) and wires the pgx query tracer at
`poolCfg.ConnConfig.Tracer`. `NewDB` (no tracer) is kept for tooling paths that do not need
query instrumentation (the seed command and the test kit). The migration command does not use
this pool: it opens its own connection through golang-migrate's pgx v5 driver from the same
connection URL (`DSNWithTimeZone`), so DSN construction stays here while the migration
connection's lifecycle stays with the migration command.

Processing details:

1. Initialize connection via `pgxpool.NewWithConfig()`
2. Configure connection pool
    - MaxConns
    - MinConns
    - ConnMaxLifetime
    - ConnMaxIdleTime
3. Attach the query tracer to `ConnConfig.Tracer` (only when provided)
4. Verify DB connectivity using `Ping`

If Ping fails, it returns an error at startup (**fail fast** design).

`DB_PING_TIMEOUT` is the budget for the whole of that sequence, not for `Ping` alone — pool creation
and `Ping` share one context. `pgxpool` also opens `MinConns` connections concurrently the moment the
pool is created, so those establishments compete with `Ping` for the same deadline. When many
processes build a pool against one database at the same instant (parallel `go test`, a fleet of
replicas cold-starting, reconnection after a failover), the budget can expire on queueing rather than
on a database that is actually unreachable. Tune `DBCONN_MIN_CONNS` / `DB_PING_TIMEOUT` per
environment for that shape of load rather than reading the failure as a broken database
(see `env/README.md`).

## DatabaseDriver

`DatabaseDriver` is an interface that abstracts `pgxpool.Pool`.

```go
 type DatabaseDriver interface {
     DBTX

     Begin(ctx context.Context) (pgx.Tx, error)
     Conn(ctx context.Context) (*sql.Conn, error)
     GormPool() GormPool
     Ping(ctx context.Context) error
     Close() error
     Stats() *pgxpool.Stat
 }
```

Purpose:

- Avoid direct dependency on `pgxpool.Pool`
- Enable mocking during tests
- Abstract transaction start

Implementation is provided by `dbDriver`.

`Conn` lends one connection of the same pool as a `*sql.Conn`; the transaction manager opens its transactions on it. The
`*sql.DB` behind it keeps no idle connections, so the pool stays the only place that limits and counts connections, and the
timeouts and the query tracer of the pool apply to it. `Close` first refuses new `Conn` calls, then waits until every borrowed
connection has been returned.

`GormPool` holds the one `*gorm.DB` of the pool. That `*gorm.DB` knows nothing about transactions, so only `Gorm(ctx, db)` can take
it out (see *GORM*).

## DBTX

`DBTX` is the **minimal interface required by sqlc**.

```go
 type DBTX interface {
     Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error)
     Query(ctx context.Context, query string, args ...any) (pgx.Rows, error)
     QueryRow(ctx context.Context, query string, args ...any) pgx.Row
 }
```

With this interface, sqlc can execute the same query code with either:

```mermaid
flowchart TB
    A["pgxpool.Pool"]
    B["Transaction (through Bridge)"]
```

## Transaction Transparent Layer

`New()` in `connection.go` is a **transaction-transparent adapter**.

```go
func New(ctx context.Context, db DatabaseDriver) DBTX
```

Behavior:

```mermaid
flowchart TB
    HasTx["Bridge exists in context"] --> ReturnBridge["Return Bridge (migration only)"]
    NoTx["No Bridge"] --> ReturnDB["Return pgxpool.Pool (DatabaseDriver)"]
```

With this, the Repository layer can execute queries without being aware of the difference between `DB` and `Tx`.

## GORM

`Gorm()` in `gorm.go` is what `New()` is for sqlc: it gives the GORM DAOs a connection that follows the transaction in `ctx`.

```go
func Gorm(ctx context.Context, db DatabaseDriver) *gorm.DB
```

- Inside `tx.Manager.Do`, the statements run on the `*sql.Tx` of the current attempt, the same connection and transaction as the
  sqlc DAOs that use the bridge. Outside, each statement borrows a connection of the pool and returns it when it ends.
- After the transaction has ended, a statement fails with `sql.ErrTxDone`, or with the error of `ctx` if `ctx` has ended too. It
  never falls back to the pool.
- Call it in every DAO method, and do not keep the result. It is bound to the transaction and the context it was made with.
- The pool has one `*gorm.DB`, shared by all requests. `Gorm` binds the transaction to a copy.
- GORM opens no transaction for a write, creates no savepoint, prepares no statement itself, and does not translate errors: pass
  the error to `pgerror.NormalizeError`. The SQL log of its session is discarded, because it would hold the arguments; the query
  tracer of the pool logs these statements.
- If `ctx` ends just before a statement is sent, the `database/sql` driver of pgx reports `driver.ErrBadConn`. The error of `ctx` is
  added to it, so a canceled request is classified as canceled and not as unavailable. This also holds if the connection was lost at
  the same time.
- These are defaults, and GORM lets a caller go around them. Do not call `Begin`, `Transaction`, `Commit` and `Rollback`,
  because `tx.Manager` starts and ends transactions; `SavePoint` and `RollbackTo`, because no savepoints are used; `Connection` and `DB`, which reach another connection; or `Session`, which can
  override the settings.
- Read one row with `Take`. `Find` and `Scan` return no error when there is no row. The exception is a generated DAO whose
  `Select` holds a renamed column (`As`) or all columns of a table (`ALL`), as when a joined column is read too: the DAO check
  rejects `Take` and `Find` there, so receive the row in a slice with `Scan` and treat an empty slice as no row.
  `Scan` does not add `LIMIT 1` as `Take` does: when the conditions can match more rows, add an order and `Limit(1)`.
- Do not use `Row` and `Rows`. Rows left open keep the connection, so the next statement in the transaction fails.
- Inside a transaction, if the code that a query runs before it returns rows panics or exits its goroutine, for example an argument's
  `driver.Valuer` or a query tracer, `*sql.Tx` keeps its own lock: the rollback waits forever, and the connection is not returned.
- The context given last is the one that counts, so name the query there: `WithContext(driver.WithQueryName(ctx, "..."))` for a
  generated DAO. For SQL written by hand, name it in the context given to `Gorm`. Product DAOs call `Raw` and `Exec` only
  in the forms of [*Fixed SQL*](../README.md#fixed-sql), and the DAO check rejects every other use.

### Lock wait limit

```go
func SetLocalLockTimeout(db *gorm.DB, d time.Duration) error
func ResetLocalLockTimeout(db *gorm.DB) error
```

- `SetLocalLockTimeout` limits how long a statement waits for a lock, until the transaction ends. `ResetLocalLockTimeout` goes back
  earlier, to the value the connection was opened with: `DB_LOCK_TIMEOUT`, or the default of the server when that is 0.
- Pass the result of `Gorm`. Outside a transaction both return an error and send nothing, because the setting would have no effect there.
- `d` is a whole number of milliseconds from 1 to 2147483647. 0 is refused, because PostgreSQL reads it as no limit.
- `SET` takes no parameter, so the number is sent as an argument of `set_config`, whose third argument `true` means the same as
  `SET LOCAL`. Keep statements that change a connection setting in this package, and add a function for each setting
  instead of one that takes a name.

## Bridge (migration only)

`Bridge` lets the sqlc-generated DAOs run inside a transaction that was opened on a `*sql.Conn`, so that they share one
connection and one transaction with the GORM DAOs. It exists only while the DAOs are being moved to GORM, and it is deleted when
no sqlc DAO is left. Do not build anything new on it. The transaction manager creates one for each attempt.

```go
b := driver.NewBridge(conn, cancelTx) // cancelTx cancels the ctx given to this transaction's BeginTx
err := func() error {
    defer b.End() // waits for running calls, as COMMIT and ROLLBACK do
    return fn(driver.WithBridge(ctx, b))
}()
// COMMIT / ROLLBACK
```

- It returns an error without sending SQL when the transaction has ended, when the connection has been returned, and when the
  same connection has open rows. It never falls back to the pool.
- Create one bridge per transaction, and share it between goroutines. Calls on it run one at a time, and `End` waits for the
  running call; calls that are waiting for their turn are refused. `COMMIT` and `ROLLBACK` wait for the same statement
  anyway. If a statement is still running when `fn` returns, the transaction stays open until it ends. Without the wait, a write that finishes after `fn` has returned could
  be committed.
- `Query` and `QueryRow` read every row before they return, so the whole result is held in memory.
- An open `*sql.Rows` whose result was empty is not counted as open rows. If another statement runs before its `Columns()` is read,
  `Columns()` returns the columns of that later statement. This comes from pgx, which reuses the storage of the column
  descriptions, and it happens on a plain `*sql.Tx` without the bridge too. Close the rows, or read the columns, first.
- `Rows.Conn()` returns nil.
- A row is converted after the statement has finished, so a conversion error is not recorded in the SQL trace or the query
  metrics, and it does not invalidate the statement and description caches of pgx.
- **While a statement runs, the bridge holds its own lock and the lock of the connection.** Using the same transaction, or calling `End`,
  from an argument's `driver.Valuer` or from a query tracer waits forever.

## Transaction Management

`tx.Manager` provides transaction boundaries in the Usecase layer.

```go
err := tx.Do(ctx, func(ctx context.Context) error {
    ...
})
```

Internally, it performs the following:

1. Check if Tx exists in context
2. If exists → **reuse existing Tx**
3. If not → **start new Tx**
4. Execute fn
5. Success → commit
6. error → rollback

- The transaction is a `*sql.Tx`, opened on one connection that is borrowed for each attempt and returned at its end.
- Use one transaction from one goroutine at a time, close the rows before the next statement, and finish every statement before
  `fn` returns.

This enables **safe handling of nested transactions**.

## Notes

### Transaction cleanup timeout

A rollback must run even if the request context is canceled.  
To achieve this, the transaction is opened on `context.WithoutCancel(ctx)`, and a timer cancels it when the rollback takes
longer than `cleanupTimeout`.

#### Why `context.WithoutCancel(ctx)`?

Cleanup must **not depend on the request lifecycle**.

- If the request is canceled (timeout / client disconnect), using the original `ctx` would cause:
  - the rollback to be canceled
  - transaction left open
  - connection not returned to the pool

Using `context.WithoutCancel(ctx)` ensures:

- cleanup always runs
- trace / logger / correlation ID are preserved

> Cleanup is about **attempting safely**, not guaranteeing success.

### Cancellation and COMMIT

The transaction does not inherit the cancellation of the request; it follows the request only at these points.

|When the request ends|Result|
|---|---|
|While waiting for a connection or for `BEGIN`|`fn` does not run, and the reason of the request is returned|
|While `fn` runs|Its statements stop, and the transaction is rolled back without sending `COMMIT`|
|After the check that follows `fn`|`COMMIT` is not interrupted, and its real result is returned|

`Do` returns `apperror.ErrOutcomeUnknown` when it cannot tell whether the transaction was committed: the response to `COMMIT` did
not arrive within `commitTimeout`, the connection was lost before an answer, or `COMMIT` returned an error other than the ones below. It is never
retried. These are not unknown, because nothing was committed:

- `40001` or `40P01` returned by `COMMIT`. PostgreSQL reports a conflict before it records the commit, so the transaction is
  retried like a conflict reported by an earlier statement
- a rollback that PostgreSQL reported (`pgx.ErrTxCommitRollback`)
- a `COMMIT` that was certainly not sent

#### About `cleanupTimeout` and `commitTimeout`

- Maximum time for `ROLLBACK` / `COMMIT`, counted from just before the call
- When it is exceeded while the statement waits for the server, the trace, the log and the query metrics record a timeout, not a
  cancellation
- Currently fixed to `5 seconds` each
- The wait for statements still running when `fn` returns is not included

These values are **not business configuration but a safety mechanism for infrastructure protection**.

- If too large:
  - Goroutine blocking
  - Connection pool exhaustion
- If too small:
  - Cleanup may not complete
  - More commits end as an unknown outcome

Therefore, they are intentionally kept as constants inside the driver and not exposed via environment variables.

### Always propagate Context

Transactions are stored in `context.Context`. Therefore, always propagate `ctx` to lower layers.

### Repository must use driver.New()

In the Repository layer:

```go
driver.New(ctx, db)
```

Use this to obtain `DBTX`. A DAO that uses GORM calls `driver.Gorm(ctx, db)` instead.

This allows transparent switching between `Tx` and `DB`.

## DSN Helpers (config.go)

Utilities for building DB connection DSNs. Each setting is escaped as its part of the URL requires, and an IPv6 host is put in brackets; `internal/config` rejects a `DB_HOST` that is not a single host name or IP address.

|Function|Description|
|---|---|
|`DSN(dbCfg)`|Build base connection URL|
|`DSNWithTimeZone(dbCfg, osCfg)`|Build connection URL with timezone|
|`DSNString(dbCfg)`|String version of `DSN`|
|`DSNStringWithoutPassword(dbCfg)`|String version of `DSN` without the password (pass it via `PGPASSWORD` etc. instead)|
|`DSNWithTimeZoneString(dbCfg, osCfg)`|String version of `DSNWithTimeZone`|

## NewTransactionManager

```go
func NewTransactionManager(db DatabaseDriver, dbCfg config.DatabaseConfig, logger logging.Logger, sleeper clock.Sleeper) tx.Manager
```

Constructor that implements `tx.Manager` (`internal/usecase/boundary/tx`) for the Usecase layer.
`Do` retries the whole transaction a bounded number of times on `serialization_failure` (40001) /
`deadlock_detected` (40P01), using `sleeper` for exponential backoff + full jitter (`pkg/retry`). The
retry bound and backoff come from config (`DB_TX_MAX_RETRIES` / `DB_TX_RETRY_BASE_BACKOFF` /
`DB_TX_RETRY_MAX_BACKOFF`); non-positive values fall back to built-in defaults. See the `tx` boundary
README for the `fn`-idempotency contract. The two codes are retried also when `COMMIT` returns them; its other errors are not
(see *Cancellation and COMMIT*).

## Query Tracer (query_tracer.go)

`NewQueryTracer` builds the `pgx.QueryTracer` that is wired at `ConnConfig.Tracer`. It embeds
`otelpgx` for OpenTelemetry spans and adds query logs: success at Info (with latency), slow
queries at Warn, and failures at Error.

|Type / Function|Description|
|---|---|
|`NewQueryTracer`|Build a `pgx.QueryTracer` (receives DB / Observability config, otelpgx tracer, `QueryRecorder`, Logger, LogFieldBuilder)|
|`queryTracer`|Embeds `*otelpgx.Tracer`; overrides `TraceQueryStart` / `TraceQueryEnd` to add logging and query metrics, and every hook that receives an error to rebuild its text|

Features:

- OpenTelemetry span per query via `otelpgx` (with semconv DB attributes; batch / copy covered too)
- **Info log** on successful completion (with latency)
- **Error log** on query failure (in addition to `span.RecordError`)
- Error text rebuilt by [`pgerror.SafeError`](../pgerror/README.md) before it reaches a span or a log, so it never carries the SQL arguments
- **Slow query Warn log** when `DB_SLOW_QUERY_WARN_THRESHOLD` is exceeded
- Omission of the argument count from the query log via `OBS_MASKED_DB_QUERY_ARGS` (the argument values are never logged)
- `args_count` counts only the arguments of the statement. The result format setting that `database/sql` puts in front of them is
  left out, so the count is the same for sqlc and GORM
- **Query metrics** recorded on every `TraceQueryEnd` via an injected `QueryRecorder` (implemented in the `metrics` package)

## Query Metrics (query_metric.go)

`TraceQueryEnd` records DB query duration / errors through a `QueryRecorder`. The interface and
its `QueryAttrs` value live in this package (the consumer) so the `metrics` package can implement
it without an import cycle (`metrics` already imports `driver`).

|Type / Function|Description|
|---|---|
|`QueryRecorder`|Interface called once per query end with the assembled `QueryAttrs`|
|`QueryAttrs`|Low-cardinality observation attrs (query name / operation / status / error class / duration) — never SQL text or bind values; `QueryName` is kept as given, so whoever names a query must keep secrets and runtime values out of it|
|`WithQueryName(ctx, name)`|Set the `query_name` label explicitly (e.g. `"user.find_by_id"`), for SQL that does not go through sqlc or to override the automatic name|

How the attrs are derived:

- `query_name`: the name set by `WithQueryName` → the query name sqlc writes on the first line of generated SQL (`-- name: ListActiveUsers :many` → `ListActiveUsers`) → `unknown`. The first line is used only when the whole line has that form and the name is at most 64 ASCII letters, digits or underscores. An empty `WithQueryName` counts as unset. `BEGIN` / `COMMIT` and other statements without that line stay `unknown` unless the context carries an explicit name
- `operation`: from the SQL leading token only → `select` / `insert` / `update` / `delete` / `begin` / `commit` / `rollback` / `copy` / `other` (leading comments are skipped; `WITH` counts as `select`)
- `status`: `success` / `error`; `pgx.ErrNoRows` is treated as `success` and is not counted as an error
- `error_class`: derived via `pgerror` → `constraint` / `timeout` / `retryable` / `connection` / `unknown` (`retryable` = `serialization_failure` (40001) / `deadlock_detected` (40P01), i.e. retryable transaction conflicts). `pgx.ErrNoRows` is `success`, so it never appears here.

The Prometheus metric definitions (`rdb_query_duration_seconds`, `rdb_query_errors_total`) live in
`internal/infrastructure/rdb/metrics`. Queries generated by sqlc get their name automatically, so callers
set nothing. SQL that does not go through sqlc is named with `driver.WithQueryName(ctx, "...")`; pass only
a fixed string. Never put a runtime value in that name or in the `-- name:` line, because it becomes a label as is. Batch and copy operations are not recorded in these metrics.

Test how a name is chosen with unit tests, and that it reaches Prometheus with a real-DB test running generated queries.
