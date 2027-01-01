# RDB Infrastructure Guide (`internal/infrastructure/rdb`)

## Role

`internal/infrastructure/rdb` is an **Infrastructure subsystem for using RDB (PostgreSQL)**.

This directory has the following responsibilities.

- Connection management to PostgreSQL
- SQL execution (GORM Gen DAO)
- Repository / QueryService implementation
- SQL execution logging and tracing (Observability)
- PostgreSQL error normalization
- Conversion between DB nullable types and Go types

Domain / Usecase can use **data persistence and querying without being aware of RDB implementation details**.

## RDB Architecture

This directory is composed of the following layered structure.

```mermaid
flowchart TB
    Usecase --> Repo["Repository / QueryService"] --> Driver["driver (+ pgx query tracer)"] --> DB["PostgreSQL"]
```

The responsibilities of each layer are as follows.

|Layer|Role|
|---|---|
|Repository|Aggregate persistence (implementation of Domain Repository Interface)|
|QueryService|Provides search-specific queries (implementation of Usecase Interface)|
|CommandService|Multi-aggregate atomic writes (write-side counterpart of QueryService)|
|driver|DB connection / transaction management, and SQL logging / tracing via a pgx query tracer|
|PostgreSQL|Actual DB|

The following exist as supporting components.

|Component|Role|
|---|---|
|dao|GORM Gen models and DAOs generated from the tables|
|daoexpr|PostgreSQL expressions that the DAO does not have|
|like|Escaping and patterns for LIKE / ILIKE searches|
|pgerror|PostgreSQL error → application error conversion|
|metrics|Connection pool + query duration/error statistics as Prometheus metrics|
|system_cqrs|System operational queries (health check, etc.)|
|testkit|RDB test utilities (real DB + rollback)|

## Directory Structure

