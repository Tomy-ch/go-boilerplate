# Observability Subsystem Design Reference

This document consolidates the observability subsystem's **role theory, signal lifecycles, implementation locations, provided capabilities, what an integrator must implement, and glossary** into a single reference, derived from a close reading of the implementation. For the package-level API overview see the README; for the subsystems it instruments see [worker.md](worker.md), [outbox.md](outbox.md), [idempotency.md](idempotency.md), and [rest.md](rest.md).

---

## 1. Role theory (what, and what for)

Observability is **not a layer** — it is a **cross-cutting substrate** that every layer draws on to emit the three OpenTelemetry signals (**traces / metrics / logs**) without any layer learning the OTel SDK. Application code depends only on the small `LayerTracer` / helper surface; the SDK is **encapsulated inside `internal/observability`**.

Two design invariants shape everything below:

- **Vendor-neutral OTLP only.** The package wires the plumbing to speak OTLP to a Collector / Agent sidecar. Vendor specifics (Grafana / Datadog / New Relic) live in that Collector, never here.
- **Config-driven, independently gated, fail-safe.** Each signal is turned on by its own `OBS_*_EXPORTER` value; when off, a no-op fallback runs (no exporter, no goroutine). A failure in observability must never affect business processing; a signal that is enabled with settings that cannot export is a configuration error instead, and stops startup.

Responsibility split (who owns what):

| Component | Layer | Responsibility | Does NOT hold |
| --- | --- | --- | --- |
| **providers** (`TracerProvider` / `MeterProvider` / `LoggerProvider`) | observability/provider | build the SDK pipeline per signal, gated on config | export destination policy, vendor knobs |
| **`TracerFactory` / `LayerTracer`** | observability | per-layer span namespaces | business logic, log lines |
| **meter instruments** (`OutboxMetrics` / `WorkerMetrics` / `IdempotencyMetrics` / `HTTPClientMetrics`) | observability/metrics | own a meter, expose typed record methods | when/what to record (the owning subsystem decides) |
| **Prometheus collectors** (`buildinfo` / `queue`) | observability | expose process/broker state on the scrape endpoint | push over OTLP |
| **application code** (usecases / repositories, and controllers outside a generated strict handler) | controller / usecase / infra | `Start` a span, `record` a metric at the right moment | provider construction, exporter selection |
| **`StrictMiddleware`** (`httpstack/observability`) | controller | start one controller span for each invocation of a generated strict handler method, after binding and any outer strict middleware checks | the HTTP root span, usecase / infra spans |
| **DI wiring** (`ObservabilityModule` + shutdown hook) | di | provide the providers, register `Shutdown` | business logic |
| **`ObservabilityConfig`** | config | the `OBS_*` typed settings (exporter toggles, protocol, masking, target status codes) | vendor-specific OTLP keys |
| **`EndpointConfig`** | config | `ENDPOINT_OTLP`, the shared export destination | credentials (they belong in the Collector) |

Design principle (invariant): **the providers are lifecycle-agnostic** — they return the concrete SDK providers (which expose `Shutdown`) and let the DI hook own shutdown registration, so `observability` never imports `di/lifecycle`.

---

## 2. Signal lifecycles (state transitions)

### 2.1 Provider construction (per signal, config-gated)

Each provider follows the same shape: enabled → build an OTLP exporter and attach it; disabled → return a no-op provider that runs no background goroutine.

```mermaid
stateDiagram-v2
    [*] --> Checking: New{Tracer,Meter,Logger}Provider(obsCfg, epCfg, res)
    Checking --> Invalid: invalid settings for any enabled signal
    Checking --> Deciding: settings of all enabled signals valid
    Invalid --> [*]: startup error
    Deciding --> Exporting: <Signal>Enabled()  (OBS_*_EXPORTER active)
    Deciding --> NoOp: disabled (empty / none)
    Exporting --> Registered: attach exporter (BatchProcessor / PeriodicReader) + otel.Set*
    NoOp --> Registered: resource-only provider, no processor, no goroutine
    Registered --> ShuttingDown: DI OnStop → ProviderShutdowner.Shutdown
    ShuttingDown --> [*]: flush + close (no-op provider has nothing to flush)

    note right of Exporting
      Metrics path additionally starts Go runtime metrics.
      Logs path returns an otelzap core; disabled = nil core (zap → stdout only).
    end note
    note right of Registered
      isActiveExporter(v) = v != "" && !EqualFold(v, "none")
      Each signal is gated independently.
    end note
```

