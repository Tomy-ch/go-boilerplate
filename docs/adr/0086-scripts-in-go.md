---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [toolchain, scripts]
---

# ADR-0086: Operational scripts live in scripts/, grouped by purpose and written in Go

## Status

accepted

## Context

The project needs programs beyond the application itself: gates over documents and workflows,
supply-chain checks, code and documentation generation, release operations, and the one-time
initial setup of the repository. They are too complex for a Makefile recipe and do not belong in the
application code.

Two properties decide how they should be written. First, many of them are gates, and a gate fails
silently: it inspects nothing and still exits `0`. The language has to make that failure testable.
Second, they run on every developer machine and in most CI jobs, so each runtime they need is a
runtime everyone has to install. The application already requires Go. It does not require Node.

A flat directory also stops working as the number of tools grows. A name says what a tool does, but
not which other tools it belongs with or who calls it.

## Decision

Operational scripts live in `scripts/<area>/<tool>/` and are written in Go, inside the application's
Go module.

**Areas.** Each tool belongs to one area, named for its purpose:

| Area | What it holds |
| --- | --- |
| `agent/` | Tools that support AI-assisted development |
| `app/` | Checks and operations against a running application or its database |
| `codegen/` | Generators of code and contracts, and checks on what they produce |
| `docs/` | Generators of documentation and help output |
| `lint/` | Gates over documents, conventions, migrations, and coverage |
| `release/` | Branches, versions, and releases |
| `repo/` | Settings of the hosted repository |
| `setup/` | One-time rewrites for the initial setup of the repository |
| `toolchain/` | Pinned versions and supply-chain cooldowns |
| `workflow/` | Gates over CI definitions, and the declarations they are generated from |
| `lib/` | Code that two or more tools share |

A tool name is unique across areas. The inventory is each area's `README.md`, not this record.

**Node is the exception, for a library that exists only in JavaScript.** A tool stays in TypeScript
only when its verdict comes from running that library, so that a reimplementation would check
something else. Validating diagrams with Mermaid's own parser and generating a client with the
frontend's own generator qualify. Parsing Markdown or YAML does not. The
test of a Node program that lives outside `scripts/` may also stay in TypeScript.

**Shell is the exception for two cases**: a script that has to work before the toolchain is installed,
and one that only runs commands in order. A script that reaches a verdict of its own is written in Go.

**Python is not used for new tools.** Existing Python that drives the Python packaging tools stays.

**Rules for every tool:**

- The decision logic is separate from file access and exit codes, and has tests next to it.
- A gate never reports "inspected nothing" as a pass. It fails when it cannot read an input or when a
  step it depends on fails, and it fails on an empty target unless an empty target is a normal case,
  which it then reports as such.
- A tool runs on the host with `go run`. A caller that has to tell exit codes apart builds the tool
  first, because `go run` reports every failure as `1`.
- Only a tool in `app/` may import `internal/`, because it acts on the application itself. Any tool may
  import `pkg/`.

**Setup tools rewrite the whole repository in place**, and most runs happen in front of someone with no
context to debug them. Their tests pin the rule itself: what it matches, what it must not match, and
which file types it must not miss.

**Setup tools that delete themselves** take their decision logic, their tests, and any shared code
nobody else uses with them. Otherwise the tool survives in fragments in the user's repository.

**Role separation from the rest of the codebase:**

- `scripts/` holds programs for development, CI, and setup. The application never calls into it.
- `pkg/` holds reusable libraries, framework-agnostic and free of `internal/` imports.
- `internal/` holds application logic.

## Consequences

### Positive Consequences

- Almost every tool runs with the toolchain the application already needs, so a gate in a `make`
  recipe works on a host without Node.
- One language means one set of tests, lint rules, and shared packages for the tools.
- The directory shows which tools belong together.

### Negative Consequences

- Node remains for the tools that depend on a JavaScript library, and for the linters that CI runs
  from `scripts/package.json`. The runtime is rarer, not gone.
- The first run after a change compiles the tool, which takes a few seconds with an empty cache.
- Go's regular expressions have no lookaround, so some text rules take more code than in TypeScript.
- Setup tools remain in the repository until they are used, which adds volume without ongoing value.
- The self-deleting setup tools take their tests with them, so the guarantee ends at the moment of use.

## Alternatives Considered

### TypeScript and Go side by side

This was the earlier form of this decision: TypeScript for text processing, Go for gates called from
`make`. The boundary did not hold. Tools of the same kind ended up in both languages, shared logic
could not be shared, and a contributor had to find out which runtime applied before editing.

### A separate Go module for scripts/

It would keep tool dependencies out of the application's `go.mod`. The tools use `pkg/`, so a separate
module would have to publish or copy it, and dependency updates would be done twice.

### Prebuilt binaries

They start about 0.1 seconds faster than `go run`. Keeping them current takes a build step, a cache
location, and cleanup, which is not worth it for tools that run once per command.

### Shell scripts

As the general choice, they need no toolchain, but they are fragile around word splitting and missing commands, and a gate
that inspects nothing is hard to test for.

### Plain JavaScript and Deno

Plain JavaScript needs no build step, but a mistyped field becomes an empty result instead of an error,
which is the silent failure this decision is about. Deno would add a runtime nobody else here uses.

### Python

It is present only for SQL linting and for resolving Python packages. General use would add a
runtime without a benefit over Go.

## Notes

- Tools by area: [`scripts/README.md`](../../scripts/README.md).
- Toolchain containers: [ADR-0083](0083-containerized-pinned-toolchain.md).
- Make as the entry point: [ADR-0085](0085-make-single-entrypoint.md).
- **Upstream deviations**: while this repository is distributed as a boilerplate, the setup scripts carry an argument for the split that does not transfer, recorded in [`docs/get-started/boilerplate-only-conventions.md`](../get-started/boilerplate-only-conventions.md). <!-- boilerplate-only:line -->
