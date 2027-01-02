# Ready Handler (`internal/controller/handler/ready`)

## Role

`ready` exposes the readiness-probe endpoint **`GET /ready`**.

A readiness probe answers "can this instance serve traffic right now?". Unlike
the liveness probes ([`health`](../health) / [`healthz`](../healthz)), which
return a static `{ "status": "ok" }` without touching any dependency, `ready`
actually verifies the critical downstream dependency — the database — before
reporting ready.

For load balancer routing and restart decisions, use `/health` or `/healthz`, which do not
look at the database. Use `/ready` to confirm a startup or a deployment, and for monitoring.
Every instance shares the database, so routing on `/ready` can take all of them out while the
database fails over.

## What it checks

`GetReady` delegates to the `healthcheck` usecase's `CheckHealth` — see
[`internal/usecase/healthcheck/README.md`](../../../usecase/healthcheck/README.md)
for what it probes.

If the database query fails, `CheckHealth` returns an error and the handler
propagates it, so the response is never `200`. The status comes from the shared
[apperror](../../../apperror/README.md) mapping, for example `503` for a failure
classified as `apperror.ErrUnavailable`, such as a refused connection or an expired
deadline, and `500` for one with no classification of its own. When the database
answers, the usecase reports `ok` or `degraded`.

## Standard handler pattern

This is a permanent handler that follows the standard pattern documented in the
[parent handler guide](../README.md): a `server` struct built by `BindHandler`
through `gen.NewStrictHandler` / `gen.RegisterHandlers`, with the
observability middleware running the operation in a span. The handler makes a single
usecase call.

```go
func BindHandler(
    e *echo.Echo,
    tf observability.TracerFactory,
    healthUsecase healthcheckuc.Usecase,
)
```

- `healthUsecase healthcheckuc.Usecase` performs the actual readiness check.
- `tf observability.TracerFactory` yields the controller-layer `LayerTracer` for
  the observability middleware.

The `ctx` the handler passes to the usecase already carries that span.

`BindHandler` is wired in the controller DI module
([`internal/di/module/controller.go`](../../../di/module/controller.go)) with
`fx.Invoke(ready.BindHandler)`.

## Response

`GetReady` returns `gen.ReadyResponse` (`GetReady200JSONResponse`):

| Field | Source |
| --- | --- |
| `Status` | usecase status (`ok` / `degraded`) |
| `ApplicationTime` | `clock.Now()` at check time |
| `DbLatencyMs` | Time the DB health check took, including the wait for a connection (ms) |
| `DbRespondedAt` | time the DB responded to this check |
| `Dependencies` | one entry per degradable dependency the usecase probed; omitted entirely when none is wired |

A dependency that fails its probe makes `Status` `degraded` while the response stays
`200`: the instance can still serve ordinary HTTP, and an error would fail the startup or
deployment check of an instance that works. Only the database failing produces an error,
which the shared `apperror` mapping turns into an error status.

`Status` is the `ReadyResponseStatus` enum; its members (`ok`, `degraded`) mirror the
usecase's status constants.