### 2.2 Exporter selection (protocol switch, shared endpoint)

All three signals share `ENDPOINT_OTLP` and `OBS_OTLP_PROTOCOL`. The transport is OTLP only.

```mermaid
stateDiagram-v2
    [*] --> Settings: new<Signal>Exporter(obsCfg, epCfg)
    Settings --> Invalid: exporter not otlp / unknown protocol / endpoint not usable
    Settings --> Protocol: valid
    Protocol --> GRPC: OBS_OTLP_PROTOCOL = grpc
    Protocol --> HTTP: http/protobuf (default) or ""
    Invalid --> [*]: startup error
    GRPC --> [*]: otlp<signal>grpc.New(endpoint)
    HTTP --> [*]: otlp<signal>http.New(endpoint + /v1/<signal>)

    note right of HTTP
      The endpoint is a base URL. The per-signal path
      (/v1/traces, /v1/metrics, /v1/logs) is appended to
      whatever path it carries.
    end note
```

- **Sampling** is fixed in code to `ParentBased(AlwaysSample)`; no environment variable changes it, `OTEL_TRACES_SAMPLER` included.
- **Propagation** is a composite of W3C `TraceContext` + `Baggage`, registered globally via `otel.SetTextMapPropagator` — required for cross-service trace continuity (HTTP inbound/outbound, worker `traceparent`).

---

## 3. Implementation locations (where in the architecture it lives and acts)

### 3.1 Package placement and dependency direction

```mermaid
flowchart TD
    subgraph cfgL["internal/config"]
        OBSCFG["ObservabilityConfig<br/>OBS_* (exporter toggles / protocol / masking)<br/>EndpointConfig<br/>ENDPOINT_OTLP"]
    end
    subgraph obsL["internal/observability = substrate"]
        PROV["provider/provider.go: NewResource / NewTracerProvider / NewMeterProvider"]
        LOGP["provider/log_provider.go: NewLoggerProvider / NewLogCore (otelzap)"]
        TF["tracer_factory.go / layer_tracer.go: TracerFactory → LayerTracer"]
        HELP["helper.go: SpanIDFromContext / NewTraceExtractor"]
        PGX["pgx_tracer.go: NewPgxTracer (otelpgx)"]
        HC["httpclient/: outbound transport + SSRF guard"]
        MET["metrics/: outbox / worker / idempotency / httpclient meter instruments"]
        PROM["metrics/buildinfo + metrics/queue (Prometheus collectors)"]
        SD["provider/shutdown.go: ProviderShutdowner"]
    end
    subgraph diL["internal/di"]
        DIM["module/observability.go: ObservabilityModule"]
        HOOK["server/hook: RegisterObservabilityShutdownHooks"]
    end
    subgraph appL["application layers (consumers)"]
        CTRL["controller: handlers, outbox relay, worker engine"]
        UC["usecase"]
        INFRA["infrastructure: rdb (pgx), external HTTP clients"]
    end
    subgraph logL["internal/logging = foundation"]
        LOGGING["Logger (ctx-native) / TraceExtractor interface / LogCore"]
    end
    subgraph exitL["exit paths"]
        OTLP["OTLP → Collector/Agent (traces/metrics/logs)"]
        SCRAPE["/metrics (promhttp default registry)"]
    end

    OBSCFG --> PROV
    OBSCFG --> LOGP
    DIM --> PROV
    DIM --> LOGP
    DIM --> TF
    DIM --> PGX
    DIM --> HC
    DIM --> PROM
    DIM --> HOOK
    DIM --> HELP
    SD --> HOOK
    LOGP --> LOGGING
    HELP --> LOGGING
    CTRL --> TF
    UC --> TF
    INFRA --> PGX
    INFRA --> HC
    CTRL --> MET
    PROV --> OTLP
    LOGP --> OTLP
    PGX --> OTLP
    MET --> OTLP
    PROM --> SCRAPE

    classDef done fill:#e6ffed,stroke:#2da44e;
    class OBSCFG,PROV,LOGP,TF,HELP,PGX,HC,MET,PROM,SD,DIM,HOOK,CTRL,UC,INFRA,LOGGING,OTLP,SCRAPE done;
```

