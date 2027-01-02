# scripts/codegen

Generators of code and contracts, and checks on what they produce.

|Script|Description|Invoked By|
|---|---|---|
|`stamp-openapi-version/`|Derive `X.Y.Z` from a `release/vX.Y.Z` branch name and write it into `openapi.yaml` `info.version` (first `version:` line only; idempotent; no-op for non-release refs). Contract version only — no SHA / build metadata (commit-level traceability is the runtime `/version`'s job). Runs on the host with `go run`.|`auto-generate-docs.yaml`|
|`genctxkey/`|Generate Echo context key helpers (Go code generator). Driven by the `//go:generate` directives in `internal/controller/ctxhelper/generate.go`, run via `go generate ./...`.|`make gen-go-code`|
|`remove-generated-go/`|Delete the tracked Go files that carry the `Code generated` header, except the DAO, which `go generate` does not write, and `testdata`. Run before generation, it makes a file that no generator writes any more show up as a deletion. Fails when it finds nothing to delete|`gen-go-artifacts-check.yaml`|
|`openapi-client-check/`|Run the frontend generator (`orval`) over the bundled spec (`openapi/openapi.gen.yaml`) into `tmp/openapi-client/` and fail unless the SSE contract types (`DeliveryEvent` / `ControlEvent` / `StreamCursor`) appear in the output. Fills the gap that `redocly lint` and Spectral judge the spec as a document, never whether a consumer's generator can turn a component into a type — the only place a server-side contract break would otherwise surface is the client's generated validation ([openapi/boundary-ownership.md](../../openapi/boundary-ownership.md)). An empty or declaration-less output is reported as degenerate (exit 2), not as "all types present".|`make openapi-client-check` / CI `oapi-lint.yaml`|

See [genctxkey/README.md](genctxkey/README.md) for details.
