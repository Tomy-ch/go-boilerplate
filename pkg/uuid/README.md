# uuid

UUID type wrapping `github.com/google/uuid`. Generates UUIDv7 and supports database integration.

## Wraps

`github.com/google/uuid`

## Notes

- Wire representation is a **JSON string** (`"b1d4e0f2-3c5a-4b6d-8e7f-1a2b3c4d5e6f"`): the type holds only an unexported array, so the default struct encoding would emit `{}` and lose the value. `UnmarshalJSON` rejects any non-string JSON value and leaves the receiver unchanged on `null`.
- `Time` reads the millisecond-precision generation time out of a UUIDv7. It is the clock of the host that generated the ID, and a UUID whose version is not 7, or whose variant is not the RFC 9562 one, reports `false`
- Test helpers live in the separate package `pkg/uuid/testkit` (`NewTestFromSalt`), so `testing` is never linked into a production binary
- The DAO generator maps `uuid` columns to this type, eliminating manual conversion