> Dependencies from the application layers always point **into** `observability`; `observability` itself depends on `config` / `system` / `pkg`, `internal/logging` (the `TraceExtractor` interface it implements + the `LogCore` type that `observability/provider` returns), and the OTel SDK. The reverse never holds — `logging` does not import `observability`, so the trace gate is injected as a `TraceExtractor` rather than pulled. `observability` never imports `di/lifecycle` (shutdown is inverted via `ProviderShutdowner`).

### 3.2 Two metric exit paths (this is deliberate)

| Path | Instruments | How it leaves the process |
| --- | --- | --- |
| **OTLP push** (OTel meter) | `outbox` / `worker` / `idempotency` / `httpclient` / `realtime` + Go runtime + `otelpgx` DB metrics | `MeterProvider` `PeriodicReader` → Collector, only when `MetricsEnabled()` |
| **Prometheus scrape** | `app_build_info` (buildinfo), `worker_queue_*` (queue) | registered to the default registry, served at `/metrics` via `promhttp`, independent of `OBS_*` |

The scrape path exists for values that are naturally *pull* (build identity resolved once at wiring time; broker queue depth polled per scrape) and does not require an OTLP exporter to be enabled.

---

## 4. Provided capabilities (what observability gives you)

The substrate ships the following ready-to-use instrumentation. An integrator mostly **consumes** these; adding new ones is section 5.

| Capability | Surface | Notes |
| --- | --- | --- |
| **Per-layer tracing** | `TracerFactory.Controller()/Usecase()/Infra()` → `LayerTracer.Start`; a generated strict handler gets its span from `StrictMiddleware`, which calls `LayerTracer.StartNamed` | span name `layer.package.function`; spans only, no log lines |
| **Ad-hoc span helper** | `RunWithSpan` (`layer_tracer.go`) | run any function inside a span on a given `LayerTracer`; the layer, package and function names are passed in, so multiple spans in one function can be told apart |
| **Span link to an origin trace** | `LayerTracer.StartWithLink` | parent stays the caller's span, the carrier becomes a link; for work that happens long after — and elsewhere than — the trace that caused it |
| **HTTP root spans** | `echootel` middleware | per-request root span (the controller-layer span largely duplicates it — see README §Design Policy 5) |
| **DB tracing + metrics** | `NewPgxTracer` (`otelpgx`) | connection details suppressed from attributes |
| **Outbound HTTP RED metrics** | `httpclient.NewHTTPClientTransport` + `metrics.HTTPClientMetrics` | requests / errors / latency + retries / in-flight / breaker-state gauge |
| **Subsystem metrics** | `OutboxMetrics` / `WorkerMetrics` / `IdempotencyMetrics` / `RealtimeMetrics` | lag & dead / engine RED + DLQ / idempotency result & GC / SSE connection, replay and delivery lifecycle; low-cardinality labels only |
| **Runtime metrics** | `runtime.Start` | Go GC / mem / goroutine metrics, only when `MetricsEnabled()` |
| **Build-info gauge** | `metrics/buildinfo` → `app_build_info` | same source of truth as `/version` |
| **Queue-depth gauge** | `metrics/queue` → `worker_queue_depth` | pulled from the broker adapter per scrape (approximate on SQS) |
| **OTLP log export** | `NewLoggerProvider` + `NewLogCore` (otelzap) | bridges `zap` → OTLP; disabled ⇒ nil core, stdout only |
| **Context propagation** | `NewTextMapPropagator` (W3C TraceContext + Baggage) | cross-service / cross-worker trace continuity |
| **Test doubles** | `NewNoopTracerFactory`, `NewMock*LayerTracer`, `NewStubSpanContext` | deterministic, no real exporter |

---

## 5. What an integrator implements (the parts you add)

The substrate provides the pipeline and the shared instruments. To observe a new feature you add the following.

