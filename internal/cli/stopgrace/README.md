# stopgrace

One stop grace per process, shared by the rest of startup, the rollback after a failed start, and the shutdown. `serve`, `worker`, `outbox-relay` (including `replay`) and `job` use it; it is not a command.

## Role

- `New(timeout)` returns a grace that has not started. The first `Begin` or `Fail` fixes the deadline, and nothing extends it afterwards.
- `Start(ctx, start)` runs `start` with a context that is detached from the signal and ends only at the deadline or when `Start` returns, so a signal does not cut a startup or a rollback short.
- `StopRequested` lets a start hook ask, just before it begins to accept work, whether it should give up and roll back instead. It also checks the context given to `Start` directly, so a signal that has already arrived is not missed.

## Result of `Start`

|Situation|`started`|error|
|---|---|---|
|`ctx` had already ended|`false`|the reason `ctx` ended; `start` is not called|
|`start` succeeded|`true`|`nil`|
|`start` returned only the `StopRequested` reason, nothing was recorded and the deadline was not reached|`false`|`nil`|
|`start` failed|`false`|its error joined with the failures recorded by `Fail`, and with `context.DeadlineExceeded` if the deadline was reached|

## Notes

- Call `Fail` before the rollback begins. Without it the grace does not start on a failed start, and the rollback has no deadline until a signal arrives.
- When `started` is `false`, do not stop the application: the rollback belongs to `start`, and after the deadline it may still be running.
