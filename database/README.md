# database

`database/` stores **all database-related artifacts**.

It manages migrations, seed data, operational SQL, and the generated schema dump.

## Subdirectory Roles

|Directory|Content|Generation Command|Editing|
|---|---|---|---|
|`migrations/`|Schema definitions (CREATE TABLE, etc.)|`make new-migrate-<name>`|Manual|
|`seed/`|Initial data for development and testing|—|Manual|
|`gen/`|Schema dump of the migrated database|`make gen-query`|**Do not edit**|
|`maintenance/`|Operational SQL run by hand, outside the migration line|—|Manual|

## Data Lifecycle

```mermaid
flowchart LR
    migrations["migrations/"]
    db["throwaway database"]
    gen["gen/"]
    page["docs/db-schema/"]
    dao["internal/infrastructure/rdb/dao/gen/"]

    migrations -->|"apply"| db
    db -->|"dump-schema"| gen
    db -->|"gen-db-schema"| page
    db -->|"gen-dao"| dao
```

1. Define the schema in `migrations/`
2. Run `make gen-query`. It applies the migrations to a throwaway database, then writes the schema dump to `gen/`, the schema page to `docs/db-schema/`, and the models and the DAO to `internal/infrastructure/rdb/dao/gen/`
3. Write queries in Go with the DAO, under `internal/infrastructure/rdb/`

## Related Commands

|Command|Description|
|---|---|
|`make db-migrate-up DB=<name>`|Apply migrations|
|`make db-migrate-down DB=<name>`|Rollback migrations|
|`make new-migrate-<name>`|Generate new migration files|
|`make gen-query`|Schema dump + DB schema page + DAO generation|
|`make db-seed`|Insert seed data|

## Details

- [migrations/README.md](migrations/README.md) — Migration rules and naming conventions
- [seed/README.md](seed/README.md) — Seed data purpose and notes
