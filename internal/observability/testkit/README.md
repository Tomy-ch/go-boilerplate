# observability/testkit

Recorders that turn what the instrumentation emits into text, so that the output before and after a
change can be compared as a whole instead of field by field.

It imports only the OTel SDK and no package under `internal/`, so any package that emits telemetry
can use it without an import cycle.

## Recorders

- `NewMetricRecorder(t) *MetricRecorder` - pass `MeterProvider()` to the instrumentation, then read
  `Render(t, measured...)`. Every metric appears with its scope, name, kind, temporality, unit and
  description, and every data point with its full label set. Name a histogram in `measured` when its
  values come from a real clock: the count and the bucket bounds stay, the measured values are hidden.
- `NewLogRecorder(t) *LogRecorder` - pass `LoggerProvider()` to the log core, then read `Render()`.
  The standard correlation fields (`trace_id` / `span_id` / `flags`) are on their own line, so they
  cannot be confused with attributes of the same name.
- `NewOTLPReceiver(t) *OTLPReceiver` - an OTLP/HTTP endpoint in the test process. `Paths()` returns
  which signal paths were reached. It does not decode the payload.

## Helpers

- `SpanStateOf(ctx) SpanState` - whether the span in `ctx` is valid and whether it is recording, for
  packages that cannot import OTel.
- `PreserveGlobalProviders(t)` - restores the global providers and propagator when the test ends. The
  globals are shared by the whole process, so a test that uses it must not run in parallel with
  another test that reads or replaces them.

## Expected files

Keep the expected text in `testdata/*.golden` next to the test and embed it with `go:embed`. There is
deliberately no switch that rewrites the files from the current output: a difference is something to
read, and an automatic update would accept it unread.
