# outbox-relay

Starts the outbox relay process and provides a `replay` subcommand for recovering dead rows.

## Role

This command implements the delivery side of the transactional outbox pattern — see [`docs/design/outbox.md`](../../../docs/design/outbox.md) for the pattern itself. The long-running relay polls the outbox and publishes pending rows, while `replay` is the operational recovery path that returns rows whose delivery failed permanently (`dead`) back to `pending`. It is a separate, resident entry point so the publishing loop has its own process lifecycle, and its decision logic stays a unit-testable core apart from the thin command wiring.

## Command

```text
outbox-relay --channel=<channel>
outbox-relay replay [flags]
```

## Flags

`outbox-relay`:

|Flag|Default|Description|
|---|---|---|
|`--channel`|*(required)*|The delivery channel this process serves (`http` / `realtime`). One process drains exactly one channel, and there is no default: a relay started for the wrong channel leaves the intended one with no consumer, and an unattended channel records no lag either, so the stall would be invisible rather than merely slow|

`outbox-relay replay` (channel-independent — a dead row keeps its own channel):

|Flag|Default|Description|
|---|---|---|
|`--message-id`|*(none / all dead rows)*|Target a single `message_id`; when omitted, all `dead` rows are replayed|

## Usage

```bash
# Start the relay for one delivery channel (runs until SIGINT / SIGTERM)
./server outbox-relay --channel=http

# Replay every dead outbox row back to pending
./server outbox-relay replay

# Replay only the row for a specific message_id
./server outbox-relay replay --message-id 1b4e28ba-2fa1-11d2-883f-0016d3cca427
```

## Notes

- `outbox-relay` polls the outbox table periodically, publishes unsent messages, and stays resident until a termination signal arrives.
- The stop grace (`APP_SHUTDOWN_TIMEOUT`) is measured from the moment a stop is observed, so it is not consumed by running time. The rest of startup, the rollback and the shutdown share it. If a signal is observed during startup, before the delivery loop begins, the loop is not started and what has already started is stopped; the command exits with code 0 if that cleanup succeeds within the grace, and with code 1 otherwise. A signal observed while the DI graph is being built exits with code 1 without starting anything.
- `replay` stops its app within the same grace on SIGINT / SIGTERM. Before the update begins, it changes nothing and exits with code 1. During the update, it tries to cancel the update and exits with code 1. The update is all-or-nothing, but the cancellation can race with the commit; when the outcome cannot be confirmed, the error says so. Check the target before running it again: a new run selects the rows that are `dead` at that time. Once the update has succeeded, the command reports the row count and exits with code 0, or with code 1 and the count in the error if the cleanup fails.
- `replay` moves `dead` rows back to `pending` so they become eligible for re-publishing.
- `--message-id` must be a valid UUID; when the flag is repeated, only the last value is used and checked. An invalid value returns a parse error before any replay runs.
- `replay` rejects an empty `--message-id` and any positional argument before any replay runs. Only omitting the flag selects all `dead` rows, so an unset shell variable (`--message-id=$ID`) cannot widen the target.
- `replay` prints the number of rows it returned to `pending`.
- CI boots this entrypoint on every pull request that touches application code (`.github/workflows/entrypoint-boot-check.yaml`, [ADR-0095](../../../docs/adr/0095-ci-real-graph-boot-check.md)). It starts the relay on the `realtime` and `http` channels separately and requires, for each, both `Application started` and `Application stopped` from the fx event logger, so a graph that assembles but cannot drain fails the check.
