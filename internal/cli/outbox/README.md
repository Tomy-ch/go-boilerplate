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
- On shutdown, the stop context timeout (`APP_SHUTDOWN_TIMEOUT`) is measured from the moment shutdown begins, so it is not consumed by running time.
- `replay` moves `dead` rows back to `pending` so they become eligible for re-publishing.
- `--message-id` must be a valid UUID; when the flag is repeated, only the last value is used and checked. An invalid value returns a parse error before any replay runs.
- `replay` rejects an empty `--message-id` and any positional argument before any replay runs. Only omitting the flag selects all `dead` rows, so an unset shell variable (`--message-id=$ID`) cannot widen the target.
- `replay` prints the number of rows it returned to `pending`.
- CI boots this entrypoint on every pull request that touches application code (`.github/workflows/outbox-relay-boot-check.yaml`, [ADR-0091](../../../docs/adr/0091-ci-real-graph-boot-check.md)). It starts the relay on the `realtime` and `http` channels separately and requires, for each, both `Application started` and `Application stopped` from the fx event logger, so a graph that assembles but cannot drain fails the check.
