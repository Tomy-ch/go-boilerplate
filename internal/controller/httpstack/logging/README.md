# logging

HTTP request/response structured logging middleware with trace context.

Skips ops endpoints (`/health`, `/metrics`, etc.).

## Role

Per-request access logging is a cross-cutting concern that every endpoint shares, so embedding it in handlers would scatter and duplicate it. Isolating it as a middleware produces one consistent structured log line per request — correlated with the trace context — while letting handlers stay focused on business logic. High-volume ops endpoints are skipped to keep the logs signal-rich.

## Notes

- `request handled` is emitted at most once per request, at the same point `redmetrics` records (`server.RecordOnCompletion`), so for requests that reach both middlewares the two counts agree. A request that OpenAPI validation or authentication rejects reaches only `redmetrics`: it is measured, but nothing is logged here. A response written in several pieces produces one line, and so does a body-less response whose header was sent before the handler returned. It is not emitted in the cases listed as the known limitation of [`redmetrics`](../redmetrics/README.md), for a stream committed as SSE, or when the Echo response cannot be unwrapped from the writer.
- An error returned after the response was sent does not change the logged status. The error itself is logged by `errorhandler`, for the status codes configured as targets.
