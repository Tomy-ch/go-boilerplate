# scripts/app

Checks and operations against a running application or its database.

## Local Environment Reset (destructive, emulator-only)

A tool here **deletes resources the checkout's own configuration names**, which is why it is separated
from the verification tools below rather than filed beside them: the two are read against the same
local stack, but only one of them can take something away.

Such a tool stays in `scripts/` even when the application already owns the creating half of the same
resource — `realtime-init` creates the Realtime Delivery tables as a `cmd/` subcommand ([`internal/cli/README.md`](../../internal/cli/README.md)),
and `realtime-reset` deletes them from here. That asymmetry is deliberate and load-bearing, not an
oversight in the placement rule. The creating half ships in the runtime image, so an environment whose
infrastructure-as-code does not provision these resources can run it as a one-shot, the way it runs
`migrate-up`; where IaC does provision them, IaC owns them. The deleting half is never an environment's
operation, and keeping it out of the
application binary is what allows it to sign with a credential real AWS rejects — a second, independent
guard behind the endpoint check. Moving it to `cmd/` would hand it the app's `REALTIME_*` credentials
and leave `validateEndpoint` as the only thing between a mistyped flag and a production table.

|Script|Description|Invoked By|
|---|---|---|
|`realtime-reset/`|Delete this checkout's three Realtime Delivery tables and wait until each is gone, so the slot's PostgreSQL and its DynamoDB EventLog are rebuilt together. Fills the gap that `slot-acquire` rebuilds only PostgreSQL: sequence allocation restarts at 1 while the EventLog still holds items at those positions, and the conditional write refuses the collision — correctly — leaving the stream stopped behind the relay's head-of-line blocking. Table names come from the same `REALTIME_TABLE_SUFFIX` the app reads, so the script cannot drift from what serve uses. Creation stays with `realtime-init`; this one only deletes, and a missing table counts as success. Two independent controls keep it off real DynamoDB: `-endpoint` must name an emulator — a host-less value is refused as a misconfiguration and an AWS host is refused outright, while loopback is not required because a self-hosted emulator is a supported setup — and the client signs with a fixed dummy credential that real AWS rejects, so the tool must never borrow the app's `REALTIME_*` credentials; doing so would leave the endpoint check as the only guard. That dummy credential sees the app's tables only because `dynamodb_local` runs `-sharedDb`. Waiting for the table to disappear is what keeps a following `realtime-init` from hitting `ResourceInUseException`.|`make realtime-reset` / `make slot-acquire`|

## Local Environment Verification

|Script|Description|Invoked By|
|---|---|---|
|`realtime-smoke/`|Check that DynamoDB Local and GoAWS accept, over the AWS SDK Go v2, the calls Realtime Delivery makes in production — DynamoDB conditional put / `ConsistentRead` query / pagination / TTL, and SNS topic → N SQS queues with `RawMessageDelivery` plus the queue policy — and print one verdict per call: 互換 (accepted and the postcondition holds), 非互換 (accepted but the postcondition fails, or refused), 未対応 (the emulator says it is not implemented), 検証不能 (transport failure, or a halted prerequisite). Only the 非互換 / 未対応 rows are the scope of a local compatibility implementation, and the summary lists just those. Resources carry a per-run random name and are deleted on exit (`-keep` retains them for inspection). A 検証不能 row makes the exit code non-zero — a run that looked at nothing must not read as clean — and `-strict` extends that to 非互換 / 未対応 for CI use. The wire-protocol probe (`ListQueues` over AWS JSON 1.0) runs first because every later call depends on it, and a failed prerequisite leaves its dependants in the table as 検証不能 rather than dropping them.|`make realtime-smoke`|
|`withdrawal-archive-journey/`|Check that a withdrawal event is delivered and that its archive record stays correct after redelivery|`make withdrawal-archive-journey-ci` <!-- sample-api:line -->|
|`app-boot-check/`|Build the server, start it, and check that `GET /ready` returns 200|`app-di-startup-check.yaml` / `entrypoint-boot-check.yaml` / `sample-removal-check.yaml`|
|`entrypoint-boot-check/`|Start the `job` or `worker` entrypoint with a name that does not exist, and check that it gets as far as rejecting the name|`job-boot-check.yaml` / `worker-boot-check.yaml` / `entrypoint-boot-check.yaml`|
|`bounded-run/`|Run a command with a time limit and leave nothing of its process group running, whether it finishes or times out|`entrypoint-boot-check.yaml`|
|`relay-boot-check/`|Start the outbox relay on one channel, wait until it has started, send SIGTERM, and check that it stops through the fx lifecycle with exit code 0|`entrypoint-boot-check.yaml`|
|`gormgen/`|Load the database configuration and regenerate the GORM Gen PoC's models and DAOs ([`gormpoc`](../../internal/infrastructure/rdb/gormpoc/README.md)) from the test database named by `GORMPOC_DB_TEST` and `GORMPOC_DB_NAME_TEST`|`make gen-gormpoc` / `make gen-gormpoc-ci`|
|`dao-gen/`|Load the database configuration and regenerate the GORM Gen models and DAOs of every table ([`rdb`](../../internal/infrastructure/rdb/README.md#dao)). A separate entry point, so it still builds when the generated code does not|`make gen-dao` / `make gen-dao-ci`|
