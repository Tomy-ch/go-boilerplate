---
status: accepted
date: 2026-12-30
deciders: [maintainers]
tags: [persistence, codegen, dependencies]
---

# ADR-0027: Use GORM Gen for typed queries, limited to forms a checker accepts

## Status

accepted

## Context

[ADR-0026](0026-sql-schema-generated-queries.md) builds queries in Go from code generated
from the schema. The tool has to be widely known, give each column a Go type, and leave the
schema to the SQL migrations.

GORM is a widely known Go ORM, and GORM Gen generates models and a typed DAO
for it from an existing database. The generated code still accepts mistakes that compile:
columns of different database types can share one Go type, a column of a table that is not in
the query can be used, and an empty list given to `NotIn` becomes a condition that is true
for every row that has a value. Some of these fail when the statement runs. Others return the
wrong rows.

## Decision

Use **GORM Gen** to generate the models and the DAO, and allow only the forms that a
**type-level checker in this repository** accepts (`make go-dao-typecheck-ci`, run in CI).
The DAO is not to be used without the checker. The accepted forms, and the few rules the
checker cannot see, are listed in
[`internal/infrastructure/rdb/README.md`](../../internal/infrastructure/rdb/README.md#dao).
These rules carry the decision:

- **The DAO does not start transactions.** Usecases set the boundary through `tx.Manager`
  ([ADR-0035](0035-transaction-retry-idempotent-callers.md)). The driver turns off the
  transactions GORM opens by itself and its nested savepoints. Explicit transaction calls
  still exist in GORM; the checker rejects them in the code it checks.
- **A Repository must never cross its aggregate boundary.** This applies even to deliberate
  joins and association loads. Only CommandService, QueryService and `system_cqrs` may cross
  aggregate boundaries, and only within their respective
  [data access responsibilities](../design/data-access-pattern.md).
- **Generate both directions of every foreign key as read-only associations.** The referencing
  side belongs to the referenced row. The inverse is `has one` if the foreign key is unique
  and `has many` otherwise. A generated field describes the database relationship.
  At each use of `Preload` or Join Preload, review the path against the domain's aggregate
  boundaries and the caller's responsibility. The checker enforces the supported query forms.
  Reject loading all associations at once and prevent automatic inserts and updates of related rows.
- **Only column types that have been checked are generated.** `numeric` and `uuid` columns
  are mapped to this repository's types, and the generator fails on a PostgreSQL type that is
  not on its list.
- **Database defaults are not copied into the models.** With GORM's `default` tag, an
  explicit zero would be replaced by the default when a row is created. A `Create` that wants
  the default leaves the column out with `Omit`. Identity columns are the exception: a zero is
  left out, and the database assigns the value.
- **A list that may be empty never reaches `NotIn` unguarded.**
- **Fixed SQL is a constant, listed, prepared, and tested.** The checker matches the list
  against the code. A test (`internal/infrastructure/rdb/fixed_sql_test.go`) prepares
  each of them on a database built by the migrations, without executing it. It also checks what
  comes back: the same column names as the struct that receives them, one column for a single
  value, or none for `Exec`.
- **What GORM Gen lacks is added as a small general function.** It lives in `daoexpr`, is
  written for PostgreSQL and not for this system, and is added together with the first query
  that uses it. The checker checks the SQL and the arguments of a function that returns an
  expression, and lists what a function that returns a clause may write.
- **A missing row is translated like any other database error.** `gorm.ErrRecordNotFound`
  becomes the application's not-found error, unless a missing row means something else to the
  operation, such as a version conflict.

GORM and the DAO are imported only under `internal/infrastructure/rdb/`, which `depguard`
enforces.

### Exception to the library selection policy

[ADR-0081](0081-library-selection-policy.md) asks for one responsibility per dependency.
GORM Gen does not meet it. The DAO it generates imports `gorm.io/gen` and
`gorm.io/plugin/dbresolver`, so neither is limited to generation time, and `gorm.io/gen`
brings in the MySQL driver and `golang.org/x/tools`. This repository connects to one
PostgreSQL database. It configures no replica routing and opens no MySQL connection.

The exception is accepted for these reasons:

- The generated code and `gorm.io/gen` import them, so they stay as long as the generated DAO
  is used.
- Outside the generated code and its generator, nothing in this repository imports
  `dbresolver`, the MySQL driver or `golang.org/x/tools` for data access.
- GORM Gen is what brings them in. Replacing it is one decision, not one per module.

Its price is accepted with it: these modules are dependencies of the generated DAO, and
a vulnerability reported against one of them has to be handled even where the affected
function is not used. That has
already happened once, with `filippo.io/edwards25519`, which the MySQL driver requires.
[ADR-0082](0082-bridge-instrumentation-exceptions.md) does not cover this case; it is about
instrumentation between two upstreams.

## Consequences

### Positive Consequences

- Conditions are Go values, so a search with optional filters is one expression.
- After the DAO is generated again, code that uses a removed column fails to compile.
- The checker rejects mistakes that static SQL generation let through, such as comparing
  columns of different types.
- GORM refuses a DAO update or delete that has no condition before it is sent. This does not
  cover fixed SQL, nor a condition that matches more rows than intended.

### Negative Consequences

- The checker is this repository's own code to maintain, about 10,400 lines with its tests,
  not counting the sample code the tests check. A form it does not know is rejected until someone teaches it.
- Someone who knows GORM still has to learn which part of it is allowed. `First`, `Save`,
  string conditions, and queries built up in a variable are not.
- Fixed SQL is checked later than DAO code. A table or a column that does not exist, types that
  do not fit together inside the statement, and returned columns that
  do not match what receives them are found when the database tests prepare it, not when the code is compiled. Preparing
  does not check the Go types of the arguments or the rows, so each statement still needs a test
  that runs it on a real database, and the checker looks only for that test's name.
- Some mistakes are found by neither the compiler nor the checker: comparing with the wrong
  column of the same type, forgetting a condition or a column to update, or passing a negative
  limit. Tests that compare results have to catch
  them.
- Queries go through `database/sql` on top of pgx, one layer more than calling pgx directly.
- GORM Gen asks for older versions of GORM and `dbresolver` than the ones used here, so an
  update of any of them has to be checked as a combination.

## Alternatives Considered

### Reject all association loading

The original ban on `Preload` prevented a Repository from following a chain of associations
into another aggregate, whether deliberately or by accident. When fetching children in a separate query, callers
had to collect parent IDs and group the children by hand even within one aggregate. Typed associations let GORM
assemble the result. Ordinary `Preload` still issues a separate query for the children.

### Generate only associations approved for a caller

This tied generation to one caller's aggregate boundary. The same foreign key may be needed
by a QueryService and off limits to a Repository. The schema determines the fields, while
the domain and the purpose of the operation determine which paths the caller may follow.

### sqlc

The position this decision replaces. It generates typed functions from SQL files, adds almost
nothing at run time, and rejects an unknown column at generation time. It was dropped because
the shape of a statement cannot be composed at run time: a search that needs several shapes
repeats each condition in all of them ([ADR-0026](0026-sql-schema-generated-queries.md)).

### GORM without generated code

Rejected: columns are not typed, and models are written by hand beside a schema they can
drift from.

### GORM Gen without a checker

Rejected: the mistakes described in *Context* compile. So does a single condition passed to
`field.Or`, which can join the conditions before it with `OR` instead of `AND` and return rows
that must stay hidden.

### Functions for CTEs and `DISTINCT ON`

Not added: the queries that used them in this repository return the same rows when written
with a subquery or a join, and each such function is one more form the
checker has to know. Add one when a query cannot be rewritten to return the same result, or
when the rewritten one is too slow on realistic data. `LATERAL` is there for the second reason:
the query that reads the first child of each row on a page was slower without it when a row
had many children, because the plan ran the subquery twice for each row.

### An extension library for GORM clauses

Rejected: `gorm-extra-clause-plugin` adds CTEs and `UNION`, but accepts SQL as strings, which
the checker exists to keep out, and turns a value of an unexpected type into an empty `UNION`
without an error.

### Ent

Rejected: the schema is defined in Go, which conflicts with SQL migrations being the only
source of the schema.

## Notes

- Checker: `scripts/lint/dao-typecheck/`. Generator:
  `internal/infrastructure/rdb/dao/generator/`.
- Generated code is not edited by hand: Generated Code Rules in
  [`docs/rules.md`](../rules.md#generated-code-rules).
- After updating GORM, GORM Gen, the dialect, pgx or the query tracer, run the checker, the
  DAO drift check ([ADR-0092](0092-generated-artifact-drift-gate.md)) and the database tests,
  even when no other file changed.
