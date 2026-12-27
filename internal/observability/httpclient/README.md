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
|`url_redaction.go`|Keeps the query and the fragment out of the span, and those and the userinfo out of the error, not out of the request|
|`safe_error.go`|An error that shows only a text that may leave the process, and leaves `errors.Is` and `errors.As` to the original|
|`transport_error.go`|Turns the errors of the transport and of the response body into that form|
|`egress_guard.go`|The destination check made at dial time, and the connection pools split by it|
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
- **Two connection pools** — the check runs only when a connection is dialed, so requests that allow
  private destinations and requests that do not never share a connection.
- `IsDestinationBlocked(err)` — whether an error is a refusal by the guard. The error also tells the AWS
  SDK not to retry within the call.
- **Error text** — an error from sending, or from reading the response body, carries only fixed words, a
  numeric IP and port, and the text of the OS (`SafeTransportError`). An error of an unknown kind shows
  its type name. The words that the AWS SDK looks for when it decides on a retry are kept in every case.
  The name that DNS could not resolve and the names in a certificate are not shown.
  `errors.Is` and `errors.As` ask the original by the rules of `pkg/xerrors`, and the `error.type` of the
  span is the same as for the original.
  The original is not reachable through `Unwrap`.
  The error for a plain HTTP answer from a TLS peer keeps its value when sending fails, so `net/http` can
  still turn it into `http.ErrSchemeMismatch`. When the body is read, it gets a fixed text.
  The body of a `101` response is returned as it is.
- `ContextWithTracePropagation(ctx, enabled)` — per-call toggle for whether
  `traceparent` / `baggage` are injected into the outgoing request (suppress propagation to
  untrusted downstreams with `false`).
- `ContextWithAllowPrivateNetwork(ctx, allowed)` — per-call toggle allowing private / loopback
  destinations (default is deny).

## Client for external SDKs

`NewOutboundHTTPClient(transport, allowPrivateNetwork)` returns an `OutboundHTTPClient` for an SDK
that cannot go through `internal/infrastructure/httpclient`. The SDK keeps its own retry and timeouts.

- `allowPrivateNetwork` applies to every request of the client.
  Clients with different values can share one transport.
- Only `307` and `308` are followed, because they keep the method and the body. Any other `3xx` is
  returned as it is, and so is the redirect that would be the tenth in a row. A redirect target passes
  the same destination check.
- A redirect to another host removes the same headers as the client that the AWS SDK uses by default.
  `Test_sensitiveRedirectHeaders` fails when the SDK changes its list.
- `Do` is the only way to send. The URL in the `*url.Error` it returns has no query, userinfo or
  fragment (`RedactURLError`). A URL whose parts cannot be told apart, or that has no host, becomes
  `upstream`. The cause goes through `SafeTransportError`, so the SDK decides on retries as before.
  For a URL taken as it is from a setting or a response, use `RedactURL`.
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
- **Error text vs judgment** — assert that the text has no mark of the peer **and** that the judgment is unchanged. Compare with the text of a real error where the text must stay the same.
- **Conditional propagator** — the two directions are not symmetric, and the asymmetry is the contract: `Inject` branches on the flag (suppressed only when it is explicitly false) and needs both sides asserted, because the suppressed branch is the one that silently drops trace continuity; `Extract` delegates unconditionally, so assert the delegation rather than inventing a second branch for it.
- **Pool separation** — open a connection with a request that allows private destinations, then assert that a request that does not is refused **and** that the server saw no second request. Cover HTTP/1.1 reuse and HTTP/2 multiplexing separately, because HTTP/2 shares a connection that is still in use.
- **Never weaken the guard and run the whole package** — some tests name external and link-local addresses and rely on the guard to stop the connection. To see a test fail, run only the one that calls `checkDestination` directly.
