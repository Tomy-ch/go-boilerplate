---
status: accepted
date: 2026-12-30
deciders: [maintainers]
tags: [database, security]
---

# ADR-0117: Separate the database roles for migration and application

## Status

accepted

## Context

Migrations create, alter and drop tables. The application only reads and writes rows. When both connect with one role, the application holds every right that the migrations need, so a flaw in the application, such as an SQL injection, can drop a table or rewrite the migration history.

This repository is a template. It cannot know the names and credentials of the roles that a deployed environment uses, but the privileges on a table must be reviewed together with the migration that creates it.

## Decision

Migrations and the application connect with different database roles. The migration role owns the database and its tables. The application role reads and writes rows, and holds no right to alter, drop or truncate a table that the migrations own. Each migration that adds a table grants the operations the application needs on it to one fixed group role, `app_readwrite`, which cannot log in. The login roles are created outside the migrations, and their names and credentials belong to each environment. One PostgreSQL cluster serves one application, because roles are shared by every database in a cluster.

## Consequences

### Positive Consequences

- A compromised application cannot drop or alter a table, or rewrite the migration history.
- DAO generation runs as the owner, against a throwaway database.

### Negative Consequences

- A new table is unreadable to the application until its migration grants access, and a test fails when the grant is missing or wider than declared.

## Alternatives Considered

- *Default privileges for reads and writes* cover every new table, the migration history included, and depend on which role created the table.
- *Grant to the login roles directly* fixes their names for every user of the template.
- *Grant outside the migrations* hides a privilege change from the migration review.
- *A read-only role for DAO generation* drops the primary keys from the models without an error, because the view that the generator reads them from, `constraint_column_usage`, shows rows only to a role that has the privileges of the table's owner.
