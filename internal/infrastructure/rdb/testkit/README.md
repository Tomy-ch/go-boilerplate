## `testkit` Package

Overview: **A package that provides utilities for tests using RDB.**

It is mainly used for the following purposes.

- Easily create a test `DatabaseDriver`
- Execute tests within a transaction and always roll back

This package is a **support tool to make writing Repository and Infrastructure tests easier**.

## Purpose

The following problems occur in tests that use RDB.

- DB initialization code becomes lengthy each time
- Transaction management becomes complicated
- Data cleanup after tests is required

`testkit` provides the following features to solve these.

- Test DB initialization
- Automatic rollback transactions

## Architectural Position

```mermaid
flowchart TD
    A[Repository Test]
    B[testkit]
    C[driver]
    D[(PostgreSQL)]

    A --> B --> C --> D
```

`testkit` is a **test-only Infrastructure helper layer**.

## Provided API

### NewTestDB

```go
func NewTestDB(t *testing.T) driver.DatabaseDriver
```

Creates a test `DatabaseDriver` (shared singleton). Pass it directly to Repository / QueryService
constructors; SQL logging / tracing is applied at the driver connection level.

### NewTestTransactionRunner

```go
func NewTestTransactionRunner(t *testing.T) TransactionRunner
```

Creates a transaction manager for testing.

Internally, it uses:

```mermaid
flowchart TD
    A[config.MockConfigForTest]
    B[driver.NewTransactionManager]

    A --> B
```

### HoldSuiteSerialization

```go
func HoldSuiteSerialization(t *testing.T, db driver.DatabaseDriver)
```

Holds the suite-wide serialization for the calling test's whole duration, so the `CASCADE TRUNCATE`
another package's tests (a separate process) issue cannot run while it is held. It is released in
`t.Cleanup`.

The hold lives in a dedicated transaction, and the test's own transactions do **not** join the
serialization — joining would make them wait on the hold and they would never proceed.

Ordinary tests never need this: `WithinTx` performs the same serialization internally. Reach for it
only in a test that keeps **two transactions alive at once** — a lock-contention reproduction, for
example — which `WithinTx` (one transaction, always rolled back) cannot express. Hold it across the
whole test, including the rows it seeds: protecting only part of it leaves a window where a seeded
row is truncated away before the contention under test begins.

Acquiring the serialization has a deadline, here and in `WithinTx`. It covers beginning the
transaction and waiting for the lock, not the test body. When it passes, the test fails with an error
that names the serialization, and later acquisitions in the same process fail at once, so a database
that stops answering is reported instead of ending in the `go test` timeout.

### SendBackendPID / WaitUntilBlocked

```go
func SendBackendPID(ctx context.Context, db driver.DatabaseDriver, pid chan<- int) error
func WaitUntilBlocked(ctx context.Context, db driver.DatabaseDriver, waiterPID <-chan int, waiterEnd <-chan struct{}) error
```

Confirm that one transaction really waits on another's lock, in a test that keeps two alive under
`HoldSuiteSerialization`. The waiting side sends its connection's PID before the statement that should
block; the holding side calls `WaitUntilBlocked` and commits only after it returns. It asks PostgreSQL
(`pg_blocking_pids`), so the result does not depend on how long the test slept.

It returns an error when the waiter finishes without blocking, or does not start waiting in time.
Close `waiterEnd` when the waiting side ends, on failure too, so that the holder does not wait for the
full deadline.

### SetLocal / TruncateCascade / Savepoint / TransactionTime / ColumnNames / TryKeyShareLock

```go
func SetLocal(ctx context.Context, db driver.DatabaseDriver, s LocalSetting) error
func TruncateCascade(ctx context.Context, db driver.DatabaseDriver, table string) error
func Savepoint(ctx context.Context, db driver.DatabaseDriver) (func() error, error)
func TransactionTime(ctx context.Context, db driver.DatabaseDriver) (time.Time, error)
func ColumnNames(ctx context.Context, db driver.DatabaseDriver, table string) ([]string, error)
func TryKeyShareLock(ctx context.Context, db driver.DatabaseDriver, table string, id uuid.UUID) error
```

Operations that a test needs and the generated DAO cannot express. None of them accepts SQL: read and write rows through the
DAO. `SetLocal`, `TruncateCascade` and `Savepoint` need a transaction in `ctx` and return an error without one, so a
`ctx` without a transaction cannot empty a shared table for good. `TransactionTime` and `ColumnNames` use the transaction if there is one.

