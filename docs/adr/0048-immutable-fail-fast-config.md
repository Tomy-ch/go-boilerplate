---
status: accepted
date: 2026-12-28
deciders: [maintainers]
tags: [config]
---

# ADR-0048: Config is immutable, loaded once at startup, fail-fast

## Status

accepted

## Context

Configuration that can be read at any time or mutated after startup creates race
conditions, obscures what value was in effect during a failure, and makes components
harder to test because their configuration context is unpredictable.

Additionally, a service that starts with invalid or missing configuration can run for
minutes before a missing credential or wrong host causes a failure deep in a request
path. Detecting problems early — before any traffic is served — produces clearer error
messages and prevents partial initialization.

## Decision

Configuration is loaded **exactly once per application start**, by the command in `cmd/` that
starts the application. The command calls `config.SetUpConfig()`, which chains `config.Load()`
(reads the embedded `env/.env` into process env vars) then `config.New()` (parse + validate), and
passes the resulting `Config` to the DI container as an argument. The container derives the
SubConfig values from it and never loads configuration itself. The loading sequence is:

```text
config.Load(): env/.env (embedded) → process env
config.New():  env.ParseAs[Loader]() → validateConfig() → validateLocalSignIn() → parseCIDR() → buildConfig() → Config
```

One-shot tools that do not start the application, such as migration and seeding, load configuration
for themselves and are outside this rule.

The returned `Config` is **immutable** and passed **by value**: it exposes only getter methods; no
setter methods exist. Components receive narrowly scoped SubConfig values (e.g.,
`config.ServerConfig`, `config.DatabaseConfig`) via DI providers rather than the full `Config`.
Assigning to a received value changes only the receiver's own copy. Slices, maps and pointers are
detached from the input when the `Config` is built, and a getter returns a copy of them or only the
result of a lookup.

`validateConfig()` enforces constraints (port ranges, timeout ordering, allowed-origins non-empty,
etc.), `validateLocalSignIn()` checks the development-only sign-in, and `parseCIDR()` rejects a
malformed CIDR. Each returns an error immediately if a constraint is violated.
The application **fails to start** on any validation error or missing required field,
rather than running in a degraded or misconfigured state.

Domain and usecase layers must not depend on environment variables directly; configuration
interpretation is confined to the `config` package.

## Consequences

### Positive Consequences

- The effective configuration is fixed for the lifetime of the process; no runtime mutation can
  change the values a component sees.
- Invalid or incomplete configuration surfaces immediately at startup with a clear error,
  not mid-request.
- SubConfig providers expose only the fields a component needs, reducing its visible
  surface and making test setup straightforward.

### Negative Consequences

- Changes to configuration require a process restart; there is no hot-reload mechanism.
- Test code injects different values before the `Config` is built: `MockConfigForTest` takes
  functions that edit the input, and `t.Setenv` covers the loading path. Direct field mutation is
  intentionally unavailable, so a test that needs another value builds another `Config`.
- Every function that assembles a DI container takes the configuration as a parameter.

## Alternatives Considered

### Mutable config with live reload

Allow configuration to be reloaded at runtime (e.g., from a file watcher or a config
server). Rejected: increases complexity, introduces race conditions, and requires every
consumer to handle value changes at arbitrary times.

### Load config on first use (lazy)

Defer loading until a component first reads a value. Rejected: defers detection of
missing or invalid values until that component is exercised, which may not happen during
startup verification.

### Load config inside the DI container

Register `SetUpConfig` as a provider, and let the command load separately for the values it needs
before the container exists (stop grace, log level). Rejected: every start then parses and validates
twice, and the command and the container can hold different values if the environment changes in
between. Loading only inside the container does not work either, because the command needs those
values before it builds the container.

### Hand out pointers to the finished config

Return `*Config` and pointers to its SubConfig values. Rejected: getter-only types do not stop a
consumer from assigning a whole struct through the pointer, and the DI container shares one pointer
among all consumers, so one assignment changes the value for every one of them.

### Read-only interfaces

Return an interface per subsystem instead of a value. Rejected: it can be made equally safe, but it
adds one interface per subsystem, and every new setting has to be added in two places.

## Notes

- Source: `internal/config/README.md` (Design Principles section),
  `internal/config/setup.go` (`SetUpConfig()`), `internal/config/loader.go` (`Load()`),
  `internal/config/config.go` (`New()` and `validateConfig()`),
  `internal/di/module/config.go` (`ConfigModule(cfg)`).
- Subsystem struct layout: [ADR-0046](0046-subsystem-typed-config-loaders.md).
- Default-vs-required governance: [ADR-0047](0047-config-default-vs-required-governance.md).
- Embedded env file mechanism: [ADR-0049](0049-embedded-self-contained-binary.md).
