# `Config` Package

This directory defines configuration files used across the entire application.

## Implementation

This package is responsible for reading application settings from environment variables and providing them as typed structures across the entire application. The main implementation flow is as follows.

- Environment variables are parsed into a `Loader` (including a test `Loader`) and values are loaded using `env.ParseAs[Loader]()` (implementation files: `loader.go` / `envspec.go`).
- The loaded values in `Loader` are validated (`validateConfig()`) and then built into a `Config` type by `buildConfig()`, which copies the slices and pointers so that the input can no longer reach the finished `Config` (implementation files: `config.go`, `model.go`).
- The generated `Config` is immutable (no setters exposed), is passed by value, and is obtained through a setup function (`SetUpConfig`). The command in `cmd/` calls it once and passes the result to the DI container (DI related: `internal/di/module/config.go`).

Design points:

- Configuration is loaded collectively at initialization and values are not changed during runtime (treated as immutable).
- Missing required values are detected while parsing the environment variables (`env.ParseAs`), and inconsistent values in the validation that follows; either way, startup failure (explicit error return) is triggered to prevent running in an invalid state.
- Testing helpers and mocks (`config_testing_fixtures.go`, `test_kit.go`) are provided to allow substituting environment variables and verifying the behavior of `New()` in test environments.

## Config Loading Flow

The configuration loading flow at application startup is as follows.

```mermaid
flowchart TB
    Env[".env files"]
    Load["Load (godotenv)"]
    Parse["env.ParseAs[Loader]()"]
    Validate["validateConfig() → validateLocalSignIn() → parseCIDR()"]
    Config["Config struct"]
    Sub["SubConfig Provider (NewServerConfig etc.)"]
    DI["DI (Uber Fx)"]

    Env --> Load --> Parse --> Validate --> Config --> Sub --> DI
```

### Responsibilities of Each Step

- **Load()**
  - Reads the embedded `env/.env` (via the `go:embed` `root.FS`), parses it with godotenv, and sets each variable only if it is not already set (runtime-injected environment variables take precedence). No `env/.env.<ENV>` file is read.

- **env.ParseAs[Loader]**
  - Maps environment variables into the `Loader` struct defined in `envspec.go`.

- **validateConfig() → validateLocalSignIn() → parseCIDR()**
  - Validates port ranges, timeout values, etc., then the development-only sign-in, and finally the CIDR by parsing it.
  - Returns an error at startup if there is invalid configuration.

- **Config struct**
  - Each SubConfig (`model.go`) keeps its category's input struct in an unexported field, and its getters read from it. Only a value that needs conversion, such as the parsed CIDR, is held separately.
  - Treated as an **immutable configuration object**: it has no exported fields and no setters, and nothing changes it after it is built.
  - Passed by value, together with each SubConfig: assigning to a received value changes only the receiver's own copy. `internal/architest` fails the build when production code writes `*` in front of the name of a config type.

- **SubConfig Provider**
  - Through functions such as `NewServerConfig` and `NewDatabaseConfig`
  - Injects only the necessary configuration into each component.

- **DI (Uber Fx)**
  - `internal/di/module/config.go` supplies the `Config` it is given and registers the SubConfig providers via `fx.Provide`. It does not load configuration.
  - Used across the entire application.

## Design Principles

This Config package is implemented based on the following design principles.

- **Configuration is immutable**
  - Configuration is loaded only once per application start, by the command that starts it, and is not changed during runtime.

- **Configuration is loaded only at startup**
  - Initialized in the order `.env → Loader → validateConfig() → Config`.

- **Domain / Usecase must not depend on environment variables**
  - Interpretation of environment variables is confined to the Config layer.

- **Use typed SubConfig providers to obtain configuration**
  - Through providers such as `NewServerConfig` and `NewDatabaseConfig`,
    only the necessary configuration is passed to each component.

This minimizes configuration dependency in the application and improves testability and maintainability.

## Main Libraries Used

- `github.com/caarlos0/env/v11` — Used to map environment variables to structs (tag-based, e.g., `env:"KEY,required"`).
- Since the Uber Fx pattern is adopted for DI registration, the loaded `Config` is injected via `fx.Supply` and the SubConfigs via `fx.Provide` (DI implementation: `internal/di/module/config.go`).
- In tests, assertion libraries such as `testify/require` are used together with project-internal `config_testing_*` helpers to reliably verify environment-variable-based behavior.

