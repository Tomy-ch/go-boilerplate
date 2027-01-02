---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [http, security, infrastructure]
---

# ADR-0025: Adopt an egress SSRF / dial-guard security posture for outbound HTTP

## Status

accepted

## Context

The application makes outbound HTTP calls to URLs that are at least partially under operator
or user influence: gateway endpoints configured at deploy time, webhook receiver URLs stored
in the database, and the outbox publisher endpoint. If any such URL can be pointed at an
internal IP address, an attacker can leverage the server as a proxy to access internal
services, cloud metadata endpoints, or other resources that are unreachable from the public
internet. This class of vulnerability is Server-Side Request Forgery (SSRF).

Key threat vectors specific to this application:

**Cloud metadata service.** Cloud providers typically expose instance metadata (including
temporary credentials) at `169.254.169.254` (link-local unicast). A URL like
`http://169.254.169.254/latest/meta-data/iam/security-credentials/` would return credentials if
reached. Standard HTTP libraries do not block this address.

**DNS rebinding.** A DNS response may resolve a hostname to a private IP that was not
intended. Blocking a hostname at URL-parse time is insufficient because the IP seen at
connection time may differ. The guard must run post-DNS, at dial time, against the resolved IP.

**Private-network access from misconfigured operator URLs.** An operator who supplies a
webhook URL might accidentally (or intentionally) provide an RFC1918 address. Without a guard,
the application silently connects to internal services.

**Redirect-based SSRF.** A public endpoint may respond with a redirect to a private IP.
Following redirects without validation extends the SSRF surface.

Go's standard `net/http` does not guard against any of these vectors out of the box. Relying
solely on network-layer egress controls (firewall, security-group rules) provides defence in
depth but does not prevent DNS rebinding and is not visible at the application layer.

## Decision

All outbound HTTP transport runs through `internal/observability/httpclient.HTTPClientTransport`, which
wraps the base `*http.Transport` with a `net.Dialer` whose `ControlContext` is set to the
function that `guardedDialControl` returns. The guard runs **post-DNS at dial time** — it inspects the resolved IP
address in the `address` argument passed by the kernel after name resolution, not the original
hostname in the URL — which also prevents DNS rebinding attacks.

