# worker DI Module

## Role

This directory is the DI seam between the application's worker framework and `fx`. It collects all `worker.Worker` providers registered with the `group:"workers"` tag, builds the engine settings from `WorkerConfig`, assembles them into a `workerengine.Engine`, and wires the lifecycle hook that runs the selected worker (and its health listener) across application start/stop. Upper-layer code (`internal/controller/worker`, `cmd/`, individual worker implementations) depends on the abstractions here; this package contains all of the fx-specific glue so that the rest of the code stays framework-agnostic. It parallels `internal/di/job/` for the long-running consumer (worker) process.

## Structure

`runner.go` provides the Engine; `hook/` starts it and its health listener at startup, for the
same reason the job profile separates the two.

## Architecture

```mermaid
flowchart TB
    FxGroup["fx group:'workers'"]
    EngineIn["EngineIn (fx.In)"]
    ProvideEngine["ProvideEngine"]
    Engine["workerengine.Engine"]
    Config["WorkerConfig / TracerFactory / WorkerMetrics / Logger"]
    Hook["RegisterWorkerHooks"]
    State["worker.State"]
    Start["OnStart: health listener + engine.Run()"]
    Stop["OnStop: cancel + drain"]

    FxGroup --> EngineIn
    Config --> EngineIn
    EngineIn --> ProvideEngine --> Engine
    State --> Hook
    Engine --> Hook
    Hook --> Start --> Stop
```

## DI Registration Example

```go
fx.Supply(fx.Annotate(grace, fx.As(new(hook.StopGrace))))   // the stop grace shared with the command
fx.Provide(
    otelmetrics.NewWorkerMetrics,
    worker.ProvideEngine,
    workercontroller.NewState,
    provideQueueStatsCollector,           // queue depth / DLQ metrics collector
)
fx.Invoke(worker.ValidateShutdownGrace)   // startup guard: 0 < DrainTimeout < shutdown grace
fx.Invoke(hook.RegisterWorkerHooks)
fx.Invoke(queuemetrics.RegisterStatsCollector)
```

`WorkerModule(grace)` in `internal/di/module/worker.go` also calls each worker's registration function. That function registers the worker via `provideWorkers(...)` (the `group:"workers"` group) and, optionally, its queue-stats target via `provideQueueStatsTargets(...)` (the `group:"worker.queue_stats_targets"` group).

## Worker Execution Flow

1. CLI sets worker info via `state.Set(name, done)`
2. Application starts
3. Start hook starts the health listener and references `state.Snapshot()`
4. If `done` exists, `engine.Run()` executes the worker in a detached goroutine
5. On stop, the engine context is cancelled and drain is awaited within `stopCtx`

## Notes

- `state.Set` must be called before application startup
- Hook lifecycle details (skip on `done == nil`, detached run, drain and redelivery) are in [`hook/README.md`](hook/README.md)
- `ValidateShutdownGrace` fails app startup when `WORKER_DRAIN_TIMEOUT` is zero or negative, or `>= APP_SHUTDOWN_TIMEOUT` (drain must finish before the stop grace expires)
- The queue-stats collector reports queue depth / DLQ metrics; with no target registered it emits nothing
- To add a worker, write one registration function in its own file under `internal/di/module/`: `fx.Options` of its queue connection, `provideWorkers(...)` and, if its adapter reports depth, `provideQueueStatsTargets(...)`. Then call it on one line in `WorkerModule`. The worker must implement `usecase/boundary/worker.Worker`
