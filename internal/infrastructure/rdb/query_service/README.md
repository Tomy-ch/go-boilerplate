# Query Service Implementation Guide

## Position of Query Service in Onion Architecture

In Onion Architecture, persistence abstractions are defined as **Repository interfaces** in the Domain layer. Repository handles per-Aggregate CRUD and guards Domain invariants.

Query Service (QS), on the other hand, is an **intentional exception to this principle**.

```mermaid
flowchart TB
    subgraph "Domain Layer"
        RepoIF["Repository interface"]
    end
    subgraph "Usecase Layer"
        QSIF["QueryService interface"]
    end
    subgraph "Infrastructure Layer"
        RepoImpl["Repository impl"]
        QSImpl["QueryService impl"]
    end

    RepoImpl -. implements .-> RepoIF
    QSImpl -. implements .-> QSIF
```

### Why QS Interface Lives in Usecase, Not Domain

|Aspect|Repository|Query Service|
|---|---|---|
|Concern|Aggregate persistence|Usecase-specific search|
|Granularity|Per Aggregate|Per screen / API response|
|Return type|Domain Entity|DTO (display projection)|
|Invariants|Guaranteed by Domain|Not involved|
|Interface placement|Domain layer|Usecase layer|

QS returns **projections that a usecase needs, not complete Aggregate reconstructions**. This is a Usecase concern, not a Domain concern, so the interface is placed in the Usecase layer (`internal/usecase/<aggregate>/query`).

> **Note (Repository may also return a small read model).** The "Return type = DTO" row above is the
> *typical* split, not an absolute — a Repository read that JOINs a *fixed reference master* may
> return a small read model with the resolved display value and still be a single-Aggregate
> Repository read (not a QS).
> <!-- 撤去後にこの箇所へ自分の例を置くための指針。
>      目的: どの表からどの表への JOIN かが見えないと、例外の範囲が伝わらない。
>      意義: 効くのは「参照マスタであること」で、JOIN の向きや表の数ではない。
>      書き方: 集約の表 → 参照マスタの表、を矢印 1 本で示す。 -->
> <!-- sample-api:begin -->
> （サンプルでの例は `purchases` → `purchase_statuses`）
> <!-- sample-api:end -->
> What moves a read to QS is crossing
> *independent* Aggregates / a derived projection, not merely returning a non-Entity. See
> `docs/rules.md` § "Repository / QueryService Rules".

### Relationship to CQRS

Introducing QS is a **lightweight CQRS (Command Query Responsibility Segregation)** approach.

- **Command (write)**: Goes through Repository, guarding Domain Entity invariants
- **Query (read)**: Goes through QS, executing performance-optimized search queries directly

This is not full CQRS (separate DB / event sourcing), but a **practical design that separates read/write responsibilities on the same DB**.

### When to Use QS Over Repository

Consider QS instead of Repository when:

- Searches requiring multi-table JOINs
- Paginated list retrieval
- Full-text or keyword search
- Queries requiring aggregation or grouping
- Reads whose natural shape is a projection wasteful to reconstruct as a full Aggregate
  (a few columns from a heavy Aggregate, or a joined view)

Conversely, **simple single-Aggregate reads stay in Repository** — fetch by ID, and simple
filter / list / count by the Aggregate's own attributes (including an unfiltered full list such
as `SELECT * FROM <table> ORDER BY ...`). Returning many rows, or mapping the result to a
response DTO, does **not** by itself move a read to QS — only crossing Aggregates or the
query-complexity cases above do. See
[`docs/rules.md`](../../../../docs/rules.md) § "Repository / QueryService Rules".

## Role

Query Service is a layer that provides **read-only queries such as search and list retrieval**.

```mermaid
flowchart TB
    Controller --> Usecase --> QS["QueryService"] --> DAO["generated DAO"] --> DB["Database"]
```

The responsibilities of Query Service are as follows:

1. Execute SQL search
2. Convert Row → Domain Entity / DTO
3. Normalize DB errors

Query Service **does not contain business logic.**

## Architecture Position

QueryService implementations are placed in the following location.

`internal/infrastructure/rdb/query_service/<aggregate>/`

Example

```txt
query_service/
 └ <aggregate>/
     └ <aggregate>_query_service.go
```

QueryService interfaces are placed in the **Usecase layer**.

`internal/usecase/<aggregate>/query`

Example

```txt
internal/usecase/<aggregate>/query/<aggregate>_query_service.go
```

Infrastructure **only implements this interface**.

## QueryService Responsibilities

QueryService is responsible for **search-specific data retrieval**.

```mermaid
flowchart TB
    Query --> DAO["generated DAO"] --> Row --> Domain["Domain Entity or DTO"] --> Ret["return"]
```

QueryService does not perform the following:

- Business rules
- Usecase logic
- Controller processing
- Transaction management

## Using the generated DAO

QueryService writes its queries in Go with the **generated DAO**.