- `SetLocal` changes a PostgreSQL setting, such as `lock_timeout` or `TimeZone`, until the transaction ends.
- `TruncateCascade` empties a table and the tables that reference it. Call it in `WithinTxE` and return its error.
- `Savepoint` returns a function that goes back to the point where it was called, so a test can read rows after a statement failed.
- `TransactionTime` returns the time that a `now()` default writes in the same transaction.
- `ColumnNames` returns the columns of a table in the order of their definition. It takes a name without a
  schema and resolves it through `search_path`, so a temporary table hides a table of the same name. It returns an error when
  no table is found.
- `TryKeyShareLock` tries to lock one row `FOR KEY SHARE` without waiting, to check that another transaction holds it
  `FOR UPDATE`. That is the only lock it conflicts with, so it notices when the lock becomes `FOR NO KEY UPDATE`, which `FOR SHARE` would
  not. Pass a `ctx` outside that transaction; a `ctx` with a transaction is an error. In that transaction, do nothing else to the
  row: a `DELETE` or a change of its key takes the same lock. Only the row lock is not waited for: a table lock, such as that of a
  `TRUNCATE`, is, and its `lock_timeout` returns the same `55P03`. Success does not mean that the row is unlocked; to check
  that, lock it `FOR UPDATE NOWAIT` through the DAO, also with a `ctx` outside that transaction.

Add an operation here when tests of two or more packages need it. Keep one that a single test needs next to that test, as a
constant with a comment that says why the DAO cannot express it.

### NewObservedTestDB

```go
func NewObservedTestDB(t *testing.T, observe func(ObservedQuery), edits ...func(*config.Loader)) driver.DatabaseDriver
```

Creates a `DatabaseDriver` with its own connections that calls `observe` for every statement except
`BEGIN`, `COMMIT` and `ROLLBACK`, in the order they finish. `ObservedQuery` holds the name, the status and the error class that the query
metrics record. A statement without a `query_name` is named `unknown`, and that
includes the ones the test itself sends. Use it to check which statements a method sends, and that one is not sent after another fails.

`observe` runs before the method gets the statement's result, so a test can cancel the context between two statements.
`edits` changes the configuration, for example to limit the pool to one connection. `WithinTx` uses the shared
connections, so begin transactions with `driver.NewTransactionManager` on the returned driver. When statements run at the
same time, `observe` is called from several goroutines: synchronize it, and do not rely on the order.

### NewIsolatedSchema

```go
func NewIsolatedSchema(t *testing.T, tables ...string) IsolatedSchema
func (s IsolatedSchema) Name() string
func (s IsolatedSchema) Open(t *testing.T, logger logging.Logger, observe func(StatementRecord), edits ...func(*config.Loader)) driver.DatabaseDriver
```

For a test that must commit. `NewIsolatedSchema` creates a schema with empty copies of the listed `public` tables and drops
it when the test ends, so committed rows never reach the shared tables. `Open` returns a `DatabaseDriver` with its own
connections that see only that schema; call it again for a separate connection that checks the committed rows. `Name` returns
the schema's name, for a test that adds its own table or builds its connection with `driver.NewMeasuredDB`.

- Constraints keep their names. Foreign keys are copied only between the listed tables, so a reference to a table outside the
  list is not checked. Triggers are not copied.
- Only the search path keeps statements in the schema. SQL that names `public` still
  reaches the shared tables. A copied `serial` default advances the sequence of the original table; an `IDENTITY` column gets its
  own sequence.
- It takes the lock of `HoldSuiteSerialization` both to create and to drop the schema. Call it before `HoldSuiteSerialization`
  and outside `WithinTx`, and do not hold that lock in a parent test. Otherwise it waits for that lock until its deadline.
- `observe` gets the statements, `BEGIN`, `COMMIT` and `ROLLBACK` included, with the PID of the connection that ran it. Use the
  PID to check that a statement did not leave its transaction. The rules for `observe` and `edits` in `NewObservedTestDB` apply.
- Begin transactions with `driver.NewTransactionManager` on the returned driver. Use `WithinTx` whenever a rollback is enough.

## Transaction Execution

### TransactionRunner

```go
type TransactionRunner interface {
    WithinTx(fn func(ctx context.Context))
    WithinTxE(fn func(ctx context.Context) error)
}
```

### WithinTx

