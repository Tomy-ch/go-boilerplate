# scripts

`scripts/` holds the **development tooling** this repository runs beside the application: generators,
gates, one-off operations, and the setup that turns this template into a project. The line is that
nothing here is reachable from the built application — a tool may write code the binary compiles, but
the binary never calls into `scripts/`. What lives under `cmd/` + `internal/cli/` instead is the
opposite side of that line: an operation the deployed application itself has to be able to perform.

*Areas* below lists where a tool belongs. The inventory of tools is each area's `README.md`; read it as
a list that grows.

## Directory Structure

One directory per area, one directory per tool inside it, named after what the tool does; `lib/` holds
what more than one tool needs. A tool that still sits directly under `scripts/` is listed in the
`README.md` of the area it belongs to. Node configuration and the cross-package gates sit at the top
level.

## Areas

|Area|What it holds|
|---|---|
|[`agent/`](agent/README.md)|Tools that support AI-assisted development|
|[`app/`](app/README.md)|Checks and operations against a running application or its database|
|[`codegen/`](codegen/README.md)|Generators of code and contracts, and checks on what they produce|
|[`docs/`](docs/README.md)|Generators of documentation and help output|
|[`lint/`](lint/README.md)|Gates over documents, conventions, migrations, and coverage|
|[`release/`](release/README.md)|Branches, versions, and releases|
|[`repo/`](repo/README.md)|Settings of the hosted repository|
|[`setup/`](setup/README.md)|One-time rewrites for the initial setup of the repository|
|[`toolchain/`](toolchain/README.md)|Pinned versions and supply-chain cooldowns|
|[`workflow/`](workflow/README.md)|Gates over CI definitions, the declarations they are generated from, and operations on CI runs|

## Test Strategy

These tools are not a layer, so no layer README governs them; per section 11 of
[`docs/testing-conventions.md`](../docs/testing-conventions.md) their viewpoints live here. The
cross-cutting structure rules (`t.Parallel()`, subtest groups, assertions) still come from that
document — only the viewpoints below are local. They hold for the Go tools and the TypeScript ones
alike: the runner differs (`make go-test-scripts` vs. `make scripts-test`), the viewpoints do not.

- **Test the decision, not the shell around it.** Each tool splits into an entry that only reads
  files, prints, and sets an exit code, and the decision modules beside it. In Go that entry is
  `main` plus a `run` that takes its impure dependencies as arguments — the working directory, an
  HTTP client, the current time, a coverage total, a command runner — so the dispatch itself is
  reachable from a test. In TypeScript it is `index.ts`, which holds no branch at all: what it may
  not contain, and why, is declared in [`lib/untested-modules.ts`](lib/untested-modules.ts). A
  module named there is claimed to hold no decision, so the claim has to stay true — when one of
  them turns out to own a rule (an ordering, a dry-run equivalence, a safety guard), it leaves the
  declaration rather than keeping the exemption.
- **Pin the degenerate input, not just the violation.** Most of these tools are gates, and a gate
  fails towards *inspecting nothing and reporting a clean run*. A malformed glob pattern, an
  unreadable target file, a lockfile line that does not parse, and an empty scan therefore each get
  a case asserting an error — never a silent fall-back to zero findings. This is the viewpoint that
  keeps "found no violations" distinguishable from "looked at nothing".
- **Assert on the sentinel, not on the message.** Every failure mode is a package-level sentinel and
  tests reach it with `require.ErrorIs`. A substring assertion is added on top when the message
  carries something a caller acts on — which file drifted, which key failed — but never as the only
  check, or a reworded message quietly becomes a passing test for the wrong error.
- **Give every window both of its sides.** Where a tool compares against a threshold — a cooldown
  window in days, a coverage percentage — the case pair is the boundary value itself and the value
  one step below it. A single comfortably-inside case cannot tell `>=` from `>`.
- **Stub the external world at its own boundary.** `docker` and `npm` are replaced by a shell script
  placed first on `PATH` so the argument list a tool composes is itself under test; the GitHub API
  and the module registries are replaced by an `httptest` server. `t.Setenv` makes the `PATH` cases
  incompatible with `t.Parallel()`, which is declared per case rather than worked around.
  `actions-shellcheck` is the exception: it drives the real `shellcheck` and skips when absent, and
  `REQUIRE_SHELLCHECK` exists so that skip cannot pass for a run.
- **An irreversible step is verified as a plan, never performed.** `release` and `repo-setup` push
  tags, cut GitHub Releases and move the default branch, so their steps go through a `runner` seam
  and the tests assert the composed command sequence and the abort conditions. Exercising these for
  real would mean actually releasing.
- **Prove that a failed run wrote nothing.** A tool that rewrites files decides everything before it
  writes, so an abort partway through must leave the working tree untouched. The assertion is on the
  file contents after the error, not merely on the error.
- **Treat the reported text as the contract where it is the only output.** A drift list, a
  `::warning::` annotation, a quarantine note — a human or a CI annotation reads exactly that, so
  those cases capture the standard logger and assert on what was emitted.
- **Fixtures live under `t.TempDir()`, never in the real tree.** A test that reads the repository's
  own workflows or lockfiles passes or fails with today's contents and has stopped being about the
  tool.

## Notes

- The Go tools' unit tests run through `make go-test-scripts`, and again with coverage through
  `make cover-scripts` — `make go-test` excludes `scripts/`. How they are wired is in
  [`.makefiles/README.md`](../.makefiles/README.md)
- `actions-shellcheck`'s tests shell out to the real `shellcheck` and skip themselves when it is
  absent. `REQUIRE_SHELLCHECK` turns those skips into failures, because a skip is invisible in the
  default output and would leave a run green while checking less than it reports. `REQUIRE_NODE` does
  the same for the `docs/portal` tests that run the index's script in `node`
- The TypeScript scripts run through `tsx` and are type-checked with `tsc`; their dependencies are
  declared here (`package.json` + `pnpm-lock.yaml` + `pnpm-workspace.yaml`) and installed into
  `scripts/node_modules` by the `node_tool_runner` image build and by the CI jobs that need them
  The ESLint parser and the 1:1 gate still depend on the classic TypeScript Compiler API.
  The `typescript-compiler` alias runs the native compiler for the standalone typecheck.
- Every entry point is invoked as `pnpm --dir scripts <script>` rather than through
  `node_modules/.bin`, because `pnpm-workspace.yaml`'s `verifyDepsBeforeRun` only inspects the
  installed tree when a run goes through pnpm. The `tsx` entry returns to the repository root
  first: the scripts resolve their relative paths from there
- Their decision logic lives beside each entry (`scripts/<tool>/*.ts`), in `scripts/lib/**` when it is
  shared, separated from the CLI entry points on purpose: several of these scripts are gates, and a gate that stops inspecting reports
  a clean run rather than an error. `make scripts-test` / `make scripts-typecheck` are what keep a
  silent no-op from passing for a pass, and CI runs them in `scripts-check.yaml`
- Setup scripts run after the sample API (and parts of this tooling) has been removed, so they must
  not rely on the rest of the tree still being there. `remove-sample-api` deletes its own directory,
  and `scripts/setup/lib` too once no other tool is left there, and `verify-sample-removal` deletes itself, its decision module and that
  module's test once the verification passes
- Setup scripts are one-time use — run when creating a new project from the boilerplate
- AI agents should not modify this directory unless explicitly instructed