```go
q := query.Use(driver.Gorm(ctx, s.db))
rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>.search")).
    Where(activeConditions(q, filter.Active)...).
    Where(keywordConditions(q, filter.Keywords)...).
    Find()
```

The forms a query may take, how to read joined columns, and when fixed SQL is allowed instead are in
[`../README.md`](../README.md) § dao.

## Building Search Conditions

Write one operation, and add in Go only the conditions the search asks for (active / deleted / keywords). Do
not send a predicate for a filter that is absent.

Reasons:

- The whole search reads in one place
- PostgreSQL plans each statement with only the conditions that apply

## LIKE Search Helper

For keyword search, use helpers from `internal/infrastructure/rdb/like`.

Example

```go
escaped := like.EscapeForLike(keyword, like.DefaultLikeEscapeChar)
pattern := like.WrapContainsLikePattern(escaped)
```

Purpose:

- Prevent LIKE injection
- Standardize search patterns

Keyword search is executed with OR conditions (ILIKE ANY).

## Deleted State Control

Filter by deleted state in Go, and add a condition only for the state that was asked for.

```go
if filter.Active != nil {
    if *filter.Active {
        out = append(out, q.<Entity>.DeletedAt.IsNull())
    } else {
        out = append(out, q.<Entity>.DeletedAt.IsNotNull())
    }
}
```

## Row → Return Type Conversion

The model the DAO returns, and a struct that receives joined columns, are **Infrastructure-specific types**.

The generator applies the following type conversions to the model:

- nullable → pointer type
- UUID → `pkg/uuid` type
- NUMERIC → `pkg/decimal` type

Therefore, QueryService can pass generated types directly to Domain constructors or DTOs with minimal additional conversion.

```go
u, err := <aggregate>.New(
    row.ID,
    row.Field1,
    row.Field2,
    ...
)
```

Important rules:

- Do not return a generated model or a row struct directly to upper layers
- Convert to Domain Entity or DTO

## About UUID

In this project, the DAO generator maps `uuid` columns to the `pkg/uuid` type used in Domain.

Therefore, explicit UUID conversion in QueryService is generally unnecessary.

```go
row.ID // usable as-is
```

Use the `pkg/uuid` wrapper for UUID generation, comparison, and helper operations.

## About Nullable

Nullable values are pointer types in the generated model.

Therefore, additional conversion in QueryService is unnecessary.

```go
row.OptionalText  // *string
row.DeletedAt     // *time.Time
```

## DB Access (driver)

QueryService accesses the DB through `driver.DatabaseDriver`.

```go
q := query.Use(driver.Gorm(ctx, s.db))
```

`driver.Gorm(ctx, db)` provides:

- Transparent switching between DB / Tx (picks the tx in context if present)
- Context-based connection retrieval

SQL logging / tracing is applied transparently by the pgx query tracer wired at the driver
connection level (see `driver/README.md`), so QueryService is designed to **not be aware of DB
connection state**.

## Error Normalization

PostgreSQL errors are normalized in `internal/infrastructure/rdb/pgerror`.

```go
return pgerror.NormalizeError(err)
```

Main mappings:

```mermaid
flowchart TB
    A["gorm.ErrRecordNotFound"] --> B["ErrNotFound"]
    C["unique violation"] --> D["ErrConflict"]
    E["connection error"] --> F["ErrUnavailable"]
    G["others"] --> H["ErrInternal"]
```

## Observability (Tracing)

QueryService uses:

`observability.LayerTracer`

```go
ctx, endSpan := s.tracer.Start(ctx)
defer endSpan()
```

QueryService is responsible only for:

- span start
- span end

### About span name

Span names are uniformly assigned by LayerTracer, so QueryService does not need to explicitly specify them.

### Design Intent

- Ensure tracing consistency
- Separate responsibilities across layers
- Eliminate direct dependency on OpenTelemetry

## DI (Dependency Injection) Mechanism (Query Service)

Query Service is created using **DI with Uber Fx**.  
Like Repository, it is implemented in the Infrastructure layer and injected into the Usecase layer interface.

### Overall Structure

Query Service is registered via `fx.Provide` and injected into Usecase.

```mermaid
flowchart TB
    Module["InfrastructureModule"]
    Provide["fx.Provide(<aggregate>qs.New)"]
    IF["query.<Aggregate>QueryService (interface)"]
    Usecase["Usecase"]

    Module --> Provide --> IF --> Usecase
```

### Role of internal/di/module/persistence.go

Persistence providers (repository / query_service / system_cqrs) are registered in
`persistenceModule`, which `InfrastructureModule()` composes.

```go
func persistenceModule() fx.Option {
    return fx.Module("persistence",
        fx.Module("query_service",
            fx.Provide(
                <aggregate>qs.New,
            ),
        ),
    )
}
```

- `fx.Provide`
  - Registers the Query Service constructor