## Importance

The following describes importance and expected impact in real-world operations.

### Production Importance

- Level: High
  - Reason: Values essential for operation such as database connection information, authentication information for external services, listening ports, CORS settings, and security settings (HSTS, etc.) are provided via environment variables, so failure to read them correctly leads to startup failure or critical issues.
  - Countermeasure: Mark required fields with `required` (and `notEmpty` where an empty value is wrong) in `envspec.go`, so that they are checked before startup and an explicit error is returned when missing.

### Development / Test Importance

- Level: High (however can be substituted with defaults or mocks)
  - Reason: In tests, behavior is verified by setting specific ENV values, so environment variable management is important. Since test helpers are available within the project, reproducibility can be achieved in CI and local tests by combining with `t.Setenv`.
  - Example: Set the variables with `t.Setenv` and verify that `New()` binds them correctly.

### Impact if Disabled

- Impact range: Minor to critical (depending on configuration items)
  - Minor: Some options such as log level and debug flags can be safely substituted with default values.
  - Critical: Missing DB connection information or external API keys will cause startup failure or runtime errors.
  - Recommended action: Before production operation, run `go build` and `go test ./...` to ensure validation by `validateConfig()` passes. It is safer to establish a practice of validating required ENV in the CI pipeline.

### How to Add a New Category (e.g., AWS or GCP)

1. Add a new exported struct for the category in `model.go` (e.g., `AWSConfig` or `GCPConfig`) that keeps the input struct of step 3 in an unexported field.  
    - Example:

    ```go
    type AWSConfig struct {
        env awsEnv
    }
    ```

2. Add the new category struct as a field in the `Config` struct.
    - Example:

    ```go
    type Config struct {
        server ServerConfig
        aws    AWSConfig // add new category
    }
    ```

3. Define the input struct of the new category in `envspec.go`, unexported and named `<category>Env`.
    - Add `env` tags to each field and specify `required`, `envSeparator`, etc. as needed.
    - Its fields are exported so that the environment parser can write them. The type itself stays unexported, because nothing outside this package names it.
    - Example:

    ```go
    type awsEnv struct {
        AccessKey string `env:"ACCESS_KEY,required"`
        SecretKey string `env:"SECRET_KEY,required"`
        Region    string `env:"REGION,required"`
    }
    ```

4. Add the input struct as a field in the `Loader` struct.
    - Example:

    ```go
    type Loader struct {
        Server serverEnv `envPrefix:"SERVER_"`
        AWS    awsEnv    `envPrefix:"AWS_"` // add new category
    }
    ```

5. In the `New` function of `config.go`, call `env.ParseAs[Loader]()` to automatically bind values from environment variables into `Loader`.
    - Implement validation for the added category inside the `validateConfig()` function if necessary.
    - Finally, add the category to `buildConfig()`, which builds `Config` from `Loader`. Assigning the input struct shares its slices, maps and pointers, so copy each of them first (`slices.Clone`, `maps.Clone`, or a new pointer to the value after a nil check). Hold a value that needs conversion in a separate field, and clear its source field. `TestEnvTypeReferenceFields` fails when a field that can be shared is added, as a reminder: list it there after you copy it, and check in `TestConfigIndependence` that changing the input or a returned value does not reach the `Config`.
    - The excerpt below leaves out the existing categories. Add the `aws` line to the existing literal; do not replace the function.

    ```go
    func New() (Config, error) {
        cfg, err := env.ParseAs[Loader]()
        if err != nil {
            return Config{}, xerrors.Join(ErrFailedToParseConfig, err)
        }

        if err := validateConfig(cfg); err != nil { // perform validation here
            return Config{}, err
        }

        if err := validateLocalSignIn(cfg, embeddedAppEnv); err != nil {
            return Config{}, err
        }

        cidr, err := parseCIDR(cfg.Security.CIDR)
        if err != nil {
            return Config{}, err
        }

        return buildConfig(cfg, cidr), nil
    }

    func buildConfig(cfg Loader, cidr *net.IPNet) Config {
        security := cfg.Security
        security.AllowedOrigins = slices.Clone(security.AllowedOrigins)
        security.CIDR = ""

        return Config{
            server:   ServerConfig{env: cfg.Server},
            security: SecurityConfig{env: security, cidr: cloneIPNet(cidr)},
            aws:      AWSConfig{env: cfg.AWS}, // add new category
            // ... the other categories stay as they are
        }
    }
    ```

