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
    B["pgx.Tx"]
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
    B["pgx.Tx"]
```

## Transaction Transparent Layer

`New()` in `connection.go` is a **transaction-transparent adapter**.

```go
func New(ctx context.Context, db DatabaseDriver) DBTX
```

Behavior:

```mermaid
flowchart TB
    HasTx["Tx exists in context"] --> ReturnTx["Return pgx.Tx"]
    NoTx["No Tx"] --> ReturnDB["Return pgxpool.Pool (DatabaseDriver)"]
```

With this, the Repository layer can execute queries without being aware of the difference between `DB` and `Tx`.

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

- Uses pgx.Tx for transaction management.

This enables **safe handling of nested transactions**.

## Notes

### Transaction cleanup timeout

A rollback must run even if the request context is canceled.  
To achieve this, the rollback uses the following pattern:

```go
context.WithTimeout(
    context.WithoutCancel(ctx),
    cleanupTimeout,
)
```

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

A commit is not cleanup: it runs on the request context itself, so canceling the request can interrupt it.

#### About `cleanupTimeout`

- Maximum time allowed for the rollback
- Currently fixed to `5 seconds`

This value is **not a business configuration but a safety mechanism for infrastructure protection**.

- If too large:
  - Goroutine blocking
  - Connection pool exhaustion
- If too small:
  - Cleanup may not complete

Therefore, it is intentionally kept as a constant inside the driver and not exposed via environment variables.

### Always propagate Context

Transactions are stored in `context.Context`. Therefore, always propagate `ctx` to lower layers.

### Repository must use driver.New()

In the Repository layer:

```go
driver.New(ctx, db)
```

Use this to obtain `DBTX`.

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
README for the `fn`-idempotency contract.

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
