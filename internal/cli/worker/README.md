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
- On SIGINT / SIGTERM the engine is drained and stopped gracefully; the engine result, including a `Fatal` that occurs while draining, is awaited until the shutdown grace ends. If no result has arrived by then, the process stops waiting and exits with code 1.
- The engine may also self-stop (e.g. `Fatal` or unknown worker), in which case the process exits with that result.
- Graceful stop is bounded by the shutdown grace (`APP_SHUTDOWN_TIMEOUT`, the single stop-timeout axis), measured from the moment shutdown begins and shared by the stop itself and the wait for the engine result; the stop context drops cancellation but keeps trace/baggage. The same grace is set as `fx.StopTimeout` so fx's 15s default does not cut the drain short, and startup validation enforces `0 < WORKER_DRAIN_TIMEOUT < APP_SHUTDOWN_TIMEOUT`.
- The package can expose a health listener (`/healthz` liveness, `/readyz` readiness) on a dedicated mux, separate from the metrics/pprof server.
