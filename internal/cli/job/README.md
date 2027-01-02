# job

Runs a registered job by name via the CLI. The job executes synchronously and blocks until completion, `--timeout`, or SIGINT / SIGTERM.

## Command

```text
job <job-name> [args...] [flags]
```

## Flags

|Flag|Default|Description|
|---|---|---|
|`--timeout`|*(none / unlimited)*|Maximum wait for the job, counted after startup completes (e.g. `30s`, `5m`). `0` or less means no limit|

## Usage

```bash
# Run a job with a timeout
./server job user-count --timeout 30s

# Run a job without timeout
./server job idempotency-gc
```

## Notes

- The job name must correspond to a job registered in the DI layer (`di.RunJob()`).
- The job is cancelled when it exceeds `--timeout`, or on SIGINT / SIGTERM whether or not `--timeout` is set. Either way the command exits with code 1, unless the job's own result is ready at the same moment and is picked instead. A signal observed during startup, before the job begins, does not start the job: what has already started is stopped within the shutdown grace, and the command exits with code 1. A signal observed while the DI graph is being built also exits with code 1, without starting anything.
- Cleanup (`stop`) is called once the job finishes or the wait ends on a timeout or signal; in the latter case it cancels the job's context and waits, within the grace, for the job to return. It is bounded by the shutdown grace (`APP_SHUTDOWN_TIMEOUT`, the single stop-timeout axis, also set as `fx.StopTimeout`), and its failure (e.g. OTel flush / DB pool close) is **joined** (`xerrors.Join`) with the job result (or the reason the wait ended) and surfaced to the caller, so a clean job with a failed teardown still produces a non-zero exit code.
- Cobra handles the shared `--timeout` flag and passes job-specific arguments such as `--batch-size=100` in `job outbox-gc --batch-size=100` to the selected job for validation. After `--`, shared flags are also passed to the job.