6. Implement getter methods for each category as needed to allow external access to values. Return a copy of a slice or pointer. Do not return a map, not even a copy; return the result of a lookup, as `IsTargetStatusCode` does.
    - Creating setter methods is prohibited. The purpose of config.go is limited to retrieving and binding values from environment variables, and modifying configuration values is not intended.
    - Example:

    ```go
    func (a AWSConfig) AccessKey() string { return a.env.AccessKey }

    func (a AWSConfig) SecretKey() string { return a.env.SecretKey }

    func (a AWSConfig) Region() string { return a.env.Region }
    ```

7. Add tests for the added category.
    - Put the expected values in `config_testing_fixtures.go`, and add them to both `setEnvVarsForTesting()` and `mockLoader()`.
    - Add the category to the expected values of `TestNew`, `TestMockConfigForTest` and `Test_mockLoader`, and the environment variables to `Test_setEnvVarsForTesting`.
    - Add `"AWS": NewAWSConfig(cfg)` to `subConfigs` in `unreadFields` (`loader_test.go`), so that `TestGetterReadsItsOwnField` covers the category.
    - Add the variables without a default to the files under `env/` as `env/README.md` describes; `TestEmbeddedEnvConsistency` fails when `env/.env` lacks one.
    - Give `NewAWSConfig` and each getter a test of its own. Example:

    ```go
    func TestAWSConfig_AccessKey(t *testing.T) {
        t.Parallel()
        t.Run("正常系", func(t *testing.T) {
            t.Parallel()
            t.Run("アクセスキーを取得できる", func(t *testing.T) {
                t.Parallel()
                aws := NewAWSConfig(MockConfigForTest(t))
                assert.Equal(t, expectedAWSAccessKey, aws.AccessKey())
            })
        })
    }
    ```

    - Also add tests for validation inside the `validateConfig` function.

8. Similar to existing `NewHogehogeConfig`, ensure the signature where DI receives `config.Config` and returns a public type (`config.AWSConfig`), both by value.

```go
// NewAWSConfig receives config.Config from DI and returns the config.AWSConfig used by services.
func NewAWSConfig(cfg Config) AWSConfig { return cfg.aws }
```

Points:

- Follow project naming conventions for field names and struct names.
- After adding a provider to DI, register the component that receives that type (e.g., AWS client factory) in the DI container.
- Missing additions or type mismatches will cause build errors, so verify with `go build` and `go test ./...`.

## Test Support

### Test Helpers

|Function|File|Description|
|---|---|---|
|`MockConfigForTest(t, edits...)`|`config_testing_fixtures.go`|Create a test `Config` with default values for all fields. Each `edits` function changes the input before the `Config` is built|
|`NewTestLocation(t)`|`test_kit.go`|Create a test timezone `*time.Location`|
|`ResolvedAuthIssuer(t)`|`test_kit.go`|Resolve `AUTH_ISSUER` for this run (runtime env first, embedded `env/.env` as fallback)|
|`EnsureRepoRootAndEnv(t, env)`|`test_kit.go`|Move to repo root and set ENV environment variable|

Give a test its own values through `edits`. Every call builds an independent `Config`, and the startup validation is not applied, so an out-of-range value can be given as well. Only a CIDR that cannot be parsed fails the test on the spot:

```go
cfg := config.MockConfigForTest(t, func(in *config.Loader) {
    in.Outbox.BatchSize = 0
})
```

### Test exceptions (files not required to reach full unit coverage)

Most of this package (SubConfig getters, `New()` binding, `MockConfigForTest`) is expected to
stay near 100% unit coverage. The following are the **intentional exceptions**: their
uncovered parts are error branches on the loading / composition boundary that cannot be
exercised without failure injection, and the real path is already verified end-to-end by
the boot-check CI (`entrypoint-boot-check`, which runs the actual binary through `SetUpConfig`).

