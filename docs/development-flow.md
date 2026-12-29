# Development Workflow

This document describes the **standard development workflow** used in this project.

These workflows exist to maintain architectural consistency and ensure that  
generated code is always synchronized with source definitions.

## API Change Flow

When modifying API endpoints, you **must follow** the steps below.

### API Change Steps

1. Update the OpenAPI definition in `openapi/`  
2. Regenerate API code  
3. Implement or update the handler  
4. Implement or update the usecase logic  

```mermaid
flowchart TB
    OpenAPI --> Gen["Code generation"] --> Handler --> Usecase
```

### Notes for API Changes

- OpenAPI is the **single source of truth for API contracts**
- Generated files **must not be edited manually**

## Database Change Flow

Database changes must follow a strict sequence to maintain  
consistency between SQL and generated code.

### Database Change Steps

1. Create a new migration file  
2. Regenerate the models and the DAO (`make gen-query`)  
3. Add or update the queries in Infrastructure if needed  
4. Update usecase if needed  

```mermaid
flowchart TB
    Migration --> Gen["DAO generation"] --> Query["Query update (Infrastructure)"] --> Usecase["Usecase update"]
```

### Notes for Database Changes

- SQL migrations are the **contract for the schema**
- A fixed SQL constant and its `fixed_sql.yaml` entry are the **contract for a statement that neither the DAO nor `daoexpr` can express, or that they would change in a way that matters**
- The generated models and DAO **must not be edited manually**

## Business Logic Change Flow

When changing application behavior, follow this typical order:

### Business Logic Change Steps

1. Update usecase logic  
2. Update domain logic if necessary  
3. Update repository interface if data access changes  

```mermaid
flowchart TB
    Usecase --> Domain --> RepoIF["Repository Interface"]
```

If there are no changes to external integrations or database logic,  
Infrastructure changes are **often unnecessary**.

## Code Generation

This project uses code generation for both API and database access.

## API Code Generation

```sh
make gen-api
```

Generates server interfaces and type definitions from the OpenAPI specification.

## Database Code Generation

```sh
make gen-query
```

Generates the GORM Gen models and DAO, the schema dump (`database/gen/schema.gen.sql`), and the schema page
(`docs/db-schema/index.html`) from the migrations. Commit all of them.

## Rules for Generated Code

Generated files are **not intended to be edited manually**.

Rules:

- Do not modify generated files
- Always regenerate after changing source definitions
- CI may validate consistency of generated code

If you need to modify generated behavior,  
**change the source definitions instead**.

Examples:

|Generated Code|Source|
|---|---|
|API server code|OpenAPI specification|
|Models and DAO|SQL migrations|

## Typical Feature Development Flow

A typical feature development proceeds in the following order:

1. Define API (OpenAPI)
2. Implement usecase
3. Implement repository if needed
4. Implement handler
5. Add tests

This order ensures consistency between:

- API contracts
- Domain logic

## CI and Structural Safety

CI plays a role in maintaining architectural integrity.

Typical checks:

- Code generation consistency
- Lint checks
- Build validation

These mechanisms prevent architectural violations and ensure reproducibility.

## AI-assisted Development

The flows above are **normally executed with an AI assistant**. That is the standard path of this
repository, and the reusable procedures are codified as skills under `.claude/skills/` (with their
`.codex/skills/` counterparts) rather than as prose a reader has to re-derive each time — scaffolding
a layer, reviewing a change, committing, opening a pull request, and validating a spec each have one.

Running the same flow by hand remains possible and is not forbidden. It is a compatibility path: the
steps are the ones documented here, but the skill that would otherwise drive them is not available to
you, and no equivalent manual tooling is maintained alongside it. See
[ADR-0007 (agents-md-operational-contract)](adr/0007-agents-md-operational-contract.md).

The workflow itself is unconditional either way. Code produced with AI assistance must comply with:

- OpenAPI-first workflow
- SQL-defined schema with generated, typed data access
- Layer separation rules

Before generating code, AI agents must refer to:

- `architecture.md`
- `rules.md`

Where a flow's outcome is mechanically decidable — generated-artifact drift, layer imports, lint,
tests — the check in `## CI and Structural Safety` decides it, not the agent's account of what it
did.

## Summary

This development workflow ensures:

- Consistent API contracts
- Safe database migrations
- Predictable code generation
- Architectural integrity
