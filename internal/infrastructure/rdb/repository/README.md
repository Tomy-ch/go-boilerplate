# Repository Implementation Guide

## Position of Repository in Onion Architecture

In Onion Architecture, Repository is the **central pattern that embodies the Dependency Inversion Principle (DIP)**.

```mermaid
flowchart TB
    subgraph "Domain Layer (inner)"
        RepoIF["Repository interface"]
        Entity["Domain Entity"]
    end
    subgraph "Infrastructure Layer (outer)"
        RepoImpl["Repository impl"]
        DAO["generated DAO"]
        DB["PostgreSQL"]
    end

    RepoImpl -. implements .-> RepoIF
    RepoImpl --> DAO --> DB
    RepoImpl --> Entity
```

### Core Role of Repository

|Principle|How Repository Achieves It|
|---|---|
|Dependency Inversion|Domain defines the interface, Infrastructure implements it|
|Aggregate Boundary Protection|Persistence is performed per Aggregate unit — what each write method must guarantee is decided by [data-access-pattern](../../../../docs/design/data-access-pattern.md) § Write side|
|Domain Purity|Domain has no knowledge of DB / SQL / frameworks|
|Invariant Validation|Entities are reconstructed only through Domain constructors|

### Responsibility Split with QueryService

Repository handles **Aggregate persistence (CRUD)**. Read-only queries for search and list retrieval are separated into [QueryService](../query_service/README.md).

|Aspect|Repository|QueryService|
|---|---|---|
|Purpose|Aggregate persistence|Usecase-specific search|
|Interface placement|Domain layer|Usecase layer|
|Typical return type|Domain entity or domain reference value|DTO (display projection)|
|Invariants|Enforced by the Domain constructor when rebuilding the aggregate|Not involved|
|Transactions|Controlled by Usecase (`tx.Manager`)|Principally read-only|

This separation allows Repository to focus on Aggregate integrity while delegating search performance optimization to QS.

A Repository may return a domain reference value for its own aggregate when the caller only needs
to identify a candidate or decide whether to load the aggregate. The reference carries only the
identity and state needed for that decision. Define its type and behavior in the aggregate's domain
package. Keep generated persistence models inside Infrastructure. A caller that needs to apply
aggregate behavior or make a change must obtain the full aggregate under the appropriate
transaction and lock.

> **Reference-master exception (return type / JOIN).** A Repository read MAY JOIN a *fixed reference
> master* (enum-like lookup data with no independent write lifecycle, reached by a mandatory
> uniquely-determined FK) and return a small read model carrying the resolved display value, rather
> than a full Domain Entity.
> <!-- 撤去後にこの箇所へ自分の例を置くための指針。
>      目的: 具体の JOIN と解決される表示値が無いと、どこまでが例外なのか読めない。
>      意義: 効くのは「参照マスタを必須 FK でたどること」で、返る型の小ささではない。
>      書き方: 集約の表が参照マスタを JOIN する形と、解決される表示値のフィールド名を挙げる。 -->
> <!-- sample-api:begin -->
> （サンプルでの例は `purchases` が `purchase_statuses` を JOIN し `StatusName` を返す形）
> <!-- sample-api:end -->
> This is
> still a single-Aggregate Repository read, not a cross-Aggregate QueryService. The criterion is the
> joined data's nature, not its Go modeling. See `docs/rules.md` § "Repository / QueryService Rules".

## Role

Repository is the layer that **implements the Domain persistence abstraction (Repository Interface) in Infrastructure**.

The responsibilities of this layer are limited to the following three:

1. Executing queries using the generated DAO
2. Converting DB Row → Domain entities
3. Normalizing DB errors

Repository **does not contain business logic**.

```mermaid
flowchart TB
    Usecase["Usecase"]
    Repo["Repository (Infra)"]
    DAO["generated DAO"]
    DB["Database"]

    Usecase --> Repo
    Repo --> DAO
    DAO --> DB
```

