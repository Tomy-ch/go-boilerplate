# GORM Gen PoC (`internal/infrastructure/rdb/gormpoc`)

## Purpose

Generated GORM Gen models and DAOs for the transaction-ownership PoC (#1830). The PoC measures whether
a Manager that owns the connection and the transaction can lend that transaction to Gen and to Raw SQL.
Nothing here is wired into the application, and no binary built from `cmd/` imports it.

|Path|Content|
|---|---|
|`daogen/`|The generator. Its entry point, `scripts/app/gormgen/`, loads the configuration and passes it in|
|`dbguard/`|Checks that the generator is connected to the database it was told to use|
|`gen/model/`, `gen/query/`|Generator output. Never edited by hand|
|`gen/pg/model/`, `gen/pg/query/`|Generator output for the PostgreSQL feature PoC. Never edited by hand|

The Manager, the binding (`OpenGorm`, `GormFromContext`) and the measurements live in the sibling `txpoc` package.
The PostgreSQL feature PoC (#1832) lives there too, in the `pg_*` files, `pgverify/` and `cmd/pgpocverify/`.

## Generation

```bash
make slot-acquire
make gen-gormpoc
make slot-free
```

The generator overwrites `gen/model/` and `gen/query/` only after it has checked the target and read both tables.
It builds `gen/pg/` from `txpoc/testdata/pg/schema.sql` in a schema of its own, which it then drops. It does not
delete files, so remove a table's files by hand when the table leaves the generator.

The output is a function of these inputs:

- the schema built by `database/migrations/` (tables `idempotency_keys` and `outbox`)
- `txpoc/testdata/pg/schema.sql`, for `gen/pg/`
- the generator's source, including its `gen.Config`
- the Go version and the versions of `gorm.io/gorm`, `gorm.io/gen` and `gorm.io/driver/postgres` in `go.mod`

`gorm.io/plugin/dbresolver` is required explicitly because the version `gorm.io/gen` asks for does not
compile with this version of `gorm.io/gorm`.

CI empties `gen/`, regenerates it after applying the migrations and fails when it differs from what is committed,
including added and missing files.

## Constraints

- Read/write splitting is not used: `Query.ReadDB` and `Query.WriteDB` are never called.
- `Query.Transaction` and `Query.Begin` are never called. The Manager is the only owner of a transaction;
  the measurements that let GORM open one are negative cases and say so in their names.
- A `*gorm.DB` taken from the Manager is valid only inside the `Do` attempt that provided it.
- `pg_dao_test.go` and `pg_clause_test.go` are the only measurements that use `gen/pg/query`, and only in the forms
  `scripts/lint/gormpoc-typecheck` allows. The samples in `txpoc/testdata/pgneg/` use it to show what the build and the check stop. What it cannot see is listed by the `PG-N06` cases.
- Each measurement, and each generation of `gen/pg/`, creates its own schema, `txpoc_<random>`, and drops exactly that schema. A process
  killed midway leaves its schema behind. The name is random, so later runs do not collide with it. List
  leftovers with `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'txpoc\_%'` and drop them by hand
  after confirming that no test is running.

## What the PostgreSQL feature PoC records

`txpoc/testdata/pg_expectations.json` fixes what each case must observe, and CI fails when a case has no record or
differs from it. "Conditional" means the case holds only with the condition named by its form:

- `typecheck`: the type check always runs on the DAO files, and they use only the forms it allows
- `raw-fixed`: the SQL lives in a fixed file, and database tests guard it in place of the type check
- `db-now-form`: the database time is written as an expression that names no column, and the type check always runs
- `copy-entry`: COPY goes through a dedicated entry that takes built-in types only

`gen/pg/` depends on three generator settings. Without the first two, a value is lost or untyped:

|Column type|Introspection alone|With the Go type mapped|With the column type set too (used here)|
|---|---|---|---|
|`uuid`|`string` / `field.String`|`uuid.UUID` / `field.Field`|`uuid.UUID` / `field.ValuerNumber[uuid.UUID]`|
|`numeric`|`*float64` / `field.Float64` (loses digits)|`*decimal.Decimal` / `field.Field`|`*decimal.Decimal` / `field.ValuerNumber[decimal.Decimal]`|
|`bytea`|`*[]uint8` / `field.Field`|`*[]byte` / `field.Bytes`|same|
|`uuid[]`, `text[]`, `smallint[]`|`*string` / `field.String`|`*[]*uuid.UUID`, `*[]*string`, `*[]*int16` / `field.Field`|same|
|`timestamptz`, enum, `jsonb`|`*time.Time` / `field.Time`, `*string` / `field.String`|same|same|

The third removes the `default` tag. With the tag, an insert cannot write a zero value: GORM sends
the literal default in its place, or omits the column when the default is an expression.

An adoption has to keep these in mind:

- `NotIn` with an empty or `nil` slice becomes `IS NOT NULL`, which matches every row of a `NOT NULL` column. Reject
  `nil` before the call.
- `pgerror` does not know `gorm.ErrRecordNotFound`. Convert it before normalizing, or a missing row becomes an internal error.
- `Create` does not return the number of affected rows.
- When pgx cannot encode a value for COPY (`PG-C03`, an out-of-range integer), it aborts the copy and returns the server's
  answer, SQLSTATE `57014`. `pgerror` treats that as service unavailable, and the message carries the value.

## SQL audit

The SQL audit (#1831) measures whether every statement, failure and retry can be traced. `txpoc/audit/` holds the
collector, which wraps the production query tracer, and the verifier. The cases are the `TestAuditPoC*` tests, and
what each must record is fixed in `txpoc/audit/testdata/audit_expectations.json` before it is measured.

- A record keeps the call, the evidence that the statement reached the server, the result and the end of the
  transaction as separate events. A result the client cannot know is recorded as unknown, not as a failure.
- Evidence of arrival is the server's own statement log, received as a notice on the test connection. It shares that
  connection with the statement, so it is not an independent path; writes are also read back over another connection.
- Statements outside the expected list, bound values and error text never reach the wrapped tracer.
- Every query also has exactly one log line and one metric observation, tied to it by span and operation. Batch and
  COPY have neither in the production tracer.
- Redacting what the application emits does not cover the server: PostgreSQL writes the error text, with the value in
  it, to its own log. This is not specific to GORM. Tests that send planted values use only connections that keep
  statements and errors out of that log, and CI searches the log for the values.
- GORM's logger stays silent. `Scan` still builds the statement with its values in memory; nothing emits it.
- `libraryFacts` states what pgx v5.13.0 and otelpgx v0.14.0 do today, not what they should do. Measure them again when
  either version changes.

CI runs `make go-test-auditpoc-ci`, then `make auditpoc-records-verify-ci`.

## Exception to the repository rules

`internal/infrastructure/README.md` and `internal/infrastructure/rdb/README.md` require sqlc for data access.
GORM Gen, Raw SQL and the PoC's own transaction manager are allowed only in `gormpoc/`, `txpoc/`, the
`txpoc_*_test.go` files of `internal/di/module` and the measurement path of `driver` (`NewMeasuredDB`).
The owner approved this exception for the PoCs only (#1830, #1831, #1832); the rules themselves are unchanged. It does not
extend to a repository or an ORM choosing a transaction boundary, or to GORM types reaching the Domain or
Usecase layer.

## Removal

Remove this directory together with `scripts/app/gormgen/` and its row in the README of `scripts/app/`, everything in
`txpoc/` except `txpoc/audit/`, the entry of `txpoc/` in `scripts/lint/marker-baseline/baseline.json`, the
`txpoc_*_test.go` files, `gormpoc.mk` with its `include` in `makefile` and its rows in `.makefiles/README.md`, the PoC steps of `go-test.yaml`, the
`gen-gormpoc` case in `internal/cli/dbslot/slot_use_recipe_test.go`, the paths that no longer exist in
`DAO_TYPECHECK_SKIP`, and the `gormpoc/gen/` entry of `gormDAODirs` in `scripts/setup/replace-module` with the test cases that expect it, when the adopted
wiring replaces the PoC.

These stay:

- `daogen/` beside this directory, its output in `dao/gen/` and the GORM modules in `go.mod`
- `scripts/lint/gormpoc-typecheck/`, which also checks the product code
- the SQL audit: `txpoc/audit/`, `auditpoc.mk`, its steps in `go-test.yaml` and `driver`'s measurement path
