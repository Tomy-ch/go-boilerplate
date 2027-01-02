---
status: accepted
date: 2027-01-01
deciders: [maintainers]
tags: [persistence, postgresql, tooling]
---

# ADR-0028: Extend the typed DAO with PostgreSQL expressions and clauses

## Status

accepted

## Context

[ADR-0026 (sql-schema-generated-queries)](0026-sql-schema-generated-queries.md) defines the schema
in SQL and builds queries with generated columns and types.
[ADR-0027 (gorm-gen-dao)](0027-gorm-gen-dao.md) selects GORM Gen and requires a checker for the DAO.
Some PostgreSQL query shapes need a construct without a dedicated builder in the
[official GORM Gen query API](https://gorm.io/gen/dao.html), such as a CTE, `UNION`, or `DISTINCT ON`.
An equivalent rewrite can affect the readability and execution time of the resulting SQL.

## Decision

Use reusable PostgreSQL extensions in `daoexpr` when a query needs a construct outside the
official typed DAO API. Add each extension with its first caller through an extension point
exported by GORM or GORM Gen. Compare semantically equivalent forms by the readability of the
emitted SQL and by execution time on representative data. Give these criteria priority over
the convenience of writing the Go call site.

Use typed columns, values, and queries as inputs. Keep any SQL text inside the helper and keep
application table names, column names, and business terms out of the package. Extend the checker
with each helper. It validates the SQL and arguments of expression helpers and restricts what
clause helpers can emit.

Check that a rewrite preserves the result and the operation's locking semantics. Test the helper
and its caller against PostgreSQL. Use fixed SQL under
[ADR-0026 (sql-schema-generated-queries)](0026-sql-schema-generated-queries.md) when a standard
DAO query or a reusable extension cannot meet the query's needs.

## Consequences

### Positive Consequences

- Callers can compose PostgreSQL-specific expressions and clauses with generated column types.
- Each extension keeps its SQL construction and the checks that admit it in reviewable code.

### Negative Consequences

- Each new query form adds a helper and checks to maintain as GORM, Gen, and PostgreSQL evolve.
- Evaluating competing query shapes can require measuring them on realistic data.

## Alternatives Considered

### Use only the standard DAO API

Prefer standard DAO forms when they produce clear SQL and meet the query's performance needs.
A `UNION` or `LATERAL` join can warrant an extension when a rewrite obscures the SQL or changes the
execution plan in a way that matters.

### Use an extension library for GORM clauses

`gorm-extra-clause-plugin` offers CTEs and `UNION`. Its string-based entry points fall outside the
typed inputs the checker validates, so this repository owns the narrow extensions it needs.

## Notes

- Package: `internal/infrastructure/rdb/daoexpr/`.
- Implementation and testing rules: [Infrastructure RDB README](../../internal/infrastructure/rdb/README.md#daoexpr).
