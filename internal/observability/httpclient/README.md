# observability/httpclient

The instrumented **outbound HTTP transport** of this application, with the SSRF guard built in, and
the client that hands it to external SDKs.

It imports the parent package `observability` only for the propagator, and the parent does not
import it. Retry, circuit breaker, budget and timeouts are not here: they belong to
[`internal/infrastructure/httpclient`](../../infrastructure/httpclient/README.md), which sends
through this transport.

Code outside this directory imports it as `otelhttpclient`, because `httpclient` is already the name
of that package.

## Structure

|File|Role|
|---|---|
|`transport.go`|`HTTPClientTransport` and the order of the transport chain|
|`propagation.go`|Per-call switch for injecting the trace context|
|`url_redaction.go`|Keeps the query and the fragment out of the span, not out of the request|
|`egress_guard.go`|The destination check made at dial time|
|`outbound.go`|`OutboundHTTPClient`, the client for external SDKs|
|`test_kit.go`|Transports for tests|

## Transport

- `NewHTTPClientTransport(tp, propagator)` — wraps a base `http.Transport` with an `otelhttp`
  layer (automatic client spans) plus a dial-time SSRF guard. `RoundTripper()` exposes the
  underlying `http.RoundTripper`. The metrics of `otelhttp` itself are turned off; the RED metrics
  come from `NewHTTPClientMetrics` in [`metrics/`](../metrics/README.md).
- **SSRF guard** — validates the *resolved* destination IP at dial time (so DNS-rebinding is
  also caught): link-local / metadata, unspecified, and reserved / bogon ranges are **always**
  blocked; loopback / private / CGNAT (`100.64.0.0/10`) are blocked **unless** explicitly
  allowed. The reasons are in
  [ADR-0025](../../../docs/adr/0025-egress-ssrf-guard.md).
- `ContextWithTracePropagation(ctx, enabled)` — per-call toggle for whether
  `traceparent` / `baggage` are injected into the outgoing request (suppress propagation to
  untrusted downstreams with `false`).
- `ContextWithAllowPrivateNetwork(ctx, allowed)` — per-call toggle allowing private / loopback
  destinations (default is deny).

## Client for external SDKs

`NewOutboundHTTPClient(transport, allowPrivateNetwork)` returns an `OutboundHTTPClient` for an SDK
that cannot go through `internal/infrastructure/httpclient`. The SDK keeps its own retry and timeouts.

- `allowPrivateNetwork` applies to every request of the client.
- **Do not build clients with different values from the same transport.** The check runs only when a
  connection is dialed, so a client that must refuse a destination could reuse a connection that the
  other client opened.
- Only `307` and `308` are followed, because they keep the method and the body. Any other `3xx` is
  returned as it is, and so is the redirect that would be the tenth in a row. A redirect target passes
  the same destination check.
- `NewDisabledOutboundHTTPClient(allowPrivateNetwork)` emits no span, for a CLI that does not build
  the DI graph. The guard stays on.

## Test Support

|Function|Description|
|---|---|
|`NewNoopHTTPClientTransport`|`HTTPClientTransport` with the SSRF guard disabled (allows loopback / httptest targets)|
|`NewGuardedHTTPClientTransport`|`HTTPClientTransport` with the SSRF guard left **enabled**, for tests that assert the guard itself|

## Test Strategy

The general rules are in the [parent README](../README.md#test-strategy). These are specific to this
package.

- **Redaction vs propagation** — the outbound HTTP transport redacts secrets from the span while leaving the actual request untouched. Assert **both** halves in the same test; asserting only the redaction cannot distinguish it from having mangled the request.
- **Conditional propagator** — the two directions are not symmetric, and the asymmetry is the contract: `Inject` branches on the flag (suppressed only when it is explicitly false) and needs both sides asserted, because the suppressed branch is the one that silently drops trace continuity; `Extract` delegates unconditionally, so assert the delegation rather than inventing a second branch for it.
- **Never weaken the guard and run the whole package** — some tests name external and link-local addresses and rely on the guard to stop the connection. To see a test fail, run only the one that calls `guardedDialControl` directly.