Repository is a layer that **only implements** the Repository Interface defined by the Domain.

## Architectural Position

Repository implementations are placed in the following location.

`internal/infrastructure/rdb/repository/<aggregate>/`

Example

```txt
repository/
 └ <aggregate>/
     └ <aggregate>_repository.go
```

The Repository Interface is **placed in the Domain layer**.

Location: `internal/domain/<aggregate>/<aggregate>_repository.go`

Infra **only implements** this interface.

## Repository Method Responsibilities

Repository methods perform only the following processing.

```mermaid
flowchart TB
    Query["Query"]
    DAO["generated DAO"]
    Row["Row"]
    Domain["Domain Entity"]
    Ret["return"]

    Query --> DAO
    DAO --> Row
    Row --> Domain
    Domain --> Ret
```

Repository does not perform the following:

- Business rules
- Aggregation processing
- DTO generation (exception: a small read model resolving a *reference-master* JOIN — see the
  Reference-master exception above)
- Usecase logic

These are the **responsibility of Usecase / Domain**.

## Using the generated DAO

Repository writes its queries in Go with the **DAO generated from the migrated schema**.

```go
q := query.Use(driver.Gorm(ctx, r.db))
rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>.find_by_<attribute>")).
    Where(q.<Entity>.<Attribute>.Eq(value)).
    Order(q.<Entity>.ID).
    Find()
```

After `make gen-query`, a renamed column fails to compile, and so does a value of the wrong Go type. The forms a query may take, and when
fixed SQL is allowed instead, are in [`../README.md`](../README.md) § dao.

The generated code is located at:

`internal/infrastructure/rdb/dao/gen`

## Row → Domain Conversion

The model the DAO returns is an **Infrastructure-only type**.

The generator applies the following type conversions:

- nullable → pointer type
- UUID → `pkg/uuid` type
- NUMERIC → `pkg/decimal` type

Therefore, in Repository, additional conversion processing is mostly unnecessary, and the generated types can be passed directly to the Domain constructor.

```go
entity, err := <aggregate>.New(
    row.ID,
    row.Field1,
    row.Field2,
    ...
)
```

Important rules

- Do not return generated models directly to upper layers
- Use Domain constructors
- Convert rows into the domain entities or domain reference values defined by the Repository contract
- When the conversion goes beyond a direct constructor call, or is reused by more than one method,
  extract it as an unexported helper named `rowToXxx` (single) / `rowsToXxx` (slice). Fixing the name
  keeps conversion readable apart from the fetch helpers around it.

## Keyset pagination

Write **one operation per ordering**, and add the cursor predicate on the ordering-key tuple only when there
is a cursor. GORM then sends a different statement for the first page and for "after the cursor". Do not write
one statement whose predicate is switched off by an empty cursor: its plan would depend on the input.

## Rebuilding an aggregate that owns a subordinate collection

An aggregate whose root owns a collection of subordinate entities is rebuilt from **two fixed
queries** — one for the root row, one for the subordinate rows — joined in Go, not from a single
JOIN. The query count stays fixed however many subordinate rows there are, so there is no N+1, and
the root row is not repeated once per subordinate row. Share the subordinate query across every
entry point that rebuilds that aggregate.

## Domain constructor error

If rebuilding a Domain entity from a stored row fails, the error is normalized with
`pgerror.NormalizeReconstructError`, which turns it into `apperror.ErrInternal`.

```go
entity, err := <aggregate>.New(...)
if err != nil {
    return nil, pgerror.NormalizeReconstructError(err)
}
```

Reason

- The stored data breaks a Domain invariant, through inconsistent data or a mistaken migration
- That is a server-side failure, so it must not reach the client as a validation error

See [`../pgerror/README.md`](../pgerror/README.md).

## About UUID

In this project, the DAO generator maps `uuid` columns to the `pkg/uuid` type used in Domain.

Therefore, explicit UUID conversion in Repository is generally unnecessary.