**Scope: egress, not credential resolution.** "Outbound HTTP" here means a call this application
makes *to somewhere else* — the destinations the Context enumerates, all of them operator- or
user-influenced. It does not cover the AWS SDK's credential chain, which asks the platform the
process already runs on who that process is. Those requests keep the SDK's own transport. See
[Guarding the AWS credential chain](#guarding-the-aws-credential-chain) for why extending the
guard there is the wrong move, and
[`internal/infrastructure/awsclient/README.md`](../../internal/infrastructure/awsclient/README.md)
for exactly what that leaves outside the guard.

The guard enforces a two-tier blocking policy:

**Always blocked (regardless of configuration):**

- Link-local unicast (`169.254.0.0/16`, `fe80::/10`) and link-local multicast (`224.0.0.0/24`,
  and IPv6 multicast addresses with scope 2, such as `ff02::/16`) — cloud metadata services and
  similar internal endpoints.
- Unspecified address (`0.0.0.0`, `::`) — not a valid destination.
- Bogon / reserved ranges that are never legitimate public destinations: "This network"
  (`0.0.0.0/8`), Future Use (`240.0.0.0/4`), IETF Protocol Assignments (`192.0.0.0/24`),
  TEST-NET-1/2/3 (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`), Benchmarking
  (`198.18.0.0/15`), IPv6 Documentation (`2001:db8::/32`).

**Blocked by default, allow-listable per downstream:**

- Loopback (`127.0.0.0/8`, `::1`)
- Private networks (RFC1918 `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`; ULA
  `fc00::/7`)
- CGNAT shared address space (RFC 6598 `100.64.0.0/10`) — Go's `net.IP.IsPrivate` does not
  cover CGNAT, so it is checked explicitly.

A downstream that legitimately calls internal services (e.g. an internal gateway) sets
`AllowPrivateNetwork = true` in its `Profile`. External-facing downstreams (e.g. the outbox
publisher) set `AllowPrivateNetwork = false` explicitly. The flag is propagated from the
`Profile` into a context value (`allowPrivateNetworkKey`) per attempt by the
`httpclient.Client`, so each attempt's dial inherits the correct posture.

In addition, the `httpclient` substrate does not follow redirects (`http.ErrUseLastResponse` on
`CheckRedirect`), preventing redirect-based SSRF where a public endpoint redirects to a private
IP. The client handed to an external SDK follows 307 and 308 only, the statuses the AWS SDK's
own client follows. A redirected request keeps the client's private-network setting, and a new
connection to its target is checked at dial time. When it leaves the original host, the headers
that carry AWS credentials or customer keys are removed, as the AWS SDK's own client does.
`HTTPClientTransport` maintains separate connection pools for the two values of
`AllowPrivateNetwork`, so requests with different settings never share a connection.

The `HTTPClientTransport` also wraps the base transport with OpenTelemetry instrumentation
(`otelhttp`) and a conditional trace-propagation filter, so the guard is wired in as part of
the single canonical transport used by all outbound calls (see
[ADR-0024](0024-outbound-http-resilience.md)).

## Consequences

### Positive Consequences

- The guard runs post-DNS, so DNS rebinding attacks are blocked even when the hostname
  appears benign at URL-parse time.
- Every egress call shares one transport instance, so the guard cannot be accidentally omitted
  by a new gateway or publisher implementation. The one path that does not reach it is credential
  resolution, and that is a decision recorded below rather than an omission a new implementation
  can repeat.
- Link-local (`169.254.x.x`) and bogon-reserved ranges are blocked unconditionally; no
  misconfiguration can re-enable them.
- The `AllowPrivateNetwork` flag is per-downstream and defaults to `false`, so a downstream that
  does not set it, or is not registered, is refused a new connection to a loopback, private, or
  CGNAT address.
- The substrate follows no redirect, which prevents a second class of SSRF (redirect chains to
  internal IPs); where the SDK client follows one, a new connection to the target is checked.

### Negative Consequences

- A new gateway that calls an internal service must remember to set `AllowPrivateNetwork =
  true` in its `DownstreamProfile`; forgetting causes dial failures against internal IPs.
- The guard fires synchronously at dial time; a blocked dial results in an error that the
  `httpclient` substrate normalises to `ErrUnavailable` and does not retry, even when the cause
  is a transient wrong DNS answer. The AWS SDK does not retry it within one call either. That
  verdict covers one call, not an outbox row: the row stays `pending` and is sent again after
  its backoff ([ADR-0062](0062-outbox-dead-on-permanent-error.md)).
- Testing outbound calls against local test servers requires either the permissive dial control
  (`permissiveDialControl`, unexported, and handed to a transport only by a test helper that
  takes `*testing.T`; an architecture test rejects a use of either from a file that is not test
  support) or setting `AllowPrivateNetwork = true` in the test profile.
- **The guard disables the environment-derived proxy** (`base.Proxy = nil`), because a proxy would
  make the dial land on the proxy's IP rather than the final destination and the check would inspect
  the wrong address. In an environment that blocks direct egress and mandates a forward proxy, this
  means outbound HTTP stops working altogether — injecting `HTTP_PROXY` does not restore it, so the
  proxy has to be absorbed at the network layer instead.

## Alternatives Considered

### Host / IP allow list only

Permit only explicitly approved hosts or IP ranges; reject everything else. Provides a tighter
posture. Rejected because it requires updating the allow list for every new downstream and
makes the guard harder to operate in diverse environments. The deny-list approach (block known
bad ranges, allow the rest) is more operationally practical while still covering the primary
SSRF targets.

### Network-level egress controls only (firewall / security group)

Cloud security groups and host-based firewalls can restrict outbound connections. Rejected as
the sole control because: (a) firewall rules do not see DNS rebinding — the IP at connection
time may differ from what the firewall pre-approved; (b) they are infrastructure-layer
controls invisible to the application, making it harder to audit application-level security
intent; (c) defence in depth is better than a single control point.

### No redirect guard

Allow the substrate's `http.Client` to follow redirects (default behaviour). Rejected because a
public HTTP endpoint may issue a 3xx redirect to a private IP, bypassing the dial guard for the
initial request. Returning the last response (`http.ErrUseLastResponse`) forces the caller to
decide whether to follow the redirect, keeping the decision at the application layer.

### Guarding the AWS credential chain

Pass a guarded transport to `config.LoadDefaultConfig` so the credential chain is covered too.
The guard denies link-local unconditionally and EC2's IMDS (`169.254.169.254`) and ECS's task
metadata (`169.254.170.2`) live there, so this needs a second dial control that permits
link-local while keeping every other rule. Rejected on three independent grounds, any one of
which is sufficient:

- **It cannot cover the chain.** `config.resolveHTTPCredProvider` forwards `APIOptions` and
  `Retryer` to `endpointcreds.Options` but not `HTTPClient`, so the ECS / EKS container-credential
  provider falls back to `awshttp.NewBuildableClient()` regardless. The variant transport would
  reach IMDS, STS, and SSO but never the container path — buying a partial perimeter with a new
  transport type and its wiring.
- **It breaks a legitimate deployment shape.** The guarded transport sets `Proxy = nil`, because a
  proxied dial lands on the proxy's IP and the destination check becomes meaningless. STS
  (web-identity / IRSA) and SSO are public HTTPS endpoints, so forcing them direct breaks
  credential resolution wherever egress is only permitted through a forward proxy. That is the
  "no forward proxy" situation this repository assumes.
- **There is nothing left to defend.** What the guard would prevent is a redirected credential
  request (`AWS_EC2_METADATA_SERVICE_ENDPOINT`, `AWS_CONTAINER_CREDENTIALS_FULL_URI`,
  `HTTPS_PROXY`). All three are process environment variables, and whoever can set them can read
  the credentials directly.

The posture here is also **already decided by the SDK**, which is the authority this repository
defers to: `config.resolveLocalHTTPCredProvider` restricts the one env-overridable plaintext
endpoint to loopback and the known ECS / EKS addresses (`isAllowedHost` / `isIPAllowed`). Layering
a second, weaker perimeter over a standard that has settled the question is the kind of
speculative abstraction this repository rejects.

A narrower variant — keep the destination-IP check but leave `Proxy` alone — does not survive
either: with a proxy in the path the check inspects the proxy's address, so it stops being a
destination check at all.

### Per-gateway custom transport

Each gateway constructs its own transport with or without a guard. Rejected because it creates
a footgun: a new gateway that omits the guard silently opens an SSRF surface. The single
canonical transport in `HTTPClientTransport` makes it structurally impossible to bypass the
guard.

## Notes

- Guard implementation: `internal/observability/httpclient/egress_guard.go`
  (`guardedDialControl`, `reservedPrefixes`, `cgnatPrefix`, `allowPrivateNetworkFromContext`).
- Transport construction: `NewHTTPClientTransport` wires `guardedDialControl` into the base
  transport and wraps it with `otelhttp`.
- Consumer that sets `AllowPrivateNetwork = false` for an external downstream:
  `internal/infrastructure/publisher/http_publisher.go` (`NewDownstreamProfile`).
- Resilience substrate that propagates the `AllowPrivateNetwork` context flag per attempt:
  `internal/infrastructure/httpclient/attempt.go` (`attempt`).
- Retry verdict for a refused destination: `RetryableOutcome` in
  `internal/infrastructure/httpclient/retry.go`; for an outbox row delivered over HTTP,
  `internal/infrastructure/publisher/classify.go`.
- Related: [ADR-0024](0024-outbound-http-resilience.md) (resilience substrate that hosts
  this transport).
- source: `internal/observability/httpclient/egress_guard.go`;
  `internal/infrastructure/httpclient/README.md` (§ "Design Policy", security defaults).
