---
status: accepted
date: 2026-12-30
deciders: [maintainers]
tags: [persistence, transaction, concurrency]
---

# ADR-0038: Retry transactions on conflict; never retry an unknown outcome

## Status

accepted

## Context

PostgreSQL can abort a transaction because of what another one is doing:

- `serialization_failure` (SQLSTATE 40001): concurrent transactions could not be put in an
  order. It occurs at the REPEATABLE READ and SERIALIZABLE isolation levels.
- `deadlock_detected` (SQLSTATE 40P01): PostgreSQL broke a circular wait by aborting one
  transaction. It occurs at every level.

Both are expected under concurrent writes, and PostgreSQL's documentation tells applications
to retry them. The transaction manager sets no isolation level, so the database's default
applies; at PostgreSQL's own default, READ COMMITTED, deadlocks are the case to expect.

Without automatic retry, every usecase has to handle these errors itself, which is easy to
forget and easy to do differently each time.

Retrying is safe only under two conditions:

- **The function can run more than once.** An e-mail sent or a message published inside it
  would be sent again.
- **The previous attempt did not commit.** If the connection is lost after `COMMIT` was sent,
  the application cannot tell whether the transaction was committed. Running the function
  again could then apply the same change twice.

## Decision

### Retry a conflict

`tx.Manager.Do` (implemented in `internal/infrastructure/rdb/driver/transaction.go`) **runs
the whole transaction again**, in a new transaction, when an attempt fails with 40001 or
40P01. The number of attempts is bounded. The wait between them is random, up to a limit that
grows exponentially (full jitter). If the request ends during the wait, the error of the
previous attempt is returned.

This includes a conflict returned by `COMMIT` itself. PostgreSQL raises these errors before it
records the commit, so the attempt is known not to have committed.

| Config key | Default |
| --- | --- |
| `DB_TX_MAX_RETRIES` | 3 attempts, the first one included |
| `DB_TX_RETRY_BASE_BACKOFF` | 5 ms initial |
| `DB_TX_RETRY_MAX_BACKOFF` | 100 ms cap |

**Callers must make `fn` idempotent for every side effect outside the database.** The
standard way is to write the side effect as an **outbox row in the same transaction**: a
rolled-back attempt discards its rows, and only the rows of the committed attempt are
delivered. The outbox relay is the one sanctioned exception: it publishes inside its
transaction, so a retry can publish a message again
([ADR-0118](0118-outbox-relay-hardening-delegated.md)).

A `Do` called inside another one uses the outer transaction and runs once. Only the outermost
`Do` retries.

### Never retry an unknown outcome

An error from `COMMIT` is an **unknown outcome** unless it is certain that nothing was
committed. The manager treats three cases as certain: `COMMIT` returned 40001 or 40P01,
PostgreSQL answered it with a rollback, or pgx reports that nothing was sent. Everything else
is unknown: a connection lost after sending, no answer within the time limit, and any other
error returned by `COMMIT`.

`Do` then returns an error that contains `apperror.ErrOutcomeUnknown` and does not retry. The
HTTP response is the ordinary **500**.

### Do not interrupt COMMIT

Statements that use the context given to `fn` stop when the request ends. After `fn`, the
manager checks the request once more and attempts a rollback if it has ended. Past that check,
the end of the request no longer interrupts `COMMIT`: the manager waits for the result, up to a
fixed limit of its own. Giving up on a `COMMIT` that was already sent could leave its outcome
unknown.

## Consequences

### Positive Consequences

- Conflicts are handled in one place, in one way. Usecases need no retry loop.
- The manager never runs a committed transaction again, so its own retry does not apply a
  database change twice.
- Inside the application, an unknown outcome can be told apart from a failure. An HTTP client
  sees an ordinary 500.
- Retry parameters can be changed per deployment without changing code.
- With the outbox, whether a side effect is safe to retry is visible in the schema.

### Negative Consequences

- A caller has to understand the idempotency rule. Publishing to a broker inside `fn`
  produces duplicates that tests rarely show. Convention and review enforce the rule, not the
  type system.
- Under heavy contention, retries add latency and database work. The connection is returned
  between attempts.
- Outside the three certain cases, an error from `COMMIT` is reported as an unknown outcome
  even where PostgreSQL did roll back. A deferred constraint that failed is one example.
- After an unknown outcome, the client has to find out what happened. Where the operation
  supports an `Idempotency-Key`, the client can send the same request with the same key again
  while the key is kept, because the key is stored in the same transaction as the change
  ([ADR-0066](0066-single-tx-at-most-once-idempotency.md),
  [ADR-0068](0068-idempotency-fixed-ttl.md)). Elsewhere it depends on the operation.
- A request that has ended can hold its connection until `COMMIT` answers or the limit
  passes.

## Alternatives Considered

### Let callers retry

Rejected: every usecase would need its own loop, with its own count and backoff, and
forgetting one is silent.

### Retry without a limit

Rejected: under contention, attempts that keep failing would hold resources indefinitely.

### Retry only when the caller asks for it

Rejected: every transaction should be safe to retry, and a separate method makes it easy to
use the one that does not retry without deciding to.

### Retry nested calls with savepoints

Rejected: retrying the outermost transaction already repeats everything inside it.

### Treat every error from COMMIT as an unknown outcome

Rejected: it is the simpler rule, but 40001 and 40P01 say that nothing was committed.
Reporting them as unknown would give up a retry that is safe, and SERIALIZABLE can report a
conflict only at `COMMIT`.

### Answer 503 for an unknown outcome

Rejected: 503 tells clients and proxies that the request can be sent again later, and for an
operation without an idempotency key that can apply the change twice.

### A separate error code for an unknown outcome

Not adopted: a client could tell this case from other 500 responses, but it would add a case
to the API contract. It can be added later without changing the rest of this decision.

## Notes

- The error keeps its `*pgconn.PgError` in the chain, so the retry check can read the SQLSTATE:
  Error Handling Rules in [`docs/rules.md`](../rules.md#error-handling-rules).
- Contract for callers:
  [`internal/usecase/boundary/tx/README.md`](../../internal/usecase/boundary/tx/README.md).
- Cancellation and time limits: *Cancellation and COMMIT* in
  [`internal/infrastructure/rdb/driver/README.md`](../../internal/infrastructure/rdb/driver/README.md#cancellation-and-commit).
- Retry and backoff are implemented in `pkg/retry` and `pkg/backoff`.
