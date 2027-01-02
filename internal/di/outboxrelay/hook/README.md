# outbox relay hook

`internal/di/outboxrelay/hook` is a module that registers **lifecycle hooks** to drive the outbox relay engine's poll loop across application start/stop. It is used only by the relay-dedicated process (`cmd outbox-relay`).

## Role

`RegisterRelayHooks` registers a Start hook and a Stop hook with `lifecycle.Registrar`:

```mermaid
flowchart TB
    Start["OnStart hook"]
    Requested{"StopGrace.StopRequested()?"}
    GiveUp["return the reason; the engine does not start"]
    Run["engine.Run() in a goroutine"]
    Stop["OnStop hook"]
    Cancel["cancel()"]
    Wait["await engineDone / stopCtx"]

    Start --> Requested
    Requested -- yes --> GiveUp
    Requested -- no --> Run
    Stop --> Cancel --> Wait
```

1. On Start: if a stop has been requested, returns that reason without starting the engine, and Fx rolls back. Otherwise launches `engine.Run(engineCtx)` (the poll loop) in a detached goroutine and returns immediately (Start does not block)
2. On Stop: cancels `engineCtx` and waits for the loop to finish within `stopCtx`

## Usage Flow

1. The relay-dedicated process (`cmd outbox-relay`) starts with `OutboxRelayModule`
2. The Start hook launches the poll loop in a detached goroutine
3. On shutdown, the Stop hook cancels the engine context and awaits loop termination within `stopCtx`

## Notes

- The Start/Stop plumbing (detached goroutine, cancel-on-stop, grace-bounded drain) is delegated to `lifecycle.SupervisedRunner`
- `StopGrace` is the part of the process-wide stop grace this hook uses; `internal/cli/stopgrace` implements it. The question is asked once, so a stop requested after it is handled as a stop of the running relay
- The return value of `engine.Run` is intentionally ignored; the loop owns its own retry / backoff
- This hook is wired by `OutboxRelayModule` in `internal/di/module/outboxrelay.go`
