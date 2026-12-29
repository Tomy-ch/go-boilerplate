---
status: accepted
date: 2026-12-30
deciders: [maintainers]
tags: [persistence, data]
---

# ADR-0026: Define the schema in SQL, and build queries from code generated from it

## Status

accepted

## Context

Data access has two parts that change for different reasons. The schema is shared by every
query, is changed by migrations, and has to be reviewed as the exact DDL that runs. The
queries belong to the code that needs them, and some of them change shape with the input: a
search with optional filters is one operation to its caller and many statements to the
database.

Writing every query as static SQL makes each statement visible, but the shape of the statement
is then fixed. Where one search needs several shapes, a new filter has to be added to each of
them. Adding one filter to the product search took 20 hand-written lines in 20 places that
way, and 7 lines in one place when the condition was built in Go.

A tool that builds SQL at run time removes that repetition and hides the statement from the
reader. The decision has to say where SQL stays the source, and what replaces reading it
where it does not.

## Decision

**SQL is the source of truth for the schema.** Only the SQL migrations change a table
([ADR-0029](0029-append-only-immutable-migrations.md)). Models are generated from the
migrated database and never change it; automatic migration from Go structs is not used.

**Queries are written in Go with the generated DAO**
([ADR-0027](0027-gorm-gen-dao.md)). Conditions are built from generated columns. A PostgreSQL
expression that GORM Gen does not offer, such as `ILIKE ANY` or a `LATERAL` join, is a small
function in `daoexpr`. It takes typed columns, values and queries, never SQL text, and names
nothing of this system.

**A statement the DAO cannot express, or would change in a way that matters, is written as
fixed SQL**: a constant in the package that sends it, listed with its owner and the reason in
the `fixed_sql.yaml` beside the code, and covered by a test on a real database. It is the last
resort: only when neither a rewrite with the DAO nor a small general function in `daoexpr`
keeps the behavior the query needs. No statement needs it today.

**A statement that only configures the connection is written in `driver` and nowhere else.** It
names no table and is not listed. There are two, which set and reset `lock_timeout` for
the current transaction.

Two things were wanted from this change: search conditions that are easy to compose, and a
tool that is widely known. Two things were not: writing no SQL at all, and being able to
change the database engine easily.

## Consequences

### Positive Consequences

- An optional filter is written once, in a function that the list and its count both use.
- The schema stays reviewable as plain SQL, and the generated models cannot drift from it
  unnoticed ([ADR-0028](0028-dao-from-migrated-database.md)).
- Fixed SQL in the application's code is listed with the reason it is not a DAO query, so the
  exceptions can be counted. One check matches each
  entry's query name, constant and sending function against the code, and a test
  prepares each of them on a migrated database. Whether the reason is good is for the reviewer.

### Negative Consequences

- A DAO query cannot be read as a SQL file. A database administrator reviews it from the
  executed SQL in the logs and traces, and a branch that never ran is not there to read.
- The SQL that is sent depends on a library. Updating GORM or GORM Gen can change it with no
  change in this repository, so an update has to pass the database tests.
- Some queries are slower than static SQL. In local measurements of the product search,
  median times were 0.99 to 1.12 times those of static SQL for lists, and 0.89 to 1.21
  times for counts. Being somewhat slower was accepted.
- The rule for fixed SQL and its checks have to be maintained however few statements use them.

### What stays specific to PostgreSQL

The sample runs on PostgreSQL through pgx, and the DAO does not change that. Moving to
another engine means replacing at least:

- the DDL in the migrations, and the seed
- the functions in `daoexpr`, any fixed SQL, and the statements in `driver` that configure the connection
- the GORM dialect, and the type mapping and catalog queries of the DAO generator
- the connection pool, the transaction manager's reading of `COMMIT` errors, and the
  translation of SQLSTATE codes into application errors
- the query tracer and the pool metrics
- the schema dump and the schema page

What no longer depends on pgx is the generated query code: its methods and models name no
pgx type.

## Alternatives Considered

### Write every query in SQL

The position this decision replaces. It gives full control, and every statement can be read in a
file. It was dropped because the cost falls on searches that need several statement shapes,
where each new condition is added to every one of them. Its strengths are kept where they matter
most: in the schema, and in a statement the DAO cannot express.

### Full use of an ORM

Rejected: letting the ORM own the schema, load relations implicitly, open transactions and
accept conditions as strings hides what runs and when. The DAO is limited to a checked set of
forms for that reason ([ADR-0027](0027-gorm-gen-dao.md)).

### A query builder without generated columns

Rejected: it composes conditions equally well, but a column is a string, so a renamed column
or a comparison between unrelated types is found only when the statement runs.

## Notes

- How the DAO is generated: [ADR-0028](0028-dao-from-migrated-database.md).
- The forms allowed for DAO queries and fixed SQL:
  [`internal/infrastructure/rdb/README.md`](../../internal/infrastructure/rdb/README.md#dao).
- Which layer may query what: the Repository / QueryService rules in
  [`docs/rules.md`](../rules.md#repository--queryservice-rules).
