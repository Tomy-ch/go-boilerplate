# httpclient

`internal/infrastructure/httpclient` provides a **resilient substrate for outbound HTTP** (retry / circuit breaker / budget / tracing), consumed by semantic interface implementations such as gateways and publishers.

## Architectural Position

```mermaid
flowchart TB
    subgraph "Usecase Layer"
        GW["&lt;service&gt;.Gateway interface"]
        PUB["publisher.Publisher interface"]
    end
    subgraph "Infrastructure Layer"
        GWImpl["webapi/&lt;service&gt; gateway"]
        PUBImpl["publisher impl"]
        Sub["httpclient.Client substrate"]
    end

    GWImpl -. implements .-> GW
    PUBImpl -. implements .-> PUB
    GWImpl --> Sub
    PUBImpl --> Sub
```

This package does **not** implement a domain / usecase boundary interface. It is a driver-level substrate (the HTTP counterpart of `rdb/driver`), consumed by `webapi/` and `publisher/`. Callers express only intent (`Request`) and result (`Response`); status interpretation, `apperror` mapping, timeout / retry / budget / breaker / observability all stay inside the substrate.

## Design Policy

- net/http is never exposed: own types (`Method` / `Header` / `Request` / `Response` / `Downstream`) are public, and status interpretation + `apperror` mapping are closed inside the substrate (the HTTP version of `pgerror.NormalizeError`).
- `Method` is a **closed type** (struct-backed, unexported field): an arbitrary method string such as `Method("garbage")` is rejected at compile time rather than at runtime — use the defined factory functions (`MethodGet()` … `MethodDelete()`). The zero value `Method{}` is still constructible, so it is rejected at `Do` with `ErrInvalidArgument`. Build requests with `NewRequest(method, downstream, url, opts...)` — `method` / `downstream` / `url` are required by the signature, and optional fields use `WithHeader` / `WithBody` / `WithIdempotencyKey` / `WithRetry` (the last sets `AllowRetry` + `IdempotencyKey` together; an empty key via `WithRetry("")` is rejected at `Do`). When `WithIdempotencyKey` and `WithRetry` are combined, the key specified last is the one sent and `WithIdempotencyKey` leaves the retry permission as it is; either option overrides an `Idempotency-Key` passed through `WithHeader`.
- `Request` is an **immutable value object**: all fields are unexported, so it is constructible only through `NewRequest` + `With*` options and readable only through getters (`NewRequest` copies the header and body it is given, and `Header()` / `Body()` return copies, so the internal state can't be mutated). The type prevents arbitrary method strings at compile time; the remaining invalid states the type can't express away — the zero-value `Method{}`, `AllowRetry` with an empty `IdempotencyKey` via `WithRetry("")`, or an `IdempotencyKey` that cannot be carried as a header value (blank, with leading or trailing whitespace, or containing a control character) — are rejected at runtime inside `Do` with `ErrInvalidArgument`.
- Per-`Downstream` resilience is resolved by `Registry`: each gateway contributes a `DownstreamProfile` to the `httpclient_profiles` fx group, and unregistered keys fall back to `DefaultProfile`.
- A downstream whose missing profile must not fall back unnoticed contributes its key through `RequiredDownstream()` to the `required_downstreams` fx group (`internal/di/module/httpclient.go`): an unregistered required key fails DI startup instead of silently taking `DefaultProfile`.
- Retry safety is method-aware: idempotent methods (GET / PUT / DELETE) are always retry-safe; non-idempotent methods (POST / PATCH) are retried only when `AllowRetry` is set, which then requires `IdempotencyKey`.
- Retryable outcomes are 5xx / 429 / transport failures. Not retried: 4xx other than 429, an unfollowed redirect, a body over `MaxResponseBytes`, success, context cancellation, and a destination the dial guard refused. Backoff is exponential with full jitter, honoring a `Retry-After` header when present.
- A per-downstream retry budget (token bucket) caps retry amplification, and a per-downstream circuit breaker (closed / half-open / open) fails fast under sustained downstream faults. A token is taken before the backoff wait and returned if the retry does not start; the retry metric counts only retries that started. While closed it judges only the most recent `MinRequests` attempts, so a long healthy period does not delay opening: it opens once that window is full and its failure rate reaches `FailureThreshold` (at 1.0, only when every attempt in the window failed). The breaker does not count an attempt that got no response for a reason unrelated to the downstream: the caller's context ended, the dial guard refused the destination, or the request could not be built. In half-open, such an attempt returns its probe slot. A result that arrives after the breaker has changed state is discarded. `NewRegistryFromProfiles` rejects a `FailureThreshold` outside (0, 1] or a `MinRequests` below 1, so a misconfigured profile fails DI startup.
- Two timeout layers are enforced: a per-attempt timeout and an overall timeout; when the backoff wait would not end before the overall deadline and the caller's own deadline, the retry is abandoned and the last result is returned.
- Security defaults: redirects are not followed (`http.ErrUseLastResponse`, SSRF surface reduction), response bodies are read only up to `MaxResponseBytes`, error messages keep the scheme, host and path of the URL but not the query / userinfo / fragment, and name the cause only by fixed items ([`SafeTransportError`](../../observability/httpclient/README.md#transport)), trace propagation is opt-out per downstream, and private-network access is opt-in (`DefaultProfile` denies it). The post-DNS dial guard (in `internal/observability/httpclient`) always blocks link-local (cloud metadata `169.254.169.254`) / unspecified / bogon-reserved ranges (TEST-NETs, Future Use, IETF Assignments, Benchmarking, IPv6 Documentation), and blocks loopback / private (RFC1918, ULA) / CGNAT (RFC 6598 `100.64.0.0/10`) unless `AllowPrivateNetwork` is set.
- Transport / status events are normalized into `apperror` sentinels (`ErrUnavailable` / `ErrCanceled` / `ErrInvalidArgument` etc.); a destination the dial guard refused is `ErrDestinationBlocked`, which wraps `ErrUnavailable`; callers branch on sentinels rather than on raw status (the one exported exception is the retry verdict below — [ADR-0024](../../../docs/adr/0024-outbound-http-resilience.md)).
- A 2xx whose body the caller cannot use is still a completed request to this substrate. The caller reports it through `RecordInvalidResponse`, which adds to `httpclient.errors` with the reason `invalid_response`; the request count, retries and the circuit breaker are unaffected.
- `RetryableOutcome` is exported as the substrate's sole retry verdict, for a caller that must tell a permanent failure from a transient one (the outbox relay's dead-letter decision is the current one). It exists because the sentinels alone cannot carry that distinction: an outcome that is deterministic for a reason internal to the substrate — a response exceeding `MaxResponseBytes`, a destination the dial guard refused (also visible as `ErrDestinationBlocked`) — keeps `ErrUnavailable` so the HTTP vocabulary stays honest, and is separated from the retryable 503s only here. A caller re-deriving a status table would silently lose those cases and split the rule across two packages.

## DI Registration

Registered by the `httpclient` module in `internal/di/module/httpclient.go`. Each downstream contributes a `Profile` to the `httpclient_profiles` group, which the `Registry` aggregates.

```go
fx.Module("httpclient",
    fx.Provide(
        provideHTTPClientRegistry,
        httpclient.New,
    ),
)
```

## Test Strategy

This is a substrate with no database, so the infrastructure layer's real-DB strategy does not apply.
Everything closes in-process: an `httptest` server for the downstream, an injected clock for time.

- **The downstream is an in-process `httptest` server** scripting status / headers / body / transport
  failure. No real network, no external service.
- **Time is injected, never waited on.** The `clock` testkit doubles (`NewStepClock` / `NewNoopSleeper`)
  make backoff, `Retry-After`, the per-attempt timeout and the overall timeout deterministic. A test that
  sleeps real time is flaky by construction and is the anti-pattern this package guards against — a
  deadline case pins the abort using the step clock's advance against `OverallTimeout`, not wall time.
- **Retry policy is pinned from both sides.** Retried: 5xx / 429 / transport failure, for an idempotent
  method or one carrying `WithRetry`. Not retried: 4xx other than 429, an unfollowed redirect, a
  body over `MaxResponseBytes`, success, context cancellation, a destination the dial guard refused,
  and a non-idempotent method without an idempotency key. Assertions go through the mapped `apperror`
  sentinel with `errors.Is`, never a raw status code — that is the contract callers are given.
- **Breaker and budget are pinned per state transition**, not by timing: closed → open on sustained
  faults, open → half-open, half-open → closed / open, and the token bucket's consume / refill
  arithmetic. Each transition is its own subject with its own test.
- **Unexported helpers unreachable through `Client`** (request construction guard, profile resolution)
  are covered by `*_internal_test.go` in the same package.

## Test coverage exception

The following uncovered branch is exempt from the near-100% expectation as **structurally
unreachable**; no contrived test or extra implementation is added to reach it:

- `client.go` `doWithRetry` — the trailing `return resp, err` after the retry loop. Every
  iteration returns inside the loop (the final attempt hits `attempt == maxAttempts`), so
  the trailing return exists only to satisfy the compiler and is never executed.

**Governance:** coverage exceptions are **not added at will** — a new entry requires an
appropriate approver's (e.g. architect) sign-off.
