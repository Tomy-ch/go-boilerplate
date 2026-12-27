# worker

Starts a named pull-ack worker as a resident process and runs it until a termination signal arrives.

## Command

```text
worker <worker-name>
```

## Flags

Specify exactly one worker name. The command rejects extra positional arguments and unsupported flags before startup.

## Usage

```bash
# Start a worker by name
./server worker myworker
```

## Notes

- Unlike `job`, the worker is a resident process: it keeps running and waits on the engine's completion channel rather than exiting after one execution.
- On SIGINT / SIGTERM the engine is drained and stopped gracefully; the engine result, including a `Fatal` that occurs while draining, is awaited until the shutdown grace ends. Once the grace is found to have ended, the result is checked one last time: if one is available it is used; otherwise the process stops waiting and exits with code 1.
- The engine may also self-stop (e.g. `Fatal` or unknown worker), in which case the process exits with that result.
- Graceful stop is bounded by the shutdown grace (`APP_SHUTDOWN_TIMEOUT`, the single stop-timeout axis), measured from the moment shutdown begins and shared by the stop itself and the wait for the engine result; the stop context drops cancellation but keeps trace/baggage. Startup validation enforces `0 < WORKER_DRAIN_TIMEOUT < APP_SHUTDOWN_TIMEOUT`.
- The same grace covers startup. A signal during startup does not cut it short: if the signal is observed by the time the start hook is about to start the engine, the hook gives up, everything already started is rolled back without receiving, and the process exits with code 0 when the rollback finishes within the grace without a failure. A signal observed after that drains the engine as usual. The command watches for signals once the configuration is loaded; one that arrives between then and the beginning of startup ends the process with code 1 without starting the application.
- After a failed start, the rollback runs to the end even if a signal arrives. It is bounded by the grace, measured from the failure or from an earlier signal. If the grace runs out, the returned error contains `context.DeadlineExceeded` as well as the start failure, and the remaining `OnStop` hooks may not run. The stop function does nothing when startup did not complete.
- The package can expose a health listener (`/healthz` liveness, `/readyz` readiness) on a dedicated mux, separate from the metrics/pprof server. Its start function returns once the address is bound, or returns the error; in the latter case the worker fails at startup and does not start receiving.
