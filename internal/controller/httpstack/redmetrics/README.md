# redmetrics

HTTP RED (Rate / Errors / Duration) metrics recorder and its Echo middleware.

## Role

Operational visibility into an HTTP service is built on the RED signals — request rate, error rate, and duration — and these must be captured uniformly for every request to be trustworthy. Isolating measurement as a middleware records one consistent set of metrics per request without each handler emitting its own, while keeping the label set deliberately low-cardinality so the resulting time series stay bounded and free of secrets.

## Notes

- `Middleware(rec Recorder)` returns the Echo middleware. It records at most once per request, through `server.RecordOnCompletion`: when `next` returns if the response has been sent by then, otherwise when the error handler writes the error response. The status is therefore always the one that was sent. The duration runs until `next` returns, or, for an error that had sent nothing yet, until the error response is written.
- Known limitation: a request is not measured when nothing is written at all, or when the error handler could not write the error body and sent only the `500` header. A request answered before this middleware runs is not measured either: a CORS preflight, or a body whose declared length is over the limit.
- Ops endpoints (`/metrics`, etc.) are excluded from measurement via `ops.IsOpsPath`.
- Labels are limited to `method` / `route` / `status_code` / `status_class`; high-cardinality or sensitive values (raw path, query, user id, etc.) are never used. `method` is one of the standard HTTP methods; any other value is recorded as `other`, so a client cannot add time series by inventing methods. `route` is the Echo route pattern (e.g. `/users/:id`), falling back to `unknown` when unavailable; an unclassifiable status falls back to `unknown` as well.
- `Recorder` is the single-request recording interface. `PrometheusRecorder` implements it and also satisfies `prometheus.Collector`. `NewPrometheusRecorder()` has no side effects; `RegisterRecorder(reg, r)` registers it to a registry and ignores `AlreadyRegisteredError`.
- Metrics exposed: `http_server_requests_total` (counter) and `http_server_request_duration_seconds` (histogram, default buckets).
- `mock/` holds the mockgen-generated `Recorder` mock; do not edit it by hand.
