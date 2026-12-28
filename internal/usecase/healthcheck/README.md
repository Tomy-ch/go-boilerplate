# healthcheck

Usecase for reporting service health: it captures the application time from the
`Clock` boundary and probes the database, returning a single health DTO.

## Usecase — `Usecase`

`New(dbSystemQuery, tracerFactory, clock, probes) Usecase`

- `CheckHealth(ctx) (*DTO, error)` reads the current time via `clock.Now()`, then
  calls `DBSystemCqrs.CheckDBHealth(ctx)`. On a DB error it returns `nil` — the DTO
  must not be dereferenced, and no `Probe` runs. On success it runs every `Probe` and returns a `*DTO`
  with `ApplicationTime`, the `DBHealthCheck` result, one `DependencyStatus` per
  probe, and `Status = Ok` when they all pass or `Degraded` when any fails.
- The database query and each probe run with a deadline of at most one second. A database
  that does not answer in time is an error, which becomes `503`; a probe that returns an
  error, a passed deadline included, counts as failed.

`DTO` carries `Status`, `ApplicationTime`, `DBHealthCheck` (`query.DBHealth`) and
`Dependencies`. The status constants are `Ok` and `Degraded`. A database that cannot
answer has no status of its own: it surfaces as the returned error, which the shared
`apperror` mapping turns into an error status.

## Degradable dependencies — `Probe`

A `Probe` is a `Name` plus a `Check(ctx) error`. The database is not one of them: it
is the reason this endpoint exists, so its failure is an error rather than a degraded
status. What belongs here is a dependency the instance can keep serving ordinary HTTP
without — Realtime Delivery is the first — and a failing probe therefore never turns
into an error. An error would fail the startup or deployment check of an instance that
can still serve.

This package never learns which subsystems exist. Probes arrive as a value group
(`readiness.probes`) that the owning DI module contributes to, so the dependency
points from the subsystem to this package and never back
(`internal/di/module/README.md`).

## DB probe — `healthcheck/query`

The `query` subpackage is a thin leaf boundary: `DBSystemCqrs` with a single
`CheckDBHealth(ctx) (DBHealth, error)`, where `DBHealth` reports `Ready`,
`RespondedAt`, and `Latency`. The concrete implementation lives in
`internal/infrastructure/rdb/system_cqrs/healthcheck/` and runs a lightweight
`SELECT 1` liveness probe (`database/dml/system_cqrs/health_check/`).

## Layout

| Concern | Path |
| --- | --- |
| usecase | `internal/usecase/healthcheck/` (this package) |
| DB probe boundary | `internal/usecase/healthcheck/query/` (`DBSystemCqrs`) |
| clock boundary | `internal/usecase/boundary/clock/` (`Clock`) |
| infrastructure | `internal/infrastructure/rdb/system_cqrs/healthcheck/` |
| sqlc DML | `database/dml/system_cqrs/health_check/` |