```go
row.ID // can be passed directly to Domain constructor
```

UUID generation, comparison, and auxiliary processing use the `pkg/uuid` wrapper.

## LIKE helper

Auxiliary processing such as LIKE search uses:

`internal/infrastructure/rdb/like`

Example

```go
escaped := like.EscapeForLike(keyword, like.DefaultLikeEscapeChar)
pattern := like.WrapContainsLikePattern(escaped)
```

Deleted state is decided in Go: add a condition only for the state that was asked for, and keep one
operation.

```go
if active != nil {
    if *active {
        out = append(out, q.<Entity>.DeletedAt.IsNull())
    } else {
        out = append(out, q.<Entity>.DeletedAt.IsNotNull())
    }
}
```

## About LIKE search

LIKE search can be implemented in Repository.

However, it must satisfy the following conditions.

- It is a simple search on a single field
- It does not include domain logic
- It uses the LIKE helper
- It remains within the responsibility of aggregate persistence

The following cases are separated into QueryService.

- Multi-field search
- Searches combining AND / OR
- Searches with relevance or scoring
- Complex filter + sort + paging
- Read-optimized searches for list screens

## DB Access (driver)

Repository accesses the DB through `driver.DatabaseDriver`.

```go
q := query.Use(driver.Gorm(ctx, r.db))
```

`driver.Gorm(ctx, db)` provides:

- Transparent DB / Tx switching (picks the tx in context if present)
- Context-based connection acquisition

SQL logging / tracing is applied transparently by the pgx query tracer wired at the driver
connection level (see `driver/README.md`), so Repository is designed to **not be aware of DB
connection state**.

## Error normalization

PostgreSQL errors are converted into `apperror` in:

`internal/infrastructure/rdb/pgerror`

```go
return pgerror.NormalizeError(err)
```

Main conversions

```mermaid
flowchart TB
    NoRows["gorm.ErrRecordNotFound"] --> NotFound["ErrNotFound"]
    Unique["unique violation"] --> Conflict["ErrConflict"]
    Conn["connection error"] --> Unavail["ErrUnavailable"]
    Others["others"] --> Internal["ErrInternal"]
```

## Transactions

Transaction boundaries are the responsibility of **Usecase**.

Repository starts every query, DAO and fixed SQL alike, from

```go
driver.Gorm(ctx, r.db)
```

which uses the transaction in `ctx` when there is one, and the pool otherwise.

## Observability (Tracing)

In the Infrastructure layer,

`observability.LayerTracer` is used.

```go
ctx, endSpan := r.tracer.Start(ctx)
defer endSpan()
```

Repository is responsible only for:

- span start
- span end

### About span name

Span names are uniformly assigned by LayerTracer, so it is not necessary to explicitly specify them in Repository.

### Design intention

- Ensure consistency of tracing
- Separation of responsibilities across layers
- Eliminate direct dependency on OpenTelemetry

## DI (Dependency Injection) mechanism (Repository)

Repository is created by **DI using Uber Fx**.  
In the Infrastructure layer, it implements the **Domain Repository Interface and provides it to the DI container**.

### Overall structure

Repository is registered with `fx.Provide` and injected into Usecase.

```mermaid
flowchart TB
    Module["InfrastructureModule"]
    Provide["fx.Provide(<aggregate>.New)"]
    Interface["<aggregate>.Repository (interface)"]
    Usecase["Usecase"]

    Module --> Provide
    Provide --> Interface
    Interface --> Usecase
```

### Role of internal/di/module/persistence.go

Persistence providers (repository / query_service / system_cqrs) are registered in
`persistenceModule`, which `InfrastructureModule()` composes.

```go
func persistenceModule() fx.Option {
    return fx.Module("persistence",
        fx.Module("repository",
            fx.Provide(
                <aggregate>.New,
            ),
        ),
    )
}
```

- `fx.Provide`
  - Registers Repository constructors
