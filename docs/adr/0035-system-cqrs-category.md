---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [persistence, cqrs]
---

# ADR-0035: Introduce system_cqrs as a fourth data-access category outside the CQRS split

## Status

accepted

## Context

The data-access code under `internal/infrastructure/rdb/` is organized by architectural role:

| Category | Purpose |
| --- | --- |
| `repository/` | Aggregate CRUD (domain layer interface) |
| `query_service/` | Use-case-specific read queries (usecase layer interface) |
| `command_service/` | Writes that cannot be split into per-aggregate work ([ADR-0036](0036-commandservice-atomicity-criterion.md)) (usecase layer interface) |

Some queries do not belong to any of these three roles. Health checks, idempotency key
lookups, and outbox row polling are infrastructure-level operations that:

- Are not driven by a user-facing use case
- Do not correspond to a domain aggregate
- Must exist in every deployment regardless of business features

Forcing these queries into `repository/` or `query_service/` is misleading — they have no
aggregate owner, whether or not a usecase declares an interface for them. A dedicated category makes the distinction
explicit.

## Decision

`internal/infrastructure/rdb/system_cqrs/` is a **fourth data-access category** for system
operational queries (health verification, idempotency enforcement, outbox delivery, realtime
sequence allocation). Health verification has no query of its own: it pings the database through `driver`.
The implementations are registered under a dedicated `system_cqrs` sub-module in
`persistenceModule` (`internal/di/module/persistence.go`).

The `system_cqrs` category is explicitly outside the CQRS read/write split described in
[ADR-0034](0034-lightweight-cqrs.md). It serves infrastructure concerns, not application
business logic.

All four categories follow the same rules for DAO queries and fixed SQL
([ADR-0026](0026-sql-schema-generated-queries.md)). The generated DAO is divided differently,
by table: `dao/gen/system/` holds the tables that idempotency, the outbox and realtime delivery
use, and `dao/gen/app/` holds every other generated table
([ADR-0029](0029-dao-from-migrated-database.md)). A category says what a query is for; that
division says which tables remain when every application table is removed.

## Consequences

### Positive Consequences

- System operational queries are kept apart from application queries, so a reader of
  `repository/` does not meet health checks or idempotency writes.
- Infrastructure implementations (health check, idempotency, outbox) are cleanly registered
  in their own DI sub-module without polluting Repository or QueryService modules.
- The four data-access categories map directly to four sub-modules in `persistenceModule`, so
  the directories and the DI wiring have the same structure.

### Negative Consequences

- Developers must be aware of the four-category model when placing new queries, adding
  cognitive overhead compared to a two-category or flat model.
- The name `system_cqrs` sounds read-only but includes idempotency writes and outbox
  inserts; "infrastructure-operational" would be more precise but longer.

## Alternatives Considered

### Merge system queries into repository/

Simple structure, but `repository/` maintains a strict 1:1 structure with domain aggregates,
so system operational concerns that have no aggregate owner must not live there. It conflates
domain-aggregate concerns with infrastructure-operational concerns. Health checks and
idempotency keys have no aggregate; placing them in `repository/` is misleading and makes the
Repository concept less coherent.

### A single infrastructure/ category

More general — all non-CQRS queries go in one place. Loses the per-role clarity that the
four-category model provides and obscures which queries are domain-related and which are
infrastructure-related.

### No dedicated category (system queries placed directly under `rdb/`)

Removes one directory. Rejected for the same reason as the two above: nothing would then say that
these queries belong to no aggregate, and a reader would have to work that out for each of them.

## Notes

- Source: [`internal/infrastructure/rdb/README.md`](../../internal/infrastructure/rdb/README.md)
  § "Directory Structure".
- Source:
  [`internal/infrastructure/rdb/system_cqrs/README.md`](../../internal/infrastructure/rdb/system_cqrs/README.md).
- DI registration: [`internal/di/module/persistence.go`](../../internal/di/module/persistence.go).
- Related: [ADR-0034](0034-lightweight-cqrs.md) (CQRS split that system_cqrs falls
  outside of); [ADR-0029](0029-dao-from-migrated-database.md) (how the DAO is generated).
