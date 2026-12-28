# observability/metrics

The **OTel meter instruments** of this application: one type per subsystem that records values. They
are exported over OTLP when `MetricsEnabled()`.

It imports no other package under `internal/`, and the parent package `observability` does not
import it. The providers stay in the parent; each instrument constructor takes the `MeterProvider`
as an argument.

The subdirectories hold the Prometheus collectors ([buildinfo](buildinfo/README.md),
[queue](queue/README.md)), which are scraped from the process instead of exported.

## Instruments

Labels are kept low-cardinality and free of secrets / PII.

|Constructor|Meter (`go-boilerplate/...`)|Instruments|Owner|
|---|---|---|---|
|`NewOutboxMetrics`|`/outbox`|`outbox.lag_seconds` (gauge), `outbox.dead` (counter), `outbox.blocked_streams` (gauge); all labelled by `channel`|outbox relay|
|`NewWorkerMetrics`|`/worker`|`received` / `processed` / `failed` / `retried` / `dlq` / poll & extend errors (counters), latency (histogram), in-flight (up-down)|worker engine (broker-agnostic)|
|`NewIdempotencyMetrics`|`/idempotency`|`requests` / `failures` / `expired_cleanup` / `expired_cleanup_failure` (counters); labels limited to `operation_id` / `result` / `phase` / `job`|idempotency subsystem|
|`NewHTTPClientMetrics`|`/httpclient`|RED (`requests` / `errors`, latency histogram) + `retries`, in-flight, `breaker_state` gauge|outbound HTTP client substrate|
|`NewRealtimeMetrics`|`/realtime`|connection (active / accepted / reconnects / rejected / closed / duration), replay & catch-up (executions / events / depth / failures / in-flight / admission timeouts / lag), delivery (latency, EventLog appends & lag, wakeup publish failures, recovery, revocation checks), cleanup (lease heartbeat failures, executions, instances); labels limited to `reason` / `trigger` / `result` / `outcome`|Realtime Delivery (serve, relay and the cleanup job share the meter; each process's DI module provides it)|

`RealtimeResultOK` / `RealtimeResultError` / `RealtimeResultConflict` are the values of the `result`
label of the realtime meter.

## Adding an instrument

- Declare it through `meterBuilder`, which keeps the first construction error.
- Register the constructor in the DI module of the process that records it.
- The realtime instruments are declared only in `realtime_metrics.go`. `internal/architest` checks
  the names and labels in that file, and rejects any other non-test file under
  `internal/observability` that uses the name of the realtime meter or adds a method to
  `RealtimeMetrics`.

Code outside this directory imports it as `otelmetrics`, because `metrics` is already the name of
variables and of other packages.

## Test support

|Function|Description|
|---|---|
|`NewNoopWorkerMetrics`|`WorkerMetrics` on a no-op meter|
|`NewNoopHTTPClientMetrics`|`HTTPClientMetrics` on a no-op meter|
|`NewNoopOutboxMetrics`|`OutboxMetrics` on a no-op meter|
|`NewNoopRealtimeMetrics`|`RealtimeMetrics` on a no-op meter|
|`NewObservedWorkerMetrics`|`WorkerMetrics` whose recorded values can be read back via `CounterValue`|
|`NewObservedHTTPClientMetrics`|`HTTPClientMetrics` whose recorded values can be read back via `LabelValues`|
|`NewObservedRealtimeMetrics`|`RealtimeMetrics` whose recorded values can be read back via `CounterValue` / `HistogramCount`|

The test strategy is in the [parent README](../README.md#test-strategy).

## Test coverage exception (extraordinary measure)

|File|Function|Uncovered branch|Why exempt|
|---|---|---|---|
|`test_kit.go`|`NewNoop{Worker,HTTPClient,Outbox}Metrics`|`t.Fatalf` guards|Test-support helpers; the no-op provider never errors, and `*testing.T` cannot be faked without a signature change|

The rule for adding an entry is in the
[parent README](../README.md#test-coverage-exception-extraordinary-measure).