- Return value is **Domain interface type**
  - Example: `<aggregate>.Repository`

### Repository constructor design

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:       db,
        tracer:   tf.Infra(),
    }
}
```

Points:

- Return value is **interface (Domain definition)**
- All dependencies are received via arguments (no new)
- External dependencies such as DB / Tracer are confined to Infrastructure

### DI flow

```mermaid
flowchart TB
    Provide["fx.Provide(<aggregate>.New)"]
    Interface["<aggregate>.Repository (interface)"]
    Usecase["Usecase (dependency)"]

    Provide --> Interface
    Interface --> Usecase
```

On the Usecase side:

```go
type service struct {
    repo <aggregate>.Repository
}
```

is used to receive via interface.

### Why return interface

- Domain depends only on interface
- Infrastructure can be replaced (mock / alternative DB)
- Maintains dependency inversion of Onion Architecture

### Rules for AI / developers

- Repository constructor must be defined as `New`
- Return value must be interface (Domain definition)
- Exception: `useridentity` implements the authentication interfaces of the Usecase boundary (`internal/usecase/boundary/auth`), because its queries belong to the `repository` category of data access and the DAO can be used only under `rdb/` <!-- sample-api:line -->
- Do not new dependencies inside Repository
- Add DI registration to `internal/di/module/persistence.go` (`persistenceModule`)

## Repository structure

Repository implementation has the following dependencies.

- driver.DatabaseDriver is the DB access entry point normally used by Repository.
  - SQL log output
  - trace integration
  - transparent DB / Tx switching
  are provided.

- observability.TracerFactory is a factory to generate LayerTracer.
  - Repository uses tracer for Infra layer

```go
type repository struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}
```

constructor

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:       db,
        tracer:   tf.Infra(),
    }
}
```

## Test strategy

Repository tests are implemented as **Infrastructure Integration Tests**.

Because Repository includes correctness of SQL execution as responsibility,  
it is verified using an actual DB **without using mocks**.

The structure under test is as follows.

```mermaid
flowchart TB
    Repo["Repository"]
    DAO["generated DAO"]
    Driver["driver"]
    PG["PostgreSQL"]

    Repo --> DAO
    DAO --> Driver
    Driver --> PG
```

This entire layer is tested using a **real DB**.

### Purpose of tests

Repository tests verify the following.

- SQL queries are executed correctly
- Row → Domain conversion is correct
- Domain constructor errors while rebuilding a stored row become `apperror.ErrInternal`
- PostgreSQL errors are normalized by `pgerror.NormalizeError`
- Pagination (limit / offset) works correctly

Repository tests **do not aim to verify Domain logic**.

### Test execution environment

Repository tests initialize DB using `testkit`.

```go
db := testkit.NewTestDB(t)
```

This function provides:

- `NewTestDB`: shared test DB connection (`driver.DatabaseDriver`), passed directly to the Repository constructor

### Transaction tests

Each test is executed **within a transaction**.

```go
txm := testkit.NewTestTransactionRunner(t)

txm.WithinTx(func(ctx context.Context) {
    // test logic
})
```

Internal behavior

```mermaid
flowchart TB
    Begin["BEGIN"]
    Test["test"]
    Rollback["ROLLBACK"]

    Begin --> Test
    Test --> Rollback
```

This ensures:

- DB state is not polluted
- Test independence is maintained

### Rows a test needs

A test creates the rows it depends on through the generated DAO, not through SQL text. When tests of two or more packages create
rows of the same table, the function lives in `repository/<aggregate>/<aggregate>fixture`:

```go
id := <aggregate>fixture.Insert<Aggregate>(ctx, t, testDB, <aggregate>fixture.<Aggregate>{Name: "the value this test is about"})
```

- Set only the fields the test is about. The function fills the others with values that satisfy the constraints, and
  `created_at` and `updated_at` with the time of the transaction.
