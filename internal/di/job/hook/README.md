# job hook

`internal/di/job/hook` is a module that registers **lifecycle hooks** to automatically execute CLI-specified jobs at application startup.

## Role

`RegisterJobHooks` wires the job into a `lifecycle.SupervisedRunner` (the shared primitive also used by the worker / outbox-relay hooks), which registers both a Start and a Stop hook with `lifecycle.Registrar`:

```mermaid
flowchart TB
    Start["Start hook"]
    Requested{"StopGrace.StopRequested()?"}
    GiveUp["return the reason; the job does not start"]
    Snapshot["state.Snapshot()"]
    Check{"done == nil?"}
    NoJob["log → Shutdown"]
    RunJob["runner.Run() in a goroutine"]
    Done["done <- err → Shutdown"]

    Start --> Requested
    Requested -- yes --> GiveUp
    Requested -- no --> Snapshot --> Check
    Check -- yes --> NoJob
    Check -- no --> RunJob --> Done
```

1. Asks `grace.StopRequested()`; if a stop has been requested, returns that reason without starting the job, and Fx rolls back
2. Calls `state.Snapshot()` to get job name, args, and done channel
3. If `done == nil`: logs and triggers `sd.Shutdown()`
4. Otherwise: executes `runner.Run(jobCtx, name, args)` in a goroutine, sends result to `done`, then calls `sd.Shutdown()`

`jobCtx` is the run context supplied by `SupervisedRunner`: derived from `context.Background()` (so it is not affected by the start context being cancelled after `OnStart`) and **cancelled on `OnStop`**. This is what makes `--timeout` and signals work: when the CLI exceeds the timeout or receives SIGINT / SIGTERM and calls `app.Stop`, `OnStop` cancels `jobCtx` and waits within the grace; a job that observes the context (e.g. a long DB query) stops. See `lifecycle/README.md` (SupervisedRunner).

## Usage Flow

Set `State` before application startup from the CLI:

```go
done := make(chan error, 1)
state.Set("user-count", []string{"--active-only"}, done)
// Application starts → Start hook executes the job
err := <-done
```

## Notes

- `state.Set(name, args, done)` must be called before application startup
- Job execution starts asynchronously in a separate goroutine
- `StopGrace` is the part of the process-wide stop grace this hook uses; `internal/cli/stopgrace` implements it. The question is asked once, so a stop requested after it is handled as a stop of the running job
- The `done` channel is closed by the hook side (callers should not close it)
- `shutdowner.Shutdown()` only notifies Fx; the CLI calls `app.Stop` once it receives the result or stops waiting
