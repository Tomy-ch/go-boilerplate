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

The Manager, the binding (`OpenGorm`, `GormFromContext`) and the measurements live in the sibling `txpoc` package.

## Generation

```bash
make slot-acquire
make gen-gormpoc
make slot-free
```

The generator overwrites `gen/` only after it has checked the target and read both tables. It does not
delete files, so remove a table's files by hand when the table leaves the generator.

The output is a function of these inputs:

- the schema built by `database/migrations/` (tables `idempotency_keys` and `outbox`)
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
- Each measurement creates its own schema, `txpoc_<random>`, and drops exactly that schema. A test process
  killed midway leaves its schema behind. The name is random, so later runs do not collide with it. List
  leftovers with `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'txpoc\_%'` and drop them by hand
  after confirming that no test is running.

## SQL audit

The SQL audit (#1831) measures whether every statement, failure and retry can be traced. `txpoc/audit/` holds the
collector, which wraps the production query tracer, and the verifier. The cases are the `TestAuditPoC*` tests, and
what each must record is fixed in `txpoc/testdata/audit_expectations.json` before it is measured.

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
The owner approved this exception for the PoC only (#1830, and #1831 for the SQL audit); the rules themselves are unchanged. It does not
extend to a repository or an ORM choosing a transaction boundary, or to GORM types reaching the Domain or
Usecase layer.

## Removal

Remove this directory together with `scripts/app/gormgen/` and its row in the README of `scripts/app/`,
`txpoc/` and its entry in `scripts/lint/marker-baseline/baseline.json`, the `txpoc_*_test.go`
files, `driver`'s measurement path, the `gormpoc.mk` targets, the PoC steps of `go-test.yaml`, the `gormDAODir`
exception in `scripts/setup/replace-module` and the GORM modules in `go.mod` when GORM is rejected, or when the
adopted wiring replaces the PoC.
