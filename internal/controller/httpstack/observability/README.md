# observability

OpenTelemetry tracing middleware for Echo.

## Role

Distributed tracing must wrap every request uniformly to be useful, and threading span creation through each handler would be repetitive and error-prone. Isolating the trace entry point as a middleware starts a server span for every request in one place, so downstream layers inherit propagated trace context automatically and handlers stay free of repeated instrumentation code.

## Notes

- `Middleware()` returns the OTel (`echootel`) tracing middleware; `PassthroughMiddleware()` returns a no-op middleware that simply forwards to the next handler. The DI layer selects the passthrough when tracing is disabled (`ObservabilityConfig.TracesEnabled()` is false), so the middleware slot is always filled without a conditional at the registration site.
- The middleware takes no server name. `echootel`'s `Config.ServerName` is the server's canonical host name used for the `server.address` / `server.port` attributes, not the service name (that one belongs to the OTel resource); leaving it empty resolves both from the request's `Host`.
- The status recorded on the server span and on `echootel`'s HTTP metrics is the one the client receives. `echootel` records before the error handler writes the response, and reads the status from the error, so an `apperror` would be recorded as 500. `Middleware()` therefore gives `echootel` an error that carries the status `errorhandler.StatusOf` resolves, after `timeout.ConvertError`, because the timeout middleware converts the error outside the span. The original error is returned to the outer middleware unchanged, and `error.type` and the status description still describe it. A middleware registered outside the span that changes the status of an error must be reflected here in the same way.
- If the error response cannot be written and nothing has been sent yet, the error handler falls back to 500, while the span keeps the status it was going to send. The `failed to write error response` log identifies that case.
