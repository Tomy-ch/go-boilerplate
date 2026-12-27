# logging

HTTP request/response structured logging middleware with trace context.

Skips ops endpoints (`/health`, `/metrics`, etc.).

## Role

Per-request access logging is a cross-cutting concern that every endpoint shares, so embedding it in handlers would scatter and duplicate it. Isolating it as a middleware produces one consistent structured log line per request — correlated with the trace context — while letting handlers stay focused on business logic. High-volume ops endpoints are skipped to keep the logs signal-rich.

## Notes

- `request handled` is emitted at most once per request, at the same point `redmetrics` records (`server.RecordOnCompletion`), so the two counts agree. A response written in several pieces produces one line, and so does a body-less response whose header was sent before the handler returned. The cases that produce none are the known limitations of [`redmetrics`](../redmetrics/README.md). A stream committed as SSE produces none.
- An error returned after the response was sent does not change the logged status. The error itself is logged by `errorhandler`, for the status codes configured as targets.