- A field for which zero is a valid value, such as an amount, stays zero.
- Each function has a test that gives every column a different value and compares the row with literals. The fixture and the
  repository share the generated model, so a mix-up of two columns in the fixture would otherwise go unnoticed.
- A row that is invalid on purpose is the subject of its test. Create it there, through the DAO.

For what the DAO cannot express, such as a setting or a savepoint, use [testkit](../testkit/README.md).

### Parallel execution

Repository tests can use `t.Parallel()` to execute tests in parallel.

However, the transaction manager provided by `testkit.NewTestTransactionRunner(t)`  
**serializes transaction execution** internally.

Therefore, the execution model is as follows.

```mermaid
flowchart TB
    Parallel["test execution (parallel)"]
    Serial["transaction (serialized)"]

    Parallel --> Serial
```

Each test runs inside `WithinTx`

```mermaid
flowchart TB
    Begin["BEGIN"]
    Test["test"]
    Rollback["ROLLBACK"]

    Begin --> Test
    Test --> Rollback
```

By serializing transactions, even if multiple tests run simultaneously,  
DB state conflicts and interference between tests are prevented.

### Domain error verification

Repository uses Domain constructor for Row → Domain conversion.

Therefore, if **invalid data exists in DB**,  
the constructor fails, and `pgerror.NormalizeReconstructError` turns the error into `ErrInternal`.

Tests verify this as well.

```go
require.ErrorIs(t, err, apperror.ErrInternal)
require.NotErrorIs(t, err, <aggregate>.ErrInvalid<Field>)
```

This verifies the following cases.

```mermaid
flowchart TB
    A["DB data inconsistency"]
    B["migration mistake"]
    C["Domain invariant violation"]
```

### Test error normalization

DB errors are converted to `apperror` by `pgerror.NormalizeError`.

Example

```mermaid
flowchart TB
    NoRows["gorm.ErrRecordNotFound"] --> NotFound["ErrNotFound"]
    Unique["unique violation"] --> Conflict["ErrConflict"]
    Conn["connection error"] --> Unavail["ErrUnavailable"]
    Others["others"] --> Internal["ErrInternal"]
```

Repository tests verify **normalized results** such as:

- `ErrConflict`
- `ErrNotFound`

## Repository Anti-Patterns

There are **common incorrect implementation patterns** in the Repository layer.  
These break architectural boundaries, so they **must not be implemented**.

### 1. Writing business logic

Repository is a **persistence layer**.  
Business rules must not be written.

NG example

```go
func (r *repository) Create(ctx context.Context, entity *<aggregate>.<Aggregate>) error {
    if entity.IsPremium() {
        // ❌ business rule
    }
}
```

Correct responsibility

```mermaid
flowchart TB
    Repo["Repository"]
    Query["Query execution"]
    Map["Row → Domain conversion"]
    Err["Error normalization"]

    Repo --> Query
    Repo --> Map
    Repo --> Err
```

Business rules are the responsibility of **Domain / Usecase layer**.

### 2. Creating DTO

Repository **does not create DTO**.

NG example

```go
return <Aggregate>DTO{
    Name: row.Name,
}
```

Repository returns Domain entities for aggregate reads and domain reference values for candidate checks.

```go
return <aggregate>.New(...)
```

DTO conversion is the responsibility of **Usecase / Presenter layer**.

### 3. Returning a generated model as-is

A generated model is an **Infrastructure-only type**.

NG example

```go
return rows
```

Always convert to Domain.

```go
entity, err := <aggregate>.New(...)
```

Reason: **Do not leak generated models to upper layers**

### 4. Writing QueryService

Repository is a **persistence abstraction at aggregate level**.

Therefore, the following processing can be included in Repository.

- Simple conditional filtering
- Count retrieval (COUNT)
- Retrieval by ID / foreign key
- Simple filtering within aggregate responsibility

Example

```go
CountByActive(ctx context.Context, active *bool)
```

On the other hand, the following **search-specific APIs** must not be implemented in Repository.

