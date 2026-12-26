# Tools Container

This Dockerfile provides **code generation and bundling tool containers** for the project. It uses multi-stage builds to offer Go, Node.js, and Python tool environments.

## Role

`docker/tools/Dockerfile` packages every code-generation / linting / security / documentation tool the build needs into language-isolated runner images, one stage per language. Developers and CI invoke these containers from `make` targets (`make gen-api`, `make gen-query`, `make sql-lint`, etc.) so nobody has to install Node or Python toolchains or the individual tools locally. The host needs Go, because `make` runs `scripts/toolchain/tool-image` before it starts a runner. This keeps tool versions reproducible across machines and locks generated output to a known toolchain set.

## Build Targets

|Target|Base Image|Covers|
|---|---|---|
|`go_tools`|`golang:1.27.5-alpine3.24`|Go code generation, linting, security scanning, documentation ([tools](#go_tools))|
|`node_tools`|`node:24.22.1-alpine`|OpenAPI bundling, Markdown / commit linting and script tests ([tools](#node_tools))|
|`python_tools`|`python:3.14.11-slim`|SQL linting, knowledge-graph build ([tools](#python_tools))|

## go_tools

Code generation, linting, security, and documentation tools for Go:

|Tool|Purpose|
|---|---|
|`oapi-codegen`|Generate Go server/types from OpenAPI spec|
|`mockgen`|Generate mocks from Go interfaces|
|`sqlc`|Generate type-safe Go code from SQL|
|`migrate`|Database migration CLI|
|`trivy`|Vulnerability and misconfiguration scanner|
|`actionlint`|GitHub Actions workflow linter|
|`shellcheck`|Shell script linter|
|`hadolint`|Dockerfile linter|
|`gitleaks`|Secret scanner for committed credentials|
|`godoc`|Serve/generate Go package documentation|
|`godoc-static`|Generate static HTML from godoc output|

## node_tools

Tools for OpenAPI document processing, linting and the TypeScript scripts:

|Tool|Purpose|
|---|---|
|`redocly-cli`|Bundle OpenAPI YAML (`$ref` resolution) and generate HTML docs|
|`markdownlint-cli2`|Markdown linter for docs (`make md-lint`)|
|`@commitlint/cli`|Commit-message linter (`make commitlint`, wired to the `commit-msg` hook)|
|`js-yaml`|YAML processing for the check that runs after the licensed scanners are removed|
|`pnpm`|Install the locked dependencies for `scripts/` into `/app/scripts/node_modules`.|
|`tsx`|Run the repository's TypeScript helper scripts (`scripts/**/*.ts`) without a build step|
|`typescript`|Type check those scripts (`make scripts-typecheck`)|
|`vitest`|Unit tests for the scripts' decision logic (`make scripts-test`)|
|`mermaid`|Lets `scripts/lint/mermaid-lint/index.ts` validate ` ```mermaid ` fences with the real parser (`make md-lint`)|
|`linkedom`|Headless DOM that lets `mermaid.parse` run in Node for the Markdown mermaid syntax lint (`scripts/lint/mermaid-lint/index.ts`)|

## python_tools

|Tool|Purpose|
|---|---|
|`sqlfluff`|SQL linter for migrations, DML, and seed files|
|`graphify`|Knowledge-graph build. Only the deterministic half runs here — `graphify update` re-extracts changed code with tree-sitter and needs no model. Semantic extraction over docs is driven by an assistant and never runs in this image|

mise installs `uv`, which then installs each Python tool from its own lockfile
([`python/sqlfluff.txt`](../../python/sqlfluff.txt) / [`python/graphify.txt`](../../python/graphify.txt))
with `--require-hashes`, so the whole transitive tree is version- and hash-pinned
(see [ADR-0084 (mise-ssot-drift-gate)](../../docs/adr/0084-mise-ssot-drift-gate.md)).

graphify is here for reproducibility rather than speed. Its semantic extraction is driven by a
prompt that ships with the tool, and the cache namespace is a fingerprint of that prompt
([`.agents/graphify/spec-pin.toml`](../../.agents/graphify/spec-pin.toml)); a host-installed
graphify makes which prompt produced a committed artifact a property of the machine that ran it.

## docker-compose Services

```yaml
go_tool_runner:    # target: go_tools,    profile: generate
node_tool_runner:  # target: node_tools,  profile: generate
python_tool_runner: # target: python_tools, profile: generate
```

All tool runners mount the project root to `/app` and run as root.

### Image names

`make` starts the runners with [`compose.yaml`](compose.yaml) layered over `docker-compose.yaml`. The override
names each image `localhost/gobp-tools/<target>:<hash>`. The hash comes from the files that decide what the
image contains, so checkouts with the same inputs share an image and checkouts with different inputs do not
replace each other's.

[`scripts/toolchain/tool-image`](../../scripts/toolchain/README.md) computes the hash and builds the image when
it is missing. The inputs are this Dockerfile, both compose files, `.dockerignore`, every file the Dockerfile
copies from the repository with its permissions, and `DOCKER_DEFAULT_PLATFORM`. All three runners use the same hash.

A build runs under a temporary name. The tool hashes the inputs again after the build and gives the image its
shared name only if they did not change, so no other checkout can pick up an unverified image.

- **Write each `COPY` on one line, with plain file paths.** The tool fails on a form it cannot read, such as
  `ADD`, a glob, a variable, a directory, or `COPY --from` an external image. `make compose-lint` checks this.
- **Every input must exist, whichever runner you start.** If a lockfile is missing, the target that regenerates it
  cannot start either. Restore the file from Git first.
- **`make` reads only these two compose files.** `COMPOSE_FILE` and other local overrides do not apply to the runners.
- **An image is trusted by its name.** A change outside the inputs, such as a newer distribution package, does
  not cause a rebuild. Run `make tool-runners-build-clean` to pick one up.
- **Old images stay.** Each change to the inputs leaves the previous image behind. List them with
  `docker image ls 'localhost/gobp-tools/*'` and delete the ones no checkout uses with `docker image rm`.
- **A bare `docker compose run go_tool_runner` does not use these images.** It uses the image of the Compose
  project. Compose builds that image once and does not rebuild it when the inputs change. Go through `make`.

## Execution

```bash
make gen        # Run all code generation
make gen-api    # OpenAPI bundle + Go code generation
make gen-query  # sqlc code generation
```

## When Adding a New Tool

1. Install the tool in the appropriate Dockerfile stage
2. For a new stage, add a service in `docker-compose.yaml` with `profiles: [generate]`, the same three keys as the other runners in [`compose.yaml`](compose.yaml), and the service to `TOOL_RUNNERS` in `.makefiles/docker/compose.mk`
3. Add a Makefile target if needed

## Notes

- Working directory is `/app` for all targets
- Tools are installed in a builder stage and copied to the runtime stage to minimize image size (`go_tools`)
- The `tool` environment reads both `mise.toml` and `mise.tool.toml`. PyPI tools use the hash-pinned lockfiles described under [python_tools](#python_tools).
- The image copies `scripts/package.json`, `scripts/pnpm-lock.yaml`, and `scripts/pnpm-workspace.yaml` into `/app/scripts` before installing dependencies.