|File|Function|Why not unit-tested|
|---|---|---|
|`loader.go`|`Load`|The remaining branches are I/O failures on the **embedded** env file (`root.FS.ReadFile` / `godotenv.Parse` / `os.Setenv`). These effectively never fail at runtime and would need an injected failing FS / env to hit.|
|`setup.go`|`SetUpConfig`|Composition-root glue called from `cmd/` (itself excluded from the coverage gate). Only the `Load()` error early-return is uncovered; startup is exercised by the boot-check CI.|

> Do **not** add contrived failure-injection tests just to color these lines. If one of
> these functions gains real branching logic (not I/O error plumbing), that logic must be
> unit-tested like everything else.
>
> **Governance:** coverage exceptions are **not added at will**. A new entry may be recorded
> in this section **only with an appropriate approver's (e.g. architect) sign-off**.

## Notes

- For security reasons, do not hardcode sensitive information (e.g., API keys or passwords) in code. Manage them via environment variables.

## Test Strategy

Config is the one place that reads the process environment and the filesystem, so its tests are the exception to the parallel mandate rather than the rule.

- **Per-validator boundaries** — each `validate*` function has its own `TestXxx` asserting both sides of every rule it enforces (accepted value and the specific rejection). A validator tested only on the happy path leaves a misconfiguration to be discovered at runtime, which is what these functions exist to prevent.
- **Env / CWD mutation is serial by necessity** — subjects that call `t.Setenv` / `t.Chdir` (config loading and the test-support helpers such as `EnsureRepoRootAndEnv`) cannot call `t.Parallel()`. Mark them `//nolint:paralleltest` with the one-line reason, per `docs/testing-conventions.md` §3. Do not work around this by mutating `os.Environ` directly.
- **Loading precedence** — when a value can come from more than one source, assert which one wins, not merely that a value was produced.
- **The embedded env file is checked against `envspec.go`, not transcribed** — an `.env` file is data that nothing compiles against, so a variable declared without an `envDefault` yet absent from the file and a key left stranded by a rename are both invisible to a behavior test. `TestEmbeddedEnvConsistency` derives the key set from `Loader`'s struct tags by reflection and asserts **key presence** against the parsed file in both directions. Derive that set — a hand-written key list is a copy of the file it is meant to check, and drifts along with it.
- **Value drift is caught per key, not in bulk** — values cannot be compared wholesale, because the expectations in `config_testing_fixtures.go` are deliberately distinct sentinels (`APP_NAME` is the sentinel `TestApp`, never the value the embedded file carries) so that a test proves *which* key it read. Pin a value one key at a time, and only where the expectation is meant to mirror the file — `OBS_TARGET_STATUS_CODES` alone today; every other key can still drift undetected. The scope is the embedded file only, which is `env/.env` locally and `env/.env.ci` under `make materialize-env`; the deploy files (`dev` / `stg` / `prd`) hold different values by design and never become the embedded file under test. Whether such a difference is that design or a propagation miss is not this package's question — it is settled across the whole env file family by `TestEnvTargetStatusCodesPolicy` in `internal/architest`, against the per-environment policy documented in `env/README.md`.
- **The embedded env's provenance is captured, not merely loaded** — `Load` records the embedded `APP_ENV` into `embeddedAppEnv` *before* the runtime-env merge, and the production-mode provenance guard reads that captured value rather than the effective one. Assert the capture with a conflicting runtime `APP_ENV` in place and derive the expectation from the embedded file; a test that reads back the loaded value cannot distinguish the baked-in provenance from the injected one, which is the only thing the guard exists to tell apart.
- **Test doubles are the ones this package ships** — other layers consume `MockConfigForTest(t, edits...)` rather than constructing a `Config` by hand. A value is given before the `Config` is built, and nothing rewrites it afterwards; `TestConfigHasNoSetter` in `internal/architest` keeps setters from coming back, and `TestMockConfigIsConfinedToTestSupport` keeps the helper to files that import `testing`. See [Test Support](#test-support) for the inventory — do not duplicate it here.
