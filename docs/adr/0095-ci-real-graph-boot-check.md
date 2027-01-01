---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [ci, testing]
---

# ADR-0095: CI boots the real fx graph against real Postgres (startup verification)

## Status

accepted

## Context

Unit tests and integration tests validate individual components in isolation or with mocks,
but they do not prove that the full dependency injection graph assembles correctly against
real infrastructure. A missing `fx.Provide`, a misconfigured database connection, or a
wiring error in `internal/di` can pass all unit tests yet fail at runtime with an opaque
panic or fatal log.

The project has four distinct entrypoints — HTTP server, background worker, one-off job,
and the outbox relay — each with its own DI graph. All four must be verified on every pull
request that touches application code.

Historically, DI wiring bugs are discovered late: after deployment to staging, or during
manual testing. Catching them in CI on every PR requires a lightweight check that
exercises the real startup path without needing a running broker or full seed data.

## Decision

Boot the four entrypoints in one CI job, `entrypoint-boot-check.yaml`, as five checks: the
server, the job, the worker, and the outbox relay on each of its two channels. Each check boots
the real fx graph against its own database in a real Postgres container and verifies that the
graph assembled and the entrypoint reached its dispatch logic. A failed check does not stop the
ones after it. The last step lists the result of every check and fails the job when one failed
or left no result. The same job runs the `cmd` unit tests, which no other workflow runs, and
checks that `make worker` rejects unsupported arguments. The five boot checks are:

**Server boot check**:
Build the server binary, start it in the background, then poll `GET /ready` up to 30
times with 2-second intervals. A successful readiness response proves that fx completed
dependency injection, the database connection was established, and the HTTP stack reached
a serving state.

**Worker boot check**:
Pass a deliberately non-existent worker name (`__ci_boot_check_no_such_worker__`) to
`go run ./cmd/ worker`. Assert that the process exits non-zero AND that the output
contains the string `"unknown worker"`. A missing `"unknown worker"` message with a
non-zero exit means DI or database setup failed before the dispatch point — which would
be a hard failure, not just an unknown worker.

**Job boot check**:
Same pattern as the worker check but for the job entrypoint: pass
`__ci_boot_check_no_such_job__`, expect a non-zero exit containing `"unknown job"`.

**Outbox relay boot check**:
The relay is a daemon, so it has no unknown-name path to exit through. Start
`outbox-relay --channel=<channel>`, poll its output for the fx event logger's
`"Application started"`, then send SIGTERM and require `"Application stopped"` and a zero
exit. Booting and draining are both part of the contract, so a relay that starts but cannot
shut down fails the check. Each channel builds its own graph, so `realtime` and `http`
both run, as separate checks in which one channel's failure does not hide the other's.
The `http` channel needs `ENDPOINT_OUTBOX`, which `env/.env.ci` leaves empty deliberately; its
check supplies an unroutable URL, which is enough because startup only parses it.

The job starts one real Postgres 18 container via the `services:` block, runs
`make materialize-env` to embed the CI environment configuration, and builds the application
before the first check, so that the checks reuse the Go build cache.

## Consequences

### Positive Consequences

- DI wiring bugs are caught at PR time on the actual graph, not discovered post-deploy.
- The worker and job checks exercise the full startup path (DI construction, DB
  connection) without requiring a running broker or seed data.
- The server check uses the existing `/ready` health endpoint rather than introducing a
  new test-only path.
- Each check has its own database, process and result; a wiring regression in one entrypoint
  does not hide behind another's success.

### Negative Consequences

- The entrypoints share one runner. A failure of the runner, of a service container or of the
  setup before the first check fails the job without a result for any of them. A failure to
  prepare the databases after the server check fails the job without a result for the job, the
  worker and the relay.
- The pull request lists one check for all entrypoints. The entrypoint that failed is named in
  the job, not in that list.
- The worker and job checks rely on a sentinel string in the error output. If the error
  message changes, the check must be updated.
- The server check's polling loop (30 retries × 2 s = 60 s max) means a genuine boot
  failure takes up to one minute to be detected.

## Alternatives Considered

### Mock the fx graph in tests

Possible, but a mocked DI graph does not exercise the real wiring in `internal/di`.
It would miss missing providers and circular dependencies.

### Rely on staging deployment for boot verification

Feedback loop is too long (hours to days), and failures affect the staging environment
rather than being contained to the PR.

### One job per entrypoint

Failures would be fully isolated, and the pull request would name the entrypoint. Each job
would repeat the checkout, the Go setup, the Postgres container and the build, which together
took longer than the checks themselves.

## Notes

- Sources: `.github/workflows/entrypoint-boot-check.yaml`.
- The relay check's sentinels come from `internal/di/fx_event_logger.go`; renaming those log
  messages silently weakens it into a check that only proves the process stayed alive.
- Related: [ADR-0043](0043-uber-fx-di.md) — the Uber fx DI container whose graph this
  check exercises.
- Related: [ADR-0053](0053-broker-agnostic-worker-scaffold.md) — the worker subsystem
  whose entrypoint is verified.
