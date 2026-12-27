# job

Runs a registered job by name via the CLI. The job executes synchronously and blocks until completion, `--timeout`, or SIGINT / SIGTERM.

## Command

```text
job <job-name> [args...] [flags]
```

## Flags

|Flag|Default|Description|
|---|---|---|
|`--timeout`|*(none / unlimited)*|Maximum execution duration (e.g. `30s`, `5m`)|

## Usage

```bash
# Run a job with a timeout
./server job user-count --timeout 30s

# Run a job without timeout
./server job idempotency-gc
```

## Notes

- The job name must correspond to a job registered in the DI layer (`di.RunJob()`).
- The job is cancelled when it exceeds `--timeout`, or on SIGINT / SIGTERM whether or not `--timeout` is set. Either way the command exits with code 1. A signal that arrives while the DI graph is being built or started may skip cleanup.
- Cleanup (`stop`) is called once the job finishes or the wait ends on a timeout or signal; in the latter case it cancels the job and waits for it to return. It is bounded by the shutdown grace (`APP_SHUTDOWN_TIMEOUT`, the single stop-timeout axis, also set as `fx.StopTimeout`), and its failure (e.g. OTel flush / DB pool close) is **joined** (`xerrors.Join`) with the job result and surfaced to the caller, so a clean job with a failed teardown still produces a non-zero exit code.
- Cobra handles the shared `--timeout` flag and passes job-specific arguments such as `--batch-size=100` in `job outbox-gc --batch-size=100` to the selected job for validation. After `--`, shared flags are also passed to the job.