```mermaid
flowchart LR
    S["① span your work<br/>LayerTracer.Start / RunWithSpan"]:::need
    M["② a metric (optional)<br/>own a meter, fx.Provide it"]:::need
    P["③ a Prometheus collector (optional)<br/>implement + Register"]:::need
    E["④ enable export per env<br/>OBS_*_EXPORTER=otlp + endpoint"]:::need
    K["⑤ keep secrets out<br/>mask / allowlist labels"]:::need
    S --> M --> P --> E --> K
    classDef need fill:#fff8c5,stroke:#bf8700;
```

| # | Required implementation | Location (recommended) | Reference |
| --- | --- | --- | --- |
| ① | wrap new work in a span | generated strict handlers: register the observability `StrictMiddleware` in `BindHandler`; other instrumented controllers, usecases and repositories: in the method | existing `BindHandler` and `LayerTracer.Start` call sites; `RunWithSpan` for arbitrary code |
| ② | a new metric | a meter-owning struct like `WorkerMetrics`, `fx.Provide`d in the DI module of the process that records it, recorded from the owning subsystem | `metrics/outbox_metrics.go` / `metrics/worker_metrics.go` |
| ③ | a new pull metric | `prometheus.Collector` + a `Register` invoke | `metrics/buildinfo` / `metrics/queue` |
| ④ | turn export on for the environment | `OBS_TRACES/METRICS/LOGS_EXPORTER=otlp` + `ENDPOINT_OTLP` (+ `OBS_OTLP_PROTOCOL`) | `env/.env.*`, `env/README.md` |
| ⑤ | keep secrets/PII out of spans & labels | everywhere instrumentation touches user input | `OBS_MASKED_DB_QUERY_ARGS`, the `IdempotencyMetrics` label allowlist, `otelpgx` connection-detail suppression, `pgerror.SafeError` for the text of DB errors that are instrumented or normalized |

> Enabling export is a **config/IaC** action, not a code change: the same binary runs no-op where `OBS_*_EXPORTER` is empty and pushes OTLP where it is `otlp`.

---

## 6. Glossary

| Term | Meaning |
| --- | --- |
| **signal** | One of the three telemetry kinds: traces, metrics, logs. Each has its own provider and `OBS_*_EXPORTER` toggle. |
| **OTLP** | OpenTelemetry Protocol. The only export transport here (`http/protobuf` default, or `grpc`). |
| **exporter / `isActiveExporter`** | The per-signal toggle. Active when the `OBS_*_EXPORTER` value is non-empty and not `none` (case-insensitive); an active value other than `otlp` stops startup. |
| **no-op fallback** | A resource-only provider used when a signal is disabled: no exporter, no batch processor / periodic reader, no goroutine. |
| **resource** | The shared OTel identity (`service.name` / `deployment.environment` / `service.version` / `service.revision` / `service.build_date`) built by `NewResource` from app config + `system.BuildInfo`. |
| **`TracerFactory` / `LayerTracer`** | Factory yielding a per-layer tracer; the layer tracer produces spans named `layer.package.function`. It writes no log lines. |
| **`RunWithSpan`** | Helper that runs an arbitrary function inside a span, layer-agnostic. It writes no log lines. |
| **propagator** | The W3C `TraceContext` + `Baggage` composite that carries trace context across service / worker boundaries. |
| **otelzap core** | The `NewLogCore` bridge that exports `zap` logs over OTLP. `nil` when `LogsEnabled()` is false. |
| **`ProviderShutdowner`** | An otel-agnostic shutdown handle so the DI hook can register `Shutdown` without `observability` depending on `di/lifecycle`. |
| **meter instrument** | An OTel counter / histogram / gauge owned by a subsystem struct (`OutboxMetrics` etc.), exported over OTLP. |
| **RED** | Requests / Errors / Duration — the metric shape used for the HTTP client and worker engine. |
| **info gauge** | A Prometheus gauge whose value is always `1`, carrying identity in labels (`app_build_info`). |
| **`PeriodicReader` / `BatchProcessor`** | The metric / span background exporters. Only constructed when the signal is enabled. |
| **runtime metrics** | Go GC / memory / goroutine metrics started via `runtime.Start`, only when `MetricsEnabled()`. |
| **`otelpgx`** | The pgx instrumentation (DB spans + metrics) wired with explicit providers and connection details suppressed. |
| **`/metrics`** | The `promhttp` scrape endpoint (default registry) exposing the Prometheus collectors, independent of the OTLP toggles. |