```go
func (t *testTxRunner) WithinTx(fn func(ctx context.Context))
```

Executes the specified function **inside a transaction**.

Processing flow:

```mermaid
flowchart TD
    A[Transaction Begin]
    B["Execute fn(ctx)"]
    C[Return errRollbackForTest]
    D[Rollback]

    A --> B --> C --> D
```

Internally, it uses `tx.Manager.Do`.

```mermaid
flowchart TD
    A["Do(fn)"]
    B[Return error to trigger rollback]

    A --> B
```

### WithinTxE

```go
func (t *testTxRunner) WithinTxE(fn func(ctx context.Context) error)
```

The same as `WithinTx`, except that `fn` can return an error. What that buys is **retry**: the
transaction manager retries the whole transaction on a deadlock (`40P01`) or a serialization failure
(`40001`), as `pgerror.IsRetryableTxError` declares.

`WithinTx` cannot reach that retry. A failing `require` inside `fn` calls `FailNow`, which unwinds
with `runtime.Goexit`, so the transaction manager never receives a return value and never evaluates
whether the error was retryable. A transient error the repository has already declared recoverable
therefore surfaces as a permanent test failure.

Use it for a statement whose failure is infrastructure noise rather than a broken contract — a
`CASCADE TRUNCATE`, which takes `ACCESS EXCLUSIVE` on every dependent table and can deadlock against
a transaction running outside the suite serialization:

```go
txm.WithinTxE(func(ctx context.Context) error {
    if err := testkit.TruncateCascade(ctx, testDB, "some_table"); err != nil {
        return err // 40P01 here is retried, not a red test
    }

    actual, err := repo.FindAll(ctx)
    require.NoError(t, err)
    assert.Empty(t, actual)

    return nil
})
```

Returning `nil` still rolls the transaction back — the return value carries failure, not commit
intent. Keep ordinary assertions on `require` / `assert`; only route the statements you want retried
through the return value.

## Rollback Mechanism

`WithinTx` achieves rollback with the following mechanism.

```mermaid
flowchart TD
    A[Execute fn]
    B[Return errRollbackForTest]
    C[tx.Manager performs rollback]

    A --> B --> C
```

This special error is defined as:

```go
var errRollbackForTest = xerrors.New("rollback for test")
```

This error is treated as **success in tests**.

## Parallel Execution

Repository tests can be executed in parallel using `t.Parallel()`.

However, transactions are serialized internally.

```mermaid
flowchart LR
    A[Test execution] -->|parallel| B
    C[Transactions] -->|serialized| D
```

This is guaranteed by the following implementation.

```go
txLock sync.Mutex
```

```go
if err := t.suite.lock(); err != nil {
    return err
}
defer t.suite.txLock.Unlock()
```

This ensures:

- Preventing DB state conflicts
- Preventing interference between tests

## DB Instance

The test DB is managed as a singleton.

```go
var (
    testDB driver.DatabaseDriver
    dbOnce sync.Once
)
```

By **sharing a single DB instance within the process**:

- Reduced connection cost
- Faster test execution

are achieved.

## Usage Examples

### Transaction-Based Test

```go
txm := testkit.NewTestTransactionRunner(t)

txm.WithinTx(func(ctx context.Context) {
    repo.Create(ctx, ...)
})
```

### Repository Test

```go
db := testkit.NewTestDB(t)

repo := repository.NewRepository(db)
```

## Test Design Policy

By using `testkit`, the following design becomes possible.

```mermaid
flowchart TD
    A[Repository Test]
    B[Real DB]
    C[Transaction Rollback]

    A --> B --> C
```

In other words:

```mermaid
flowchart TD
    A[Use real DB]
    B[Restore state after test]

    A --> B
```

This enables **safe Integration Test**.

## Notes

### Connects to a Real DB

This package connects to an **actual PostgreSQL**.

Therefore, you must configure:

- Test DB
- CI DB

### Design of WithinTx

`WithinTx` does not accept a return value from fn.

```go
fn(ctx)
return errRollbackForTest
```

Therefore, assertions in tests should use:

```go
require / assert
```

That choice costs the retry: `require` unwinds with `runtime.Goexit`, so a retryable DB error never
reaches the transaction manager. When a statement should be retried rather than fail the test, use
`WithinTxE` and return the error instead.

### Transactions Are Always Rolled Back

When using `WithinTx`, transactions are **always rolled back**.

Therefore, it cannot be used for tests that:

```txt
persist data
```
