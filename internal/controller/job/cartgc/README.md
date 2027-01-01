# Cart GC Job Guide (`internal/controller/job/cartgc`)

## Role in Onion Architecture

- A **one-shot GC entry point** (Controller layer / CLI driving adapter): another entry point into the Usecase layer, not a new architectural layer.
- It is the **reclamation half** of the cart's expiry. The request path treats an expired cart as absent but leaves its row in place; this job deletes those rows, items included, so abandoned carts do not accumulate.
- An external scheduler (k8s CronJob / cron) runs it as a **cron, not a daemon** — a single `cmd job cart-gc` invocation sweeps and exits.
- The job owns only **args parsing, span start/end, and result logging**; the sweep itself is fully delegated to `cart.Usecase`. It never touches repositories directly.
- Part of the sample Cart API: this package is removed by `make setup-remove-sample-api`.

## Public API

- `New(logging logging.Logger, tf observability.TracerFactory, usecase cart.Usecase) job.Job` — the DI constructor. Obtains the Controller-layer tracer via `tf.Controller()`. Registered in `internal/di/module/job.go` under `group:"jobs"`.
- Implements the `job.Job` interface (`internal/usecase/boundary/job`):
  - `Name() string` — returns the job key `"cart-gc"`.
  - `Execute(ctx context.Context, args []string) error` — parses args, delegates to the usecase, logs the result.

## Dependencies

| Dependency | Purpose |
| --- | --- |
| `cart.Usecase` | `PurgeExpired(ctx, batchSize) (int, error)` — deletes expired carts in batches of `batchSize` and returns the total deleted count |
| `logging.Logger` | structured result log |
| `observability.TracerFactory` | Controller-layer tracer via `tf.Controller()` |

## Execution semantics (`Execute`)

1. Start a controller span (`tracer.Start`) and `defer` its end.
2. Parse args into a batch size, then call `usecase.PurgeExpired(ctx, batchSize)`.
3. On success, log at **Info** with the deleted count under `logging.JobResultKey`.
4. On failure, log the deleted count at **Warn** before propagating (see [job/README.md § GC / batch jobs](../README.md) for why). The error itself is then returned as-is (propagated to the Runner / CLI, which decides the exit code — the job never calls `os.Exit()`).

## Args

Only `--batch-size=N` is accepted:

| Input | Result |
| --- | --- |
| (none) | batch size `0` → the usecase applies its own default |
| `--batch-size=N` (positive int32) | sweep in batches of `N` |
| unknown flag | error (nothing is swept) |
| `--batch-size` given more than once | error |
| `N <= 0` / non-numeric / negative | error |

## Notes

- Idempotent by design: re-running only deletes carts that are already expired, so retries are safe. There is no exclusive locking — concurrency is the scheduler's concern ([ADR-0116 (scheduled-job-concurrency-delegated)](../../../../docs/adr/0116-scheduled-job-concurrency-delegated.md)).
- **A cart that is being updated is waited for, and is kept if the update moves its expiry to or past the time the run started from.** Such a cart leaves its batch short, so the run can end with expired carts remaining; the next run reclaims them.
- A batch that exceeds the lock timeout, or that is chosen as a deadlock victim, fails the run without a retry. That batch is rolled back, and its carts stay eligible for the next run.
- When the connection is lost or the run is canceled before a batch's response arrives, that batch may have been deleted without being included in the reported count.
- The sweep procedure is specified in [docs/spec/usecase/cart.md](../../../../docs/spec/usecase/cart.md) (`PurgeExpired`).
