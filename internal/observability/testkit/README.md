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
  A negative value is shown as `<invalid>` instead. `HistogramSum(t, name)` returns the sum before it
  is hidden, to check it against a time range measured by the test. Use `InstallGlobal(t)` for
  instrumentation that reads the global `MeterProvider`; call it after `PreserveGlobalProviders` or
  the `InstallGlobal` of `SpanRecorder`, which would otherwise remove it.
- `NewSpanRecorder(t) *SpanRecorder` - pass `TracerProvider()` to the instrumentation, then read
  `Render()`. Every span appears in start order with its kind, status, scope, attributes, events and
  links. IDs are replaced by names that show the relation: `T1` is the first trace, and `1.2` is the
  second child of span `1`. A parent that was not recorded is shown as `outside` with its original
  SpanID, and a span that has not ended as `unfinished`. `Relabel(text)` applies the same names to
  other output, such as a log or a `traceparent` header, to check that it points at the right span; a
  SpanID that two traces share is left as it is. Use `StartSpan(ctx, name)` to
  create a parent from a package that cannot import OTel, and `InstallGlobal(t, propagator)` for
  instrumentation that reads the globals; the limits of `PreserveGlobalProviders` below apply to it.
- `NewLogRecorder(t) *LogRecorder` - pass `LoggerProvider()` to the log core, then read `Render()`.
  The standard correlation fields (`trace_id` / `span_id` / `flags`) are on their own line, so they
  cannot be confused with attributes of the same name.
- `NewOTLPReceiver(t) *OTLPReceiver` - an OTLP/HTTP endpoint in the test process. `Paths()` returns
  which signal paths were reached, and `PathsContaining(part)` only those whose payload contains
  `part`. It does not decode the payload.

## Helpers

- `SpanStateOf(ctx) SpanState` - whether the span in `ctx` is valid and whether it is recording, for
  packages that cannot import OTel. `SpanIDsOf(ctx)` returns its trace ID and span ID, and
  `ParentSpanIDOf(ctx)` the span ID of the parent recorded on it.
- `BaggageOf(ctx) string` - the baggage in `ctx`, in the form of the W3C header.
- `WithUnsampledSpan(ctx)` - a context with a valid remote span that is not sampled, to check what is
  emitted when the parent decided not to record.
- `PreserveGlobalProviders(t)` - restores the global providers and propagator when the test ends. A
  tracer or meter taken from the OTel defaults beforehand stays a no-op for the rest of the process:
  it does not switch to a provider registered later. The globals are shared by the whole process, so
  a test that uses it must not run in parallel with another test that reads or replaces them.

## Expected files

Keep the expected text in `testdata/*.golden` next to the test and embed it with `go:embed`. Write the
module name as `<module>` and expand it with `ExpandModule(golden)` before comparing: the tool that
renames the module in a new project does not touch `.golden` files. There is deliberately no switch
that rewrites the files from the current output: a difference is something to read, and an automatic
update would accept it unread.