The data-access directories are a closed set of four — `repository/`, `query_service/`,
`command_service/`, `system_cqrs/` — one for each construct in
[data-access-pattern](../../../docs/design/data-access-pattern.md#2-the-four-constructs). A fifth is a design
decision, and it starts there.

The rest are what those four need: `driver/` for connections, transactions and the pgx tracer,
`dao/gen/` for generated code, `dao/generator/` for its generator, `daoexpr/` for the expressions it lacks, `like/` for LIKE search patterns, `pgerror/` for normalizing PostgreSQL errors, `metrics/` for pool and
query instrumentation, and `testkit/` for the test harness.

## Repository

Repository is the layer that **implements the Domain Repository Interface**.

Main responsibilities

- DAO query execution
- Convert rows to Domain entities or domain reference values
- DB error normalization

Important: **Repository does not contain business logic**

See details below.

[repository directory README](repository/README.md)

## QueryService

QueryService is the layer that **provides read-only queries such as search and listing**.

While Repository handles Aggregate persistence,  
QueryService is specialized for search use cases.

Main responsibilities

- Execute search queries
- Convert Row → Domain / DTO
- Normalize DB errors

Important: **Search must be implemented in QueryService, not Repository**

See details below.

[query_service directory README](query_service/README.md)

## like

`like` builds the patterns for `LIKE` / `ILIKE` searches. Escape the keyword first, then build the pattern:

```go
escaped := like.EscapeForLike(keyword, like.DefaultLikeEscapeChar)
pattern := like.WrapContainsLikePattern(escaped)
```

`EscapeForLike` escapes `%`, `_` and the escape character itself, so a keyword that contains them matches as plain text.

|Function|Match|Result|
|---|---|---|
|`WrapPrefixLikePattern`|Prefix|`token%`|
|`WrapSuffixLikePattern`|Suffix|`%token`|
|`WrapContainsLikePattern`|Partial|`%token%`|

## dao

`dao/gen/` holds the GORM Gen models and DAOs that Repository, QueryService,
CommandService and `system_cqrs` write their queries with.

|Directory|Tables|
|---|---|
|`dao/gen/system/`|The ones idempotency, the outbox and realtime delivery use: `idempotency_keys`, `outbox`, `realtime_stream_sequences`|
|`dao/gen/app/`|Every other table. A table added by a migration appears here without further setup|

The two are separate so that removing every application table leaves `dao/gen/system/` building as it is.

`make gen-dao` rebuilds both from the migrations: every table of the default schema (`public`) except
`schema_migrations`. It builds the generated model and query packages in a temporary directory before replacing
`dao/gen/` as a whole. If generation or compilation fails, the previous output stays in place.
If the command is killed while it swaps the directories, restore
`dao/gen/` with `git restore` and delete any `dao/tmp-*` that is left. Keep hand-written files out of `dao/gen/`.

The command fails on a column whose type `dao/generator/` does not map yet: add the type to `checkTypes`, and to `pgDataTypes`
when the generator's own choice would lose the value. It also fails on two tables that would get the same Go name, such
as `item` and `items`, or on a table whose Go name is reserved by the query package, such as `transactions`.
When a generated association name clashes with a column, another association, or a name
reserved by the model or DAO, the generator adds the foreign key's column names to the association name.
This also resolves clashes between the association type and another association's `Tx` type for the same table and relation kind.

Two properties of the generated models matter to a write:

- A column default in the database is used only when the column is left out with `Omit`. Otherwise the Go zero value is
  written, so that an explicit zero is never replaced by the default. Identity columns are the exception: a zero is left
  out, and the database assigns the value.
- `created_at` and `updated_at` are not filled in by GORM.

`make go-dao-typecheck-ci` checks how the DAO is used. Only packages under `internal/infrastructure/rdb/` may import GORM
or the DAO, which golangci-lint checks. On top of the forms the tool allows, code that uses the DAO follows these rules:

- Pass `WithContext` a context named on the spot with `driver.WithQueryName` and a constant name. A subquery needs no name.
- Before `Create`, treat each column that has a database default in one of two ways: set it in the literal of the row, or leave
  it out with the one `Omit`. A row held in a variable keeps the literal it was declared with: do not reassign it or put it in another
  variable or a composite literal. For a slice of rows, to set such a column, write
  `rows := make([]*model.X, n)`, set every element at one place before the `Create` with such a literal
  (`rows[i] = &model.X{...}`), and use `rows` nowhere else; otherwise leave them all out with `Omit`. The tool does not check that every element is set.
- **A Repository must stay within its Domain aggregate at every step**, including filters, joins and
  associations whose values never reach the result. Review each step against the Domain model.
  Only QueryService, CommandService and `system_cqrs` may cross aggregates within their
  [respective responsibilities](../../../docs/design/data-access-pattern.md).
  [ADR-0027](../../../docs/adr/0027-gorm-gen-dao.md) separates schema relationships from ownership.
- Use generated read-only associations with `Preload` or, for a path of single rows, `Joins`.
  Pass successive fields to `daoexpr.RelationPath` for a longer path. For `Preload`, apply `On`
  and `Order` to the resulting path using the final table's columns. Finish with `Find` or `Take`.
  For a filtered `Joins`, call it immediately after `WithContext` and apply `On` to the first
  relation in the call. Use a direct relation and compare its columns with values using
  `Eq`, `Neq`, `Lt`, `Lte`, `Gt`, or `Gte`. GORM Gen can drop other predicates, put a join
  condition in the parent query's `WHERE`, or use the wrong alias for a nested column.
  Use `Preload` for other association filters.
  The checker verifies that the tables connect. It cannot determine aggregate ownership.
  For `Joins`, GORM joins the association names and each selected column name with `__` to form
  a result column alias. Use `Preload` if any alias along the path would exceed PostgreSQL's 63-byte
  limit, a joined column name contains `__`, or GORM would look up the alias as a root column.
  GORM checks root column names before interpreting `__` as a relationship separator.
- **Use the generated model for a row or association the caller needs as a whole.** If a caller uses
  only a few fields of an inexpensive row, read the generated row and map the fields the caller
  uses at the boundary. Load only the associations the operation needs.
- **Use a custom scan struct only when the result shape or the cost justifies it.** A count, an
  aggregate, or another result with no corresponding generated row has its own result type. For
  a subset of a generated row, identify the substantial cost of fetching the fields the operation
  does not need, such as large values or many rows. Review the amount of data transferred and held
  in memory. A small column subset alone does not justify a second definition of a generated row.
- For a business operation that spans aggregates, only a QueryService or CommandService may use
  a projection across those aggregates, within its own responsibility. Use it when the result
  shape requires it or when loading the participating rows and associations would materially
  increase the amount of data fetched and retained. Keep generated models for inexpensive reads.
- Give `Join` a condition, and do not `Join` before a write.
- Use columns only from the tables of the same query: its own table and the ones it joins. A `Join` condition may use only
  the tables joined so far, and a subquery may also use the tables of the queries around it. A row lock
  that names a table takes only a table of the same query, as an unquoted constant, not `clause.CurrentTable`. `Omit` and
  the columns set by `UpdateSimple` take only columns of the operation's own table.
- Do not use one table name twice in a query, or in a subquery and the queries around it. The name is the alias, or the
  database table name without one. If the inner table has the column too, PostgreSQL reads it without an error. An alias
  is up to 63 letters, digits and `_`. Table names in the query must also differ from the association
  aliases that GORM adds for `Joins`.
- Set a column to `NULL` only if it allows one: with `Null()`, or with `daoexpr.ValueOrNull` when the value may be nil. Write each
  assignment in the `UpdateSimple` call itself. To set a column from another table, pass a subquery to
  `Columns(column).Set(...)`. It selects one column of the same database type and has a `Where` whose conditions are written
  there. If it finds no row, it gives `NULL`, which fails for a `NOT NULL` column. If it finds more than one, the update fails.
- To match a column against a subquery, write `Columns(column).In(...)` with a subquery that selects one column of the
  same database type and has a `Where` written there. Outside its `Where` and `Join`, the subquery uses only columns
  of its own tables. The selected column must not allow `NULL`. The subquery may have an `Order`, a row lock, and a
  `Limit` if it has an `Order`, so one `Delete` can lock its rows in order or remove at most a given number. A function
  that builds conditions may be expanded in the subquery only when the outer query reads, because without conditions it
  selects every row; the same holds for `gen.Exists`. Before a write, a `gen.Exists` must use a column of the outer table in a condition of its `Where` or `Join`. Do not build its order with a function. Alias the inner table if it is the outer one.
- Do not alias the table of an `UpdateSimple`, whatever it sets. GORM Gen writes the alias in `SET`, which PostgreSQL rejects. If the query, or a
  subquery, starts from an aliased table and joins another, write its `Select` or `Distinct`, except before `Count`: without one, GORM reads the columns by the table name, which PostgreSQL rejects.
- Pass a list to `NotIn` only inside `if len(list) > 0`, as a local variable that nothing else can change. A
  function literal needs its own `if` inside it, and a list it takes from outside must not be reassigned anywhere. With
  an empty or nil list, GORM Gen writes `IS NOT NULL`, which matches every row that has a value.
- Reject a negative value before passing it to `Limit` or `Offset`. GORM leaves the clause out for one, so a negative limit
  returns every row. The tool does not check this.
- Use `Offset` once, in a query that ends with `Find` or `Scan` and has both `Order` and `Limit`, never in a subquery. An order
  built by a function must have at least one column; the tool does not check this.
- For a condition the DAO does not have, call a function of [`daoexpr`](#daoexpr) where the condition goes, and pass it the generated
  column itself.
- When the query needs a custom projection of joined columns, `Select` them, naming a column with a constant `As` of up to 63 letters, digits and
  `_` where needed, and `Scan(&rows)` into a struct that has exactly those columns, with the same types and only a `gorm:"column:..."` tag. Embed the
  generated model under its exported name to receive `ALL`.
- For an ID-only projection, `Select` or `Distinct` one UUID column that cannot be NULL and use
  `Scan(&ids)` with `[]uuid.UUID`. This also works with `Union` when both columns meet its rules.
- To read rows without duplicates, name the columns in one `Distinct` in place of `Select`, and end the query with `Scan`. Use
  only `Join` and `Where` with it, and not in a subquery.
- To count or add up, `Select` `column.Count().As(name)`, `column.Distinct().Count().As(name)` or
  `column.Sum().As(name)`, and end the query with `Scan` into a struct whose field for that name, tagged
  `gorm:"column:<name>"`, is an `int64`. Count the primary key to count rows. `Sum` takes a `smallint` or `integer` column that does not allow `NULL` and is not
  from a `LeftJoin`, and needs a `Group`, since the sum of no rows is `NULL`. For any other sum, name `SumBigint` or
  `SumProduct` of [daoexpr](#daoexpr) in the same way, which give 0 in place of `NULL` and so need no `Group`. Do not
  use these in a subquery or in a condition. A `Join` that repeats a row repeats it in the result; the tool does not
  check this.
- In a query with one of these or with `Group`, every other selected or ordered column is in `Group`, or its table's
  primary key is. Write the `Order` columns there, not in a part function, and do not lock rows. End a query with
  `Group` with `Scan` into a slice, and do not use it in a subquery.
- With `LeftJoin`, receive the joined table's columns in pointer fields, and a `Count` of one in an `int64`; end the query with `Scan`, and write that
  table's conditions in the `LeftJoin` itself. The tool rejects its columns in a `Where`, a `Not` or a later `Join`,
  because such a condition can drop the rows that have no match. Do not use it in a subquery or with a row lock.
- To join, for each outer row, the rows of a subquery that depends on it, such as the first of its children, pass
  `daoexpr.JoinLateral(rows, alias)` to `Clauses`. `rows` selects only `ALL` of the table that `alias` names again, and has an
  `Order` if it has a `Limit`. Write `Limit(1)` to get at most one row. In its conditions it may also use the outer tables joined
  before it, except one from a `LeftJoin`. Neither `rows` nor a subquery inside it has a row lock or a function that builds conditions.
- Read the rows of a `JoinLateral` through `alias`, in the joins after it too. With a `Group`, also put in the `Group` each
  column of `alias` that you select or order by outside a count or a sum: its primary key does not cover the others. Do
  not use `JoinLateral` with a row lock or before a write.
- To read the values of one column from two queries, each value once, pass `daoexpr.Union(rows)` to `Clauses` after the
  `Where`. Each side has only a `Select` of one column, of the same database type, and a `Where` that a function which builds
  conditions does not fill. No subquery inside either side locks rows. `rows` uses no column of the outer table and selects a
  column that does not allow `NULL`. Use one `Union` in a query, not in a subquery or in a file that ends a query with `Count`
  or has or uses a function that builds conditions or an order. End the query with `Scan` into a slice of structs whose field
  is tagged with the outer `Select` column name, or into `[]uuid.UUID` when both columns are non-nullable UUIDs. The order is not set.
- To insert one row with a value that a query selects, pass `daoexpr.ValueFrom(column, rows)` to `Clauses`. `rows` has only one
  `Select`, of one column of the same database type, and a `Where` that finds at most one row. It uses no column of the
  inserted table. Write the one row as a literal with field names in `Create`, and neither
  write nor omit `column`, so it cannot be a column with a default. Use no other clause and no method but `Omit`. If the `NOT NULL`
  constraint must catch a missing row, `column` has one: no row gives `NULL`.
- To insert rows whose number is not bounded in one statement, pass `daoexpr.InsertByColumn()` to `Clauses` and all the rows to one
  `Create`. The statement then takes one parameter for each column. Without it, it takes one for each value and fails above 65,535. Use no other clause and no method but `Omit`.
- Leave transactions to `driver`, and call no function of the `gorm` package.
- Use only generated types as table models.
- Use one of the two DAOs, `system` or `app`, in a file.

### daoexpr

`daoexpr/` holds PostgreSQL expressions and clauses outside the official typed DAO API.
The criteria for adding an extension are in
[ADR-0028 (typed-postgresql-dao-extensions)](../../../docs/adr/0028-typed-postgresql-dao-extensions.md).

|Function|SQL|
|---|---|
|`ILikeAny(column, patterns)`|`column ILIKE ANY(patterns)`. The list is one argument however long it is; an empty or nil list matches no row|
|`EqAny(column, values)`|`column = ANY(values)`, for a column of any type and values of that type. The list is one argument, so use it in place of `In` for a list without an upper bound: PostgreSQL accepts at most 65,535 arguments. An empty or nil list matches no row|
|`EqConst(column, value)`, `NotEqConst(column, value)`|`column = 'value'` and `column <> 'value'`, with the value in the SQL and not in an argument, so that a partial index with the same condition fits a generic plan. The value is a constant of lowercase letters and `_`. The check accepts only `outbox.status` as the column|
|`NotEqAll(column, values)`|`column <> ALL(values)`, sent the same way as `EqAny`. An empty list matches every row, `NULL` included. A nil list matches no row. With any value in the list, a row whose column is `NULL` never matches|
|`SumBigint(column)`|`COALESCE(SUM(column), 0)::BIGINT`, for a `bigint` column. Receive it in an `int64` field. No rows give 0; a sum outside `int64` is an error|
|`SumProduct(amount, quantity)`|`COALESCE(SUM(amount * quantity), 0)::NUMERIC`, not rounded. Receive it in a `decimal.Decimal` field. No rows give 0|
|`InsertByColumn()`|In `Clauses` before a `Create`, `SELECT ... FROM UNNEST(...)` in place of `VALUES`, with one array for each column. The columns are `uuid`, `smallint`, `bigint`, `numeric` or `timestamp with time zone`; another type is an error|
|`JoinLateral(rows, alias)`|In `Clauses`, `INNER JOIN LATERAL (rows) AS alias ON TRUE`. A row for which `rows` finds nothing is dropped|
|`Union(rows)`|In `Clauses`, `UNION rows` after the `WHERE`. Equal rows become one, those of one side too|
|`ValueFrom(column, rows)`|In `Clauses` before a `Create`, `(rows)` as the value of `column` in `VALUES`. No row gives `NULL`; two or more rows are an error|
|`ValueOrNull(column, value)`|In an `UpdateSimple`, `column = value`, or `column = NULL` if `value` is nil|

Add a function together with the first query that uses it. A function that returns an expression, other than `ValueOrNull`, is one statement: it returns
`field.NewUnsafeFieldRaw` with a constant SQL string, the `RawExpr()` of its column parameters, and its other parameters. It never
takes SQL text, and its SQL names no table or column: take each column as a parameter of its own type, such as `field.String`,
or of an interface that embeds `field.Expr` and has only `Eq(T) field.Expr`, where `T` is a type parameter that also types the values. The tool finds a name in the SQL only when a table qualifies it. A string in the SQL is a constant of lowercase letters and
`_`, such as `'pending'`. To take that string from the caller, use a parameter of the package's `inlined` type and write `"? = '"+string(value)+"'"`.
A function for a sum returns `field.Field`. The tool lists the SQL and the column types
that it accepts for one. A function that returns a clause returns a type of the package; the tool lists that type, the strings it may write and the
GORM methods it may call. GORM opens a plain slice into one argument per element, so convert a list to the package's `array` type.
Name no table, column or business term of this system in the package. Test a function on the table of `daoexpr/internal/sample`, by writing
it as an argument of `sample.Find`, of `sample.Pick` for a sum, of `sample.Update` for an assignment, of `sample.Next` for a join, of `sample.Unite` for a union, of `sample.InsertFrom` for a value to insert, or of `sample.InsertColumns` for rows sent by column; test the query that uses it on the real table.

### Rewriting PostgreSQL syntax with the DAO

Fixed SQL is the last resort. Find the syntax here first. Then check that the rewrite keeps the rows, the duplicates, the
order and every lock. The rules for each form are in [dao](#dao).

|Syntax|Rewrite|
|---|---|
|A `WITH` that only decides which rows match|A subquery in `Columns(key).In(...)`, or in `gen.Exists` with a condition that ties it to the outer row. Its order does not order the result|
|A `WITH` whose columns or repeated rows you need|A join, if each outer row matches as many rows as before. To keep an outer row with no match, use `LeftJoin`, with the conditions of the joined table in the join itself|
|A `WITH` that chooses the rows to update or delete|The same `In`, in the `Where` of the `UpdateSimple` or `Delete`, with the order, the limit and the row lock of the original inside the subquery, which uses no column of the outer row. That order decides which rows are chosen and locked first, not the order of the writes. Add no lock that the original does not have|
|`INNER JOIN LATERAL ... ON TRUE`|`Clauses(daoexpr.JoinLateral(rows, alias))`. Only to read, and without a row lock. An outer row with no match is dropped, so it does not replace a `LEFT JOIN LATERAL`|
|`DISTINCT ON`, to read the first row of each group|From a table that has one row for each group, `daoexpr.JoinLateral` with the same conditions, an `Order` that also settles ties, and `Limit(1)`. Order the result in the outer query. `DISTINCT ON` puts `NULL` keys in one group; a join with `=` matches none of them|
|`DISTINCT ON`, to count or choose the first rows|`.Not(gen.Exists(...))` with a subquery that looks for an earlier row of the same group. Put the same conditions on both sides, and check ties and `NULL` in the group and the order. To count the retained rows, use `Count()` with `Where`, `Join`, or a single `gen.Exists(...)` per `Not` call. In files that use `Count()` or declare or call a function that builds conditions or an order, `Not` requires a single `gen.Exists(...)` in a top-level read|
|`= ANY(list)`|`daoexpr.EqAny`. An empty or nil list matches no row|
|`<> ALL(list)`|`daoexpr.NotEqAll`. An empty list matches every row, `NULL` included, so do not use it in a write; the tool does not check that. A nil list matches none|
|`COUNT(*) FILTER (WHERE column IS NOT NULL)`|`column.Count()`|
|`COUNT(*) FILTER` with another condition|A separate query with the condition in its `Where`. A group that has no such row is then missing: fill in the 0 in Go, before any filter, order or limit that uses the count. The two queries can see different rows|
|`UNION` of one column|`daoexpr.Union` of two queries that each select one column of the same database type. The order is not set|
|A subquery as the value of one column of an `INSERT`|`daoexpr.ValueFrom`, for a `Create` of one row. No row gives `NULL`; two or more are an error|
|`INSERT ... SELECT` from `UNNEST`|Build in Go the rows that the `SELECT` would return, and pass them all to one `Create` with `daoexpr.InsertByColumn`, for the column types it supports. Not with `ON CONFLICT` or `RETURNING`|
|`SET LOCAL lock_timeout`|`SetLocalLockTimeout` and `ResetLocalLockTimeout` of [`driver`](#driver), inside a transaction. A statement that configures the connection is written there and nowhere else|

Some syntax needs a decision, not a rewrite:

- Raise a `WITH RECURSIVE` or a `WITH` that changes data before you replace it. Several statements in one transaction are
  not the same: a later one sees what an earlier one wrote and, under `READ COMMITTED`, what others have committed since.
- `MATERIALIZED` and an aggregate used several times can matter for speed, as can how you read the first N rows per
  parent. If the result does not depend on evaluating a part only once, write the query without them first, and measure it on a realistic amount of data. PostgreSQL may run the subquery of a
  `column = (subquery)` join more than once for a row.
- GORM Gen and `daoexpr` have no window functions.
- GORM Gen locks rows only with `FOR UPDATE` and `FOR SHARE`. It refuses `FOR NO KEY UPDATE` and `FOR KEY SHARE`.

If the table does not answer it, go in this order:

1. Use standard GORM Gen if the query preserves the original semantics and meets the requirements for
   SQL readability and execution time.
2. Use a function that `daoexpr` has.
3. Add a small general function to `daoexpr`, through an extension point that GORM or GORM Gen exports.
4. Write [fixed SQL](#fixed-sql), as the last resort.

Where to look: the exported types of the generated DAO; the clauses that GORM Gen refuses, and its `WithClauseChecker`;
GORM's `clause` package and `StatementModifier`; and the official documentation and issues of GORM and GORM Gen. To see how
others write a `WITH`, look at the library `gorm-extra-clause-plugin`. This repository does not use it, because it accepts SQL as
strings. Check the version in `go.mod`, since these details change between versions.

A rewrite can change the result in these places. Compare both queries on data that has them:

- an empty list and a nil list
- a join that repeats a row
- a limit, a group or a `DISTINCT` that applied to the whole query, and now applies for each outer row
- a condition that only one of two split queries needs
- no rows, compared with a row that holds `NULL`

### Fixed SQL

Write SQL by hand only when the DAO cannot express the statement in the forms above, or would change what the statement must
keep, such as the index it uses. Start from `driver.Gorm`, write the whole operation as one expression, and end it in one of three
ways:

|Result|Form|
|---|---|
|Any number of rows|`.Raw(sql, args...).Scan(&rows)`|
|One row or none, `RETURNING` included|`.Raw(sql, args...).Take(&row)`|
|No rows|`.Exec(sql, args...)`|

```go
const countByScopeSQL = `SELECT count(*) FROM idempotency_keys WHERE scope = ANY($1)`

err := driver.Gorm(driver.WithQueryName(ctx, "idempotency.count_by_scope"), s.db).Raw(countByScopeSQL, scopes).Scan(&n).Error
```

- Read `Error` on the spot, or put the result in a new variable with `:=` and read only its `Error` and `RowsAffected`,
  `Error` first: `RowsAffected` means something only when `Error` is nil. The check looks at the order in the file, not at
  the branches.
- `Scan` returns no error for no rows and leaves the variable as it was, so check `RowsAffected` when that matters. `Take` returns
  `gorm.ErrRecordNotFound`, but it does not add `LIMIT 1`: a statement that can return more rows must limit them itself.
- To receive a single column with `Take`, use a built-in type such as `int64` or `string`, or a struct, and convert it to your own
  type afterwards. GORM fails to read the row into a defined type such as `type ID int64`.
- Pass the SQL as a string constant of the package, by its name. Number the arguments from `$1`; one number may appear many times.
  `?`, `@`, `;`, `--`, `/*`, `$$` and backslashes are not allowed, not even inside a string: pass such a value as an argument.
- Pass each argument on its own, not as `args...`, with a type that is not an interface and does not come from GORM or pgx, and not
  wrapped in `sql.Named`. A list is
  one argument: `= ANY($1)`.
- List each statement once per function that sends it, in `fixed_sql.yaml` next to the code. The check fails when the list and the code differ, when two entries
  anywhere share a name, and when the test is not in the package. It does not see whether the test runs the statement, so write one
  that runs it on a real database and checks the result. SQL in test files is not listed.
- A test prepares every statement in these lists against the migrated database, without running it. It fails on a missing table or
  column, on types that do not fit, and when the columns do not match the struct that receives them. It does not check the Go types of
  the arguments or the rows, so the test of each statement is still needed.

```yaml
- name: idempotency.count_by_scope # the name given to WithQueryName
  sql: countByScopeSQL             # the constant
  function: store.CountByScope     # the function that sends it, with its type
  owner: idempotency               # the feature that owns it
  purpose: why the DAO cannot express it
  test: Test_store_CountByScope
```

## driver

`driver` is the **lowest layer that provides DB connection and transaction management**.

Main functions

- DatabaseDriver abstraction
- DB connection pool management
- Transaction management (tx.Manager)
- DBTX, the minimal pgx interface for running SQL
- SQL logging / tracing via a pgx query tracer (see below)

Important: **Transaction boundaries are managed by the Usecase layer**

See details below.

[driver directory README](driver/README.md)

## SQL Logging / Tracing (pgx query tracer)

SQL logging and tracing are wired at the **pgx connection level** (`ConnConfig.Tracer`) by
`driver.NewQueryTracer`, not in a separate wrapper layer. Repository / QueryService talk to the
driver directly via `driver.Gorm(ctx, db)`; instrumentation is transparent and also covers
transaction-bound queries.

```mermaid
flowchart TB
    Repo["Repository / QueryService"] --> Driver["driver (ConnConfig.Tracer)"] --> DB["PostgreSQL"]
```

The query tracer embeds `otelpgx` for OpenTelemetry spans (with semconv DB attributes) and adds
query logs: **success at Info (with latency), slow queries at Warn, and failures at Error**.

Main functions

- OpenTelemetry span per query (via `otelpgx`, including batch / copy)
- Info log on successful completion (with latency)
- Error log on query failure (`span.RecordError` + log), with the error text rebuilt by [`pgerror.SafeError`](pgerror/README.md)
- Slow query warning log (threshold: `DB_SLOW_QUERY_WARN_THRESHOLD`)
- Omission of the argument count from the query log (`OBS_MASKED_DB_QUERY_ARGS`)

## PostgreSQL Error Normalization

`pgerror` is a **layer that converts PostgreSQL-specific errors into application errors**.

Repository / QueryService use:

```go
pgerror.NormalizeError(err)
```

to normalize DB errors.

Main conversions

```mermaid
flowchart TB
    A["gorm.ErrRecordNotFound"] -->|→| B["ErrNotFound"]
    C["unique violation"] -->|→| D["ErrConflict"]
    E["connection error"] -->|→| F["ErrUnavailable"]
    G["others"] -->|→| H["ErrInternal"]
```

See details below.

[pgerror directory README](pgerror/README.md)

## metrics

`metrics` is a package that **exposes pgxpool connection pool statistics and per-query duration / error statistics as Prometheus metrics**.

Provides Gauge (connection counts) and Counter (acquire counts, destroy counts, etc.).

See details below.

[metrics directory README](metrics/README.md)

## system_cqrs

`system_cqrs` is a layer that provides **system-operational DB queries** (health check, etc.).

Unlike Repository / QueryService, it handles operational and monitoring queries that do not belong to the business domain.

See details below.

[system_cqrs directory README](system_cqrs/README.md)

## command_service

`command_service` implements a **CommandService** — the write-side counterpart of QueryService
(interface in the Usecase layer alongside QueryService, implementation here). It is reserved for a write
that cannot be decomposed into per-aggregate saves — because it must be atomic across aggregates, or
because its target rows are named only by a predicate (see [ADR-0034 (lightweight-cqrs)](../../../docs/adr/0034-lightweight-cqrs.md)
/ [ADR-0036 (commandservice-atomicity-criterion)](../../../docs/adr/0036-commandservice-atomicity-criterion.md)
/ [ADR-0037 (predicate-defined-set-writes-on-commandservice)](../../../docs/adr/0037-predicate-defined-set-writes-on-commandservice.md)),
and the write ordering follows
[ADR-0039 (ordered-pessimistic-row-locks)](../../../docs/adr/0039-ordered-pessimistic-row-locks.md).

<!-- sample-api:replace-begin -->
The category carries three implementations, and the first two are what make the criterion readable. A
write whose target rows can be named by identity is lockable and therefore decomposes into a usecase
composed of Repository calls, which is why the purchase flow does not use one.

`command_service/product` issues replacement coupons when a product is discontinued. Its recipients are
defined by a predicate over cart rows, cannot be enumerated before the write, and have no upper bound;
independently, the issuance must commit together with the product's own write. It is the worked
instance of branch 3a in
[ADR-0036 (commandservice-atomicity-criterion)](../../../docs/adr/0036-commandservice-atomicity-criterion.md).

`command_service/coupon` issues one coupon to every user who has not withdrawn. It writes `coupons` and
nothing else, so no atomicity requirement puts it here; its recipients are likewise fixed only by a
predicate, and that alone is why it cannot decompose. It is the worked instance of branch 3b in
[ADR-0037 (predicate-defined-set-writes-on-commandservice)](../../../docs/adr/0037-predicate-defined-set-writes-on-commandservice.md).
**Read the two together:** the category is not "writes that span aggregates", and the second
implementation is what shows it. Both write through the same `InsertCoupons` function: the table and the
columns are the same, so duplicating the statement per issuing reason would leave one copy behind the
next column that is added.

Each method also takes its shared columns from the validated aggregate it has just built, never from
the raw params it was handed. The constructor is what turned those params into something known to
satisfy the aggregate's invariants, so reading the columns back off it keeps the written values and the
validated values the same object rather than two copies that can drift.

The parameters of both are the issuing conditions rather than a decided aggregate, because the
aggregates cannot exist before the recipients are read. The rule the shape rule protects is kept all
the same: each method reads the recipients and then builds every row through the Domain constructor, so
no row reaches the database without satisfying the aggregate's invariants. Round trips stay at two and
do not grow with the number of coupons.

`command_service/user` physically removes withdrawn users with the rows that reference them. A user can
own any number of coupons and claim records, and only the owner fixes which rows go, so they are removed
as a set (branch 3b). It takes user IDs rather than an aggregate because it builds no row.
<!-- sample-api:replace-with -->
<!-- = The category carries no implementation until a write meets the criterion. -->
<!-- sample-api:replace-end -->

A CommandService executes writes on the transaction supplied via the `ctx` (it never opens its own —
the Usecase owns the boundary, nested under `idempotency.Run` when an HTTP request with an idempotency
key starts the write) and does **not** emit outbox events
(that is a Usecase responsibility, `system_cqrs` category). Its methods take the decided Domain
aggregate and normalize every database error with `pgerror.NormalizeError`.

**One exception to "take the decided aggregate" for a method that inserts or updates rows, and only
this one.** When the rows to write are defined by a predicate with no upper bound, the aggregates
cannot exist before the write reads which ones to build — so the method takes the issuing conditions
instead, and builds every aggregate through its Domain constructor after reading them. What the shape
rule protects is that no row reaches the database unvalidated, and that is what the constructor call
preserves; taking the aggregate is the usual way to get it, not the property itself. A method that
could name its rows by identity does not qualify — it decomposes into Repository calls and never
reaches this package.

**What may live here.** Only a write that cannot be expressed as loading an aggregate and saving it:
a relative update, a set-based operation, or one that obtains atomicity without taking a lock.
Anything that can be read-modify-saved belongs on the Repository. Without that line this package
becomes "where I put SQL I want to write directly".

**Conditions are derived, never authored.** A guard enforced in SQL here must restate a domain
invariant that already exists — a guard in a relative-update statement restates the condition the
domain has already checked, and returns that same domain sentinel. It is downstream: a change to the
domain rule obliges a change here, never the reverse. Two independently written copies of one rule
diverge silently the first time only one of them moves. See
[ADR-0034 (lightweight-cqrs)](../../../docs/adr/0034-lightweight-cqrs.md) § Derivation.

## testkit

`testkit` is a **utility for testing using RDB**.

Main functions

- Test DB initialization
- Shared test DB driver provision
- Transaction-based testing (automatic rollback)

Test characteristics

- real DB
- transaction rollback
- parallel execution (Tx is serialized)

See details below.

[testkit directory README](testkit/README.md)

## Design Principles

This RDB subsystem is based on the following design principles.

### 1. Hiding DB Implementation

Domain / Usecase do not depend on:

- sql
- pgx
- sql.DB

### 2. Separation of Responsibility (Repository / QueryService)

- Write / persistence → Repository
- Search / read       → QueryService

### 3. Centralized Transaction Boundary Management

Usecase manages Tx, and Infrastructure does not start Tx.

### 4. DB Error Normalization

PostgreSQL-specific errors are converted into application-wide errors by `pgerror`.

### 5. SQL Type Safety

Every data access uses the DAO, or [fixed SQL](#fixed-sql) that the check compares with its list.

### 6. Observability

SQL execution tracing is provided by a pgx query tracer wired at the driver connection level
(`otelpgx` spans), with logs on successful completion (Info, with latency), slow queries (Warn),
and failures (Error).

### 7. Test Strategy (Integration-based)

Repository / QueryService / CommandService tests are executed with:

real DB + rollback

This is safely implemented using `testkit`.

Each Repository / QueryService test verifies:

- SQL execution paths — every query / branch the method dispatches
- `pgerror.NormalizeError` application on every error that the DAO returns (raw `pg` / connection errors → `apperror`)
- row → entity conversion (column → field mapping, NULL handling)

A CommandService test additionally verifies:

<!-- sample-api:replace-begin -->
- the atomic write effect on every touched table (e.g. stock decremented, purchase / detail rows
  inserted, `status_id` resolved from a business code) via post-write `SELECT`
<!-- sample-api:replace-with -->
<!-- = - the atomic write effect on every touched table (including any id resolved from a business code) -->
<!-- =   via post-write `SELECT` -->
<!-- sample-api:replace-end -->
- the fail-closed guard (e.g. defensive `WHERE quantity >= :qty` → 0 rows → `ErrConflict`) using a
  stale lock value so the domain check passes but the DB predicate rejects
- constraint-violation normalization (`pgerror.NormalizeError`: FK `23503` → `ErrInvalidArgument`,
  unique `23505` → `ErrConflict`)

Concurrency / lock contention cannot be reproduced with the default `testkit` helper: its `WithinTx` serializes transactions (a single tx rolled back at the end). A branch that only fires under genuinely concurrent connections — e.g. `Claim`'s `lock_timeout` `55P03` (lock_not_available) — needs a dedicated integration test that runs two independent `TransactionManager.Do` calls (two connections / transactions) so one holds the row lock while the other times out.

#### DAO generation and identifiers

- Test pure naming and column lookup rules without a database, including collisions and names that should stay as they are.
- Generate models and query code from an isolated PostgreSQL schema. Compile the resulting code and read distinct rows
  through the generated associations to check which foreign keys and columns the queries actually use.

#### Coverage exceptions (infallible defensive branches)

Domain values are narrowed to the width of the column in the generated model through `pkg/safecast`, so each write site
carries an `if err != nil` that a caller cannot reach once the domain guarantees the range. The
range check itself lives in `pkg/safecast` and is fully branch-tested there; what remains at the
call site is error plumbing, and per
[`testing-conventions.md` §9](../../../docs/testing-conventions.md) it is recorded here rather
than covered with a contrived test.

<!-- sample-api:replace-begin -->
|File|Function|Uncovered branch|Why unreachable|
|---|---|---|---|
|`repository/product/product_repository.go`|`Create`|`safecast.IntToInt32(p.Quantity())` error|`product` validates `quantity` into `[0, math.MaxInt32]`|
|`repository/product/product_repository.go`|`Create`|`safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())` error|`product` validates the threshold into `[0, math.MaxInt32]`|
|`repository/product/product_repository.go`|`Update`|`safecast.IntToInt32(p.Quantity())` error|同上|
|`repository/product/product_repository.go`|`Update`|`safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())` error|同上|
|`repository/product/product_repository.go`|`UpdateStock`|`safecast.IntToInt32(p.Quantity())` error|同上|
|`repository/product/product_repository.go`|`insertImages`|`safecast.IntToInt16(img.DisplaySort())` error|`product` validates `displaySort` into `[1, math.MaxInt16]`|
|`repository/product/product_repository.go`|`syncImages`|`safecast.IntToInt16(img.DisplaySort())` error|同上|
|`repository/cart/cart_repository.go`|`Create`|`safecast.IntToInt32(item.Quantity())` error|`cart` validates each item's `quantity` into `[1, 99]`|
|`repository/cart/cart_repository.go`|`Update`|`safecast.IntToInt32(item.Quantity())` error|同上|
|`repository/campaign/campaign_repository.go`|`Create`|`safecast.IntToInt32` error for `c.PerUserLimit()` / `c.IssuedCount()`|`campaign` keeps both at or below `totalLimit`, whose own conversion fails first|
|`repository/coupon/coupon_repository.go`|`Create`|`safecast.IntToInt16(...Kind().Code())` error|`DiscountKind` / `ScopeKind` are closed sets whose codes are single digits|
|`command_service/product/product_discontinue_command_service.go`|`IssueDiscontinuationCoupons`|`uuid.New()` error|`crypto/rand` failure only|
|`command_service/coupon/coupon_bulk_issue_command_service.go`|`IssuePromotionalCoupons`|`uuid.New()` error|`crypto/rand` failure only|
|`command_service/coupon/insert_coupons.go`|`InsertCoupons`|`safecast.IntToInt16(...Kind().Code())` error|`DiscountKind` / `ScopeKind` are closed sets whose codes are single digits|
<!-- sample-api:replace-with -->
<!-- = |File|Function|Uncovered branch|Why unreachable| -->
<!-- = |---|---|---|---| -->
<!-- = |(none recorded yet)|||| -->
<!-- sample-api:replace-end -->

A `version` conversion at such a call site is **not** exempt: the domain only requires
`version >= 1`, so an out-of-range version is reachable and is covered by a test. The same applies
<!-- sample-api:replace-begin -->
to the purchase `statusCode` / detail-quantity conversions.
<!-- sample-api:replace-with -->
<!-- = to any other conversion whose domain type admits a narrower range than the column. -->
<!-- sample-api:replace-end -->
