# serve

Starts the HTTP server and begins accepting requests.

## Command

```text
serve
```

## Flags

|Flag|Default|Description|
|---|---|---|
|*(none)*|||

## Usage

```bash
./server serve
```

## Notes

- Default listening port is `:8080`. Change it via configuration as needed.
- Ensure database connection settings are correctly configured before starting.
- Enable appropriate middleware (logging, security, etc.) for production deployments.
- In non-production mode only, an auxiliary HTTP server that serves only the pprof routes under `/debug/pprof/` (on its own mux, not the default mux) is started on the address from `MetricsConfig` (`METRICS_HOST` / `METRICS_PORT`). In production mode it is not started.
- On SIGINT / SIGTERM the server shuts down gracefully. The process has one stop grace (`APP_SHUTDOWN_TIMEOUT`). It starts when the signal is observed or the serve start hook fails, whichever comes first, and never restarts, so running time does not consume it.
- A signal during startup does not abort it. If the signal is observed by the time the start hook is about to open HTTP, the participants finish starting and are then rolled back without opening HTTP; when the rollback has no failure, the process ends normally. A signal observed after that stops the server as usual. The rest of startup, the rollback and the shutdown share the grace; if it runs out before startup returns, the process ends with an error. A signal that arrives before startup begins ends the process without starting the application.
- After a failed start, the rollback (started participants, then the remaining fx `OnStop` hooks) runs within the same grace. If it runs out, the returned error contains `context.DeadlineExceeded` and the failures reported until then. In that case, failures of other fx hooks appear only in the log.
- The auxiliary metrics server (when present) is stopped before the application itself, or after the rollback when startup did not complete. It closes in-flight requests instead of waiting for them, so a long profile does not consume the application's grace.
