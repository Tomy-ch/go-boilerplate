# worker hook

`internal/di/worker/hook` is a module that registers **lifecycle hooks** to run the CLI-selected worker engine (and its health listener) across application start/stop.

## Role

`RegisterWorkerHooks` registers a Start hook and a Stop hook with `lifecycle.Registrar`:

```mermaid
flowchart TB
    Start["OnStart hook"]
    Health["startHealth()"]
    Bound{"address bound?"}
    Fail["OnStart fails → engine not started"]
    Snapshot["state.Snapshot()"]
    Check{"done == nil?"}
    NoWorker["log → engine not started"]
    RunWorker["engine.Run() in a goroutine"]
    Done["done <- err"]
    Stop["OnStop hook"]
    Cancel["cancel() → await drain"]
    StopHealth["stopHealth()"]

    Start --> Health --> Bound
    Bound -- no --> Fail
    Bound -- yes --> Snapshot --> Check
    Check -- yes --> NoWorker
    Check -- no --> RunWorker --> Done
    Stop --> Cancel --> StopHealth
```

1. On Start: starts the health listener. If its address cannot be bound, the hook returns the error and the engine is not started. Otherwise it calls `state.Snapshot()` to get the worker name and done channel
2. If `done == nil`: logs "No worker to run" and returns without starting the engine
3. Otherwise: runs `engine.Run(engineCtx, name)` in a detached goroutine and sends the result to `done`
4. On Stop: cancels `engineCtx`, waits for the engine to drain within `stopCtx`, then stops the health listener

## Usage Flow

Set `State` before application startup from the CLI:

```go
done := make(chan error, 1)
state.Set("user-events", done)
// Application starts → Start hook runs the worker until stop
err := <-done
```

## Notes

- The Start/Stop plumbing (detached goroutine, cancel-on-stop, grace-bounded drain) is delegated to `lifecycle.SupervisedRunner`; the health listener is passed as its `OnStartAux` / `OnStopAux`
- `state.Set(name, done)` must be called before application startup
- Work unfinished past the drain deadline is not Acked and is redelivered