- Return value is the **interface defined in the Usecase layer**
  - Example: `query.<Aggregate>QueryService`

### Query Service Constructor Design

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) query.<Aggregate>QueryService {
    return &service{
        db:     db,
        tracer: tf.Infra(),
    }
}
```

Key points:

- Return value must be an **interface (Usecase definition)**
- All dependencies must be received as arguments (new is prohibited)
- External dependencies such as DB / Tracer are confined to Infrastructure

### DI Flow

```mermaid
flowchart TB
    Provide["fx.Provide(<aggregate>qs.New)"]
    IF["query.<Aggregate>QueryService"]
    Usecase["Usecase (dependency)"]

    Provide --> IF --> Usecase
```

On the Usecase side:

```go
type service struct {
    qs query.<Aggregate>QueryService
}
```

is used to receive via interface.

### Difference from Repository (DI perspective)

||Repository|Query Service|
|---|---|---|
|interface definition location|domain|usecase|
|return type|domain.Repository|query.QueryService|
|purpose|persistence|search|

### Why return Usecase interface

- Query is a Usecase concern (per usecase)
- Not placed in Domain because it is not aggregate-based
- Allows flexible handling of search specification changes

### Rules for AI / Developers

- Query Service constructor must always be defined as `New`
- Return value must be the Usecase interface
- Do not new dependencies inside Query Service
- Register DI in `internal/di/module/persistence.go` (`persistenceModule`)

## QueryService Structure

QueryService has the following dependencies.

```go
type service struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}
```

constructor

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) query.<Aggregate>QueryService {
    return &service{
        db:     db,
        tracer: tf.Infra(),
    }
}
```

## Difference from Repository

Repository and QueryService have different roles.

||Repository|QueryService|
|---|---|---|
|purpose|Aggregate persistence|search|
|operation|CRUD|search|
|responsibility|Aggregate unit|search-specific|
|placement|domain interface|usecase interface|

## Anti-Patterns

### 1. Writing search in Repository

Search processing should be implemented in QueryService, not Repository.

However, the following simple filters are allowed in Repository:

- Retrieval by ID / foreign key
- Simple condition filtering
- Count retrieval (COUNT)

More complex searches (multiple conditions, full-text search, etc.) should be implemented in QueryService.

### 2. Writing business logic

QueryService is **data retrieval only**.

NG

```go
if entity.IsPremium() {
}
```

### 3. Returning a generated model or a row struct

NG

```go
return rows
```

Always convert to a Domain Entity or DTO.

## Implementation Example

```go
// service is the implementation of QueryService.
// It is responsible for DB access and tracing.
type service struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}

// New is the constructor for QueryService.
// All dependencies are injected externally; no new is performed internally.
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>query.<Aggregate>QueryService {
    return &service{
        db:     db,
        tracer: tf.Infra(),
    }
}

// FindByFilter searches based on keywords and deleted state.
// The conditions are built in Go, so one operation covers every combination.
func (s *service) FindByFilter(ctx context.Context, filter *<aggregate>query.<Aggregate>SearchFilter, limit, offset int32) (<aggregate>query.<Aggregate>SearchResults, error) {
    ctx, endSpan := s.tracer.Start(ctx)
    defer endSpan()

    // GORM leaves LIMIT / OFFSET out for a negative value, so reject it first.
    if err := checkPage(ctx, limit, offset); err != nil {
        return nil, err
    }

    q := query.Use(driver.Gorm(ctx, s.db))
    rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>_search.find_by_filter")).
        Where(activeConditions(q, filter.Active)...).
        Where(keywordConditions(q, filter.Keywords)...).
        Order(q.<Entity>.CreatedAt.Desc(), q.<Entity>.ID.Desc()).
        Limit(int(limit)).
        Offset(int(offset)).
        Find()
    if err != nil {
        return nil, pgerror.NormalizeError(err)
    }

    // Row → DTO conversion
    results := make(<aggregate>query.<Aggregate>SearchResults, len(rows))
    for i, row := range rows {
        results[i] = &<aggregate>query.<Aggregate>SearchResult{
            // Field: row.Field,
            // ...
        }
    }

    return results, nil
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

// keywordConditions returns no condition when there is no keyword.
// ILikeAny matches no row for an empty list, so it must be left out rather than given one.
func keywordConditions(q *query.Query, keywords []string) []gen.Condition {
    var out []gen.Condition
    if len(keywords) > 0 {
        out = append(out, daoexpr.ILikeAny(q.<Entity>.<TextColumn>, buildLikeTokens(keywords)))
    }
    return out
}

// buildLikeTokens converts keywords into LIKE patterns.
func buildLikeTokens(keywords []string) []string {
    tokens := make([]string, len(keywords))
    for i, kw := range keywords {
        escaped := like.EscapeForLike(kw, like.DefaultLikeEscapeChar)
        tokens[i] = like.WrapContainsLikePattern(escaped)
    }
    return tokens
}
```
