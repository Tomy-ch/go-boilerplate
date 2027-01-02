# infrastructure/streamticket

Adapters that implement the stream-ticket seam (`internal/usecase/boundary/realtime.StreamTicketStore`)
— the hashed, short-lived credential a client presents to open a stream
([ADR-0078](../../../docs/adr/0078-query-ticket-stream-authentication.md)).

|Path|Role|
|---|---|
|`streamticket.go`|The single place that chooses an implementation; the DI module passes the shared `*dynamodb.Client`|
|`dynamodb/table.go`|`TableSpec` — partition key `ticket_hash`, TTL on `expires_at`, no secondary index|
|`dynamodb/stream_ticket.go`|The adapter|

## Port mapping

| seam | DynamoDB |
| --- | --- |
| ticket item | `ticket_hash` (S, partition key), `subject`, `destination`, `scope`, `initial_cursor` (N), `issued_at` (RFC 3339 nano), `expires_at` (N, epoch **seconds** — it is also the TTL attribute, so expiry is second-precise) |
| revocation item | `ticket_hash` = `revocation#` + SHA-256 (hex) of the length-prefixed `subject` and `destination`, `revoked_until` (N, epoch **nanoseconds**), `expires_at` (N, epoch seconds — the TTL attribute). It carries no `subject` / `destination` attribute: a table created by an earlier version still has an index on that pair, and that version deletes whatever the index returns |
| `Save` | `PutItem` — a second save of the same hash overwrites; an empty hash is `ErrInvalidArgument` |
| `Find(hash, destination, asOf)` | `GetItem` with `ConsistentRead` for the ticket, then a second one for the revocation item of its `subject` × `destination`. Absent, bound to another destination, `asOf >= expires_at`, or `issued_at <= revoked_until` is `ok=false`; the first three are settled before the second read, so a failure of that read never makes them an error — the caller's clock decides expiry, the TTL sweep merely tidies up. A revocation item that cannot be read is an error, never a valid ticket |
| `Invalidate(revocation)` | `PutItem` of the revocation item, conditional on there being none or an older `revoked_until`. A refused condition is success: the record already there covers at least as much |
| `RevokedUntil(subject, destination)` | `GetItem` with `ConsistentRead` of the revocation item alone — the same read `Find` makes second. Absent is `ok=false`; one that cannot be read or parsed is an error |

Why a record rather than deleting the tickets: a delete reaches only the tickets already saved, and
finding them needs an index, which DynamoDB reads with eventual consistency only. A ticket saved an
instant before the revocation, or just after it, would survive. The record is read on the connect
path with strong consistency and covers both.

## Error normalization

`dynamodbclient.Normalize` — `ErrUnavailable`, `ErrCanceled` when the caller's context was cancelled. A ticket item whose
`initial_cursor`, `expires_at` or `issued_at` cannot be parsed is `ErrInternal`; a string attribute that is missing or
of another type reads as empty. A revocation item whose `revoked_until` cannot be parsed is `ErrUnavailable`, because
whether the ticket is revoked is unknown.

## Test strategy

Declared here because the substrate is DynamoDB, not the database (see
[`internal/infrastructure/README.md`](../README.md)):

- Every method's `TestXxx` is a contract test against DynamoDB Local (shared `dynamodb_local` locally,
  the `go-test` service container in CI), each on its own uniquely named table dropped on cleanup;
  `REALTIME_TEST_*` points the same tests at AWS DynamoDB.
- Expiry is asserted on both sides of the boundary (`asOf` one second before and exactly at
  `expires_at`), reuse by repeated `Find`, and invalidation by subject × destination leaving other
  subjects' and other destinations' tickets untouched — without waiting after the save, for tickets
  saved after the invalidation too, and on both sides of `revoked_until` to the nanosecond.
- The item mapping (`toItem` / `fromItem` / `toRevocationItem`) is unit-tested without a connection.
