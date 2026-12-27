# observability/provider

The OpenTelemetry **resource and the three providers** (tracer / meter / logger) of this application,
the OTLP destination they export to, and the handle that shuts them down.

It imports the parent package `observability` only for the propagator, and the parent does not
import it. The providers are registered in the DI layer. The environment variables and what stops
startup are in the parent README, under
[Configuration boundary](../README.md#configuration-boundary-typed-config-vendor-neutral-otlp).

## Structure

|File|Role|
|---|---|
|`provider.go`|`NewResource`, `NewTracerProvider`, `NewMeterProvider`, and `ProvideTracerProvider` / `ProvideMeterProvider`, which expose the concrete providers as the `trace.TracerProvider` / `metric.MeterProvider` interfaces|
|`log_provider.go`|`NewLoggerProvider` and `NewLogCore`|
|`otlp_endpoint.go`|Checks the settings of the enabled signals and resolves the destination of each|
|`shutdown.go`|`ProviderShutdowner` (otel-agnostic shutdown handle) and `NewProviderShutdowner`, consumed by the DI shutdown hook|

The branches of this package that are exempt from unit coverage are listed in the parent README, under
[Test coverage exception](../README.md#test-coverage-exception-extraordinary-measure).

## NewTracerProvider

Initializes the OpenTelemetry tracer provider.

```go
func NewTracerProvider(obsCfg *config.ObservabilityConfig, epCfg *config.EndpointConfig, res *resource.Resource) (*sdktrace.TracerProvider, error)
```

Characteristics

- Creates OpenTelemetry TracerProvider with the given resource
- Registers it with `otel.SetTracerProvider`
- Registers the W3C `TraceContext` + `Baggage` propagator via `otel.SetTextMapPropagator`
  (required for cross-service trace continuity)
- Builds the OTLP `SpanExporter` (batch processor) only when `TracesEnabled()`; otherwise nothing is exported and no goroutine runs, while spans still carry valid IDs
- Uses the SDK default sampler (`ParentBased(AlwaysSample)`); sampling is not currently env-configurable
- Lifecycle-agnostic: returns the concrete `*sdktrace.TracerProvider` (which exposes `Shutdown`)
  so the DI layer (`hook.RegisterObservabilityShutdownHooks`) owns the shutdown registration.
  This keeps this package free of any `di/lifecycle` dependency.

Used during application DI initialization.

## NewResource / NewMeterProvider

```go
func NewResource(appCfg *config.ApplicationConfig, bi system.BuildInfo) (*resource.Resource, error)
func NewMeterProvider(obsCfg *config.ObservabilityConfig, epCfg *config.EndpointConfig, res *resource.Resource) (*sdkmetric.MeterProvider, error)
```

- `NewResource` builds the shared OTel resource carrying `service.name` /
  `deployment.environment` / `service.version` / `service.revision` / `service.build_date`
  from app config + build info.
- `NewMeterProvider` mirrors `NewTracerProvider`: it always registers the meter provider
  via `otel.SetMeterProvider`. Only when `MetricsEnabled()` does it build the periodic
  `MetricReader` and start the Go **runtime metrics** instrumentation (the no-op fallback skips
  both). It is likewise lifecycle-agnostic — it returns the concrete `*sdkmetric.MeterProvider`
  and the DI hook registers its `Shutdown`. The shutdown hook takes `ProviderShutdowner`,
  which is built from the three concrete providers, so registering the hook forces them to be built.

## NewLoggerProvider / NewLogCore (OTLP logs)

```go
func NewLoggerProvider(obsCfg *config.ObservabilityConfig, epCfg *config.EndpointConfig, res *resource.Resource) (*sdklog.LoggerProvider, error)
func NewLogCore(obsCfg *config.ObservabilityConfig, appCfg *config.ApplicationConfig, lp *sdklog.LoggerProvider) logging.LogCore
```

- `NewLoggerProvider` builds an OTLP log exporter (batch processor) only when `LogsEnabled()`;
  otherwise it returns a resource-only provider with no processor (no goroutine).
- `NewLogCore` returns an `otelzap` core that bridges the application's `zap` logs to the
  LoggerProvider so they are exported over OTLP. When `LogsEnabled()` is false it returns
  `nil`, and `zap` keeps writing to stdout only. This is the third signal alongside traces
  and metrics — application code does not change; only the exporter toggle does.