- Full-text search
- Complex searches across multiple conditions
- Aggregation / ranking
- UI-dependent searches
- Read-optimized searches for list screens

These are separated as `QueryService` in another layer.

### 5. Starting transaction

Repository **does not manage transaction boundaries**.

NG example

```go
tx, _ := db.Begin()
```

Transaction management is the responsibility of **Usecase**.

Repository starts every query, DAO and fixed SQL alike, from

```go
driver.Gorm(ctx, r.db)
```

which uses the transaction in `ctx` when there is one.

### 6. Referencing Controller type

Repository **does not depend on HTTP layer**.

NG example

```go
func (r *repository) Create(ctx *echo.Context)
```

Repository is implemented as a **pure Go interface**.

```go
func (r *repository) Create(ctx context.Context, entity *<aggregate>.<Aggregate>)
```

### 7. Defining Domain interface in Infra

Repository Interface is **defined in Domain layer**.

NG example

`internal/infrastructure/repository/<aggregate>_repository_interface.go`

Correct placement

`internal/domain/<aggregate>/<aggregate>_repository.go`

Infra **only implements Domain Interface**.

## Do / Don't

### Do

- Use the generated DAO
- Convert Row → Domain
- Rely on the generated model for nullable → pointer conversion
- Use pgerror.NormalizeError (and NormalizeExecResult for INSERT/UPDATE affected-rows → NotFound)
- Use LIKE helper

### Don't

- Define Domain interface in Infra
- Return generated models to upper layers
- Write business logic
- Reference Controller type
- Write QueryService

## Implementation example

```go
package <aggregate>

type repository struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}

// New is the constructor of Repository.
// All dependencies are injected from outside.
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:     db,
        tracer: tf.Infra(),
    }
}

// FindByActive retrieves entities based on active state.
// The condition is built in Go, so one operation covers every state.
func (r *repository) FindByActive(ctx context.Context, active *bool, limit, offset int32) (<aggregate>.<Aggregate>s, error) {
    ctx, endSpan := r.tracer.Start(ctx)
    defer endSpan()

    // GORM leaves LIMIT / OFFSET out for a negative value, so reject it first.
    if err := checkPage(ctx, limit, offset); err != nil {
        return nil, err
    }

    q := query.Use(driver.Gorm(ctx, r.db))
    rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>.find_by_active")).
        Where(activeConditions(q, active)...).
        Order(q.<Entity>.CreatedAt.Desc(), q.<Entity>.ID.Desc()).
        Limit(int(limit)).
        Offset(int(offset)).
        Find()
    if err != nil {
        return nil, pgerror.NormalizeError(err)
    }

    return rowsTo<Aggregate>s(rows)
}

// activeConditions returns no condition when active is nil.
func activeConditions(q *query.Query, active *bool) []gen.Condition {
    var out []gen.Condition
    if active != nil {
        if *active {
            out = append(out, q.<Entity>.DeletedAt.IsNull())
        } else {
            out = append(out, q.<Entity>.DeletedAt.IsNotNull())
        }
    }
    return out
}

// rowTo<Aggregate> rebuilds one Domain entity. Every method that reads a row shares it.
// The generated model already maps nullable → pointer and UUID → pkg/uuid.
func rowTo<Aggregate>(row *model.<Entity>) (*<aggregate>.<Aggregate>, error) {
    entity, err := <aggregate>.New(
        row.ID,
        row.Field1,
        // ...
    )
    if err != nil {
        return nil, pgerror.NormalizeReconstructError(err)
    }
    return entity, nil
}

func rowsTo<Aggregate>s(rows []*model.<Entity>) (<aggregate>.<Aggregate>s, error) {
    entities := make(<aggregate>.<Aggregate>s, len(rows))
    for i, row := range rows {
        entity, err := rowTo<Aggregate>(row)
        if err != nil {
            return nil, err
        }
        entities[i] = entity
    }
    return entities, nil
}
```
