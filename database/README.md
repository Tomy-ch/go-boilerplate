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

## Moving an Existing Environment to Separate Roles

Migrations and the application connect with different database roles ([ADR-0033 (separate-database-roles)](../docs/adr/0033-separate-database-roles.md)). A database that one role has migrated so far is moved once, in this order. For the local databases, `make db-init` does all of it and rebuilds the data.

`app_owner` and `app` below are example names. `app_readwrite` is fixed, because the migrations grant to it. The statements below are for PostgreSQL 16 or later.

1. **Check the preconditions.**
    - Moving a table needs the rights of its current owner, and the ability to `SET ROLE` to the new owner. Moving the database also needs `CREATEDB`. The new owner needs `CREATE` on the `public` schema; the owner of the database has it by default.
    - `PUBLIC` must not hold `CREATE` on the `public` schema. A cluster upgraded from PostgreSQL 14 or earlier can still have it.
    - The application role needs `CONNECT` on the database and `USAGE` on the `public` schema. `PUBLIC` holds both by default; if your environment has revoked them, grant them to `app_readwrite`.
    - If a role named `app_readwrite` already exists, it must not be able to log in, must hold no attribute such as `SUPERUSER` or `CREATEROLE`, must be a member of no role, and must have no member that you do not know.
2. **Create the roles**: `app_readwrite` with `NOLOGIN`, the owner with `LOGIN`, and the application role with `LOGIN` as a member of `app_readwrite` only. If the current owner is not a superuser, make it a member of the new owner with `GRANT app_owner TO <current owner> WITH INHERIT TRUE, SET TRUE`. The running application then keeps its access through the next steps, apart from the lock in step 3.
3. **Move the ownership**, in one transaction: `ALTER DATABASE <name> OWNER TO app_owner`, then `ALTER TABLE <table> OWNER TO app_owner` for every table in `public`, `schema_migrations` included. A sequence that belongs to a column moves with its table. `REASSIGN OWNED BY postgres` cannot be used, because `postgres` also owns objects that the system requires. Until the transaction commits, the statements of the application on the moved tables wait, and one that waits longer than `DB_LOCK_TIMEOUT` fails.
4. **Run `migrate-up` as the new owner.** This grants the application its privileges.
5. **Replace the credentials of the application**, restart it, and take away the membership given in step 2. If the old role created the new roles, it still holds the `ADMIN` option on them and can give itself the membership again, so nothing should keep connecting with it.

If `app_readwrite` does not exist and the migrating role cannot create it, `migrate-up` stops and leaves the version marked `dirty`. Creating the role does not clear the mark. Create the role, set `version` in `schema_migrations` back to the previous one and `dirty` to `false`, and run `migrate-up` again.

## Details

- [migrations/README.md](migrations/README.md) — Migration rules and naming conventions
- [seed/README.md](seed/README.md) — Seed data purpose and notes
