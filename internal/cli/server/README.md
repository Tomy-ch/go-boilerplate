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
- In non-production mode only, an auxiliary metrics/pprof HTTP server (`net/http/pprof` on the default mux) is started on the address from `MetricsConfig` (`METRICS_HOST` / `METRICS_PORT`). In production mode it is not started.
- On SIGINT / SIGTERM the server shuts down gracefully. The process has one stop grace (`APP_SHUTDOWN_TIMEOUT`). It starts when the signal is observed or the serve start hook fails, whichever comes first, and never restarts, so running time does not consume it.
- A signal during startup does not abort it: startup finishes first, then the server stops. The rest of startup and the shutdown share the grace; if it runs out before startup finishes, the process ends with an error instead of completing the startup and the shutdown. A signal that arrives before startup begins ends the process without starting the application.
- After a failed start, the rollback (started participants, then the remaining fx `OnStop` hooks) runs within the same grace. If it runs out, the returned error contains `context.DeadlineExceeded` and the failures reported until then. In that case, failures of other fx hooks appear only in the log.
- The auxiliary metrics server (when present) is stopped before the application itself. It closes in-flight requests instead of waiting for them, so a long profile does not consume the application's grace.
