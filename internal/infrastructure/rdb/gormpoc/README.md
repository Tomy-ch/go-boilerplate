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

## Exception to the repository rules

`internal/infrastructure/README.md` and `internal/infrastructure/rdb/README.md` require sqlc for data access.
GORM Gen, Raw SQL and the PoC's own transaction manager are allowed only in `gormpoc/`, `txpoc/`, the
`txpoc_*_test.go` files of `internal/di/module` and the measurement path of `driver` (`NewMeasuredDB`).
The owner approved this exception for the PoCs only (#1830, #1832); the rules themselves are unchanged. It does not
extend to a repository or an ORM choosing a transaction boundary, or to GORM types reaching the Domain or
Usecase layer.

## Removal

Remove this directory together with `scripts/app/gormgen/` and its row in the README of `scripts/app/`,
`scripts/lint/gormpoc-typecheck/` and its row in the README of `scripts/lint/`,
`txpoc/` and its entry in `scripts/lint/marker-baseline/baseline.json`, the `txpoc_*_test.go`
files, `driver`'s measurement path, the `gormpoc.mk` targets, the PoC steps of `go-test.yaml`, the `gormDAODir`
exception in `scripts/setup/replace-module` and the GORM modules in `go.mod` when GORM is rejected, or when the
adopted wiring replaces the PoC.
