# Tutorial: Build the User Feature From Zero

This tutorial walks you through building a complete onion-architecture feature — the
sample **User** API — starting from an empty slate. It is the *worked example* companion
to the reference docs: where [`architecture.md`](../architecture.md) and
[`rules.md`](../rules.md) describe the rules, this document threads a single feature
through every layer in dependency order and explains **why each step happens when it
does**.

It is deliberately reproducible on a real checkout: the repository ships a script that
deletes the entire User feature, so you can return to zero and rebuild it yourself.

## Who this is for

- Newcomers who want one continuous path through the codebase instead of layer-by-layer
  reference docs.
- Anyone who needs to see **what the scaffold skills actually do** — this document is the
  ground truth they encode, and the place to look when a generated result has to be judged.
- Anyone operating without the `.claude/` scaffold skills, who therefore performs the
  procedure by hand.

> The standard path is not to type this out. The automated equivalent of the whole tutorial is
> `/scaffold-endpoint user` (see [Where to go next](#where-to-go-next)); read this once so you
> can tell whether what it produced is right.

## What you will build

The core of the User sample: an aggregate with invariants, a repository that also serves the
keyword search, an application service, the HTTP endpoints of Step 2a, a CLI job, and the HTTP-boundary
integration tests — plus the OpenAPI and migration **contracts** that code is generated from.

The real User feature also works with other samples: it issues a welcome coupon, links an external identity, checks open
purchases before a withdrawal, and has roles. The reset removes those samples too, so this tutorial leaves these parts out.
Each step says where.

## The constitution: lean A

This repository follows a **lean A** spec policy. Only two layers are spec-driven:

|Layer|Source of truth|
|---|---|
|domain|`docs/spec/domain/<package path>.md`|
|usecase|`docs/spec/usecase/<package path>.md`|
|infrastructure|**derived** from the domain Repository interface + the generated DAO (no spec file)|
|controller|**derived** from the OpenAPI-generated `ServerInterface` + usecase interface (no spec file)|

So you write specs for the *inner* two layers and let the *outer* two layers follow from
generated contracts. Keep this in mind — it explains why Step 1 only produces specs for these two layers.

## Dependency order

Dependencies always point inward, but you *build* contracts-first so generators have
something to consume:

```text
spec (domain + usecase)
   └─ contracts:  OpenAPI  +  DB migration
        └─ generate:  make gen-api   make gen-query
             └─ domain  →  infrastructure (queries in Go)  →  usecase  →  controller
                  └─ DI wiring  →  integration tests  →  verify
```

Each step below states its **goal**, the **files it touches**, the **convention that makes
it correct** (the "why"), and the **command that proves it**.

---

## Prerequisites

- Toolchain bootstrapped (`mise`), Docker available — the code generators and the DB run in
  containers. See the root [`README.md`](../../README.md) Quick Start.
- The DB container (`database`) running. `make gen-query` builds a throwaway database there from
  this branch's migrations and dumps its schema, and the infra tests need a real database.
- In a `git worktree`, a DB slot (`make slot-acquire`). Step 0 deletes the sample first and then
  rebuilds your dev and test databases, erasing what they hold, so it needs a slot of its own.
- Do this on a **scratch branch**, and keep the reference implementation open in a second worktree. The reset deletes the
  User code, its specs and this tutorial from your checkout, so read them there from Step 0 on:

```bash
git switch -c tutorial/build-user
git worktree add --detach ../user-reference HEAD
```

"The real file" below means the file in `../user-reference`. When you finish, remove it with
`git worktree remove ../user-reference`.

---

## Step 0 — Reset to zero

The repository declares every file that constitutes the sample in
[`scripts/setup/remove-sample-api/manifest.go`](../../scripts/setup/remove-sample-api/manifest.go). One command
deletes them and strips the `sample-api` marker blocks out of the shared DI modules and
`openapi.yaml`, then regenerates and verifies the now-smaller tree:

```bash
# Preview first — lists every path that would be deleted, writes nothing.
DRY_RUN=1 make setup-remove-sample-api

# Actually reset. Runs gen-api → gen-query → fix → lint afterwards.
make setup-remove-sample-api
```

**What it removes** (the manifest, in the reference worktree, is your table of contents for the rest of this tutorial):
`internal/domain/user`, `internal/usecase/user`, the infra package under
`repository/user`, `internal/controller/handler/v1/users`,
`internal/controller/job/usercount`, the `internal/integration/v1_users*_test.go`
files, the User OpenAPI paths/components, the User migrations + seed, and
`docs/spec/{domain,usecase}/user.md`.

> **Caveat:** the reset is "all samples," not "user only." It also removes `prefecture`, which `users` references and
> Steps 2b, 4 and 5 bring back, and every other sample, such as products and purchases. The command and its manifest
> go too, so you can run it only once.

The migrations that stay are renumbered from `000001` without gaps. The numbers in the reference worktree are therefore not
the ones to use: a file that keeps its old number can clash with a renumbered one, and `migrate-up` then stops with
`duplicate migration file`, or it leaves a gap, which CI rejects.

The target also rebuilds your dev and test databases from this branch's migrations and regenerates the
code, so the now-removed `users` table is left in neither.

At this point the tree compiles and lints **without** the User feature. That is your zero
state. Everything below rebuilds it.

---

## Step 1 — Specs (the inner contract)

**Goal:** declare the domain aggregate and the application service in the lean-A spec
files. These are the human-authored intent the inner layers will implement.

**Files:**

- `docs/spec/domain/user.md` — Overview / Entity / Cross-field Invariants / Behavior
  Methods / Value Objects / Repository Methods.
- `docs/spec/usecase/user.md` — Overview / Interface / DTOs / Dependencies / Workflow.
- `docs/spec/usecase/user/search.md` — the read-only keyword-search service (its own spec
  because it is a separate query-side use case).

Leave out of the usecase spec what needs a removed sample: the welcome coupon, the identity link, the check of open
purchases, and the physical deletion of withdrawn users.

Leave the same parts out of the domain spec: the roles, and the repository methods that only the physical deletion uses
(`FindDeletedBefore` and `PurgeByIDs`). In the later steps, a file in the reference worktree that exists only for these
parts is not yours to write, and its tests are not either.

A file you do keep can still refer to them. Remove those imports, fields, helpers and test cases, so that what is left
compiles. The other way round, a test you keep can call a helper from a test file you do not copy, such as `insertPurgeUser`
or `useOpenAPIValidation`. Copy that helper, with what it calls, into a test file of its own.

**Why first:** in lean A the domain and usecase implementations are validated against these
specs (`/verify-spec`), and the spec's Entity field table is the soft contract checked
against the SQL migration. Writing them first gives every later step a target. The Entity
section, for example, fixes that `prefectureID` is held as an ID reference only. The `User`
aggregate holds no credential of its own: authentication is delegated to an external OIDC
provider, and the mapping from a token's `(issuer, subject)` to an internal user is owned by
the separate `user_identities` table (see [`docs/design/auth.md`](../design/auth.md)).

**Verify:** none yet (Markdown). If you have the skills, `/verify-spec user` checks format +
cross-references.

---

## Step 2 — Contracts (OpenAPI + database)

**Goal:** define the outer contracts that the generators turn into Go. Nothing in
`internal/` is written by hand for these — you write YAML and SQL.

### 2a. OpenAPI

**Files:**

- `openapi/paths/v1/users.yaml` (list + create), `openapi/paths/v1/users/userId.yaml`
  (get/put/patch/delete), `openapi/paths/v1/users/me.yaml` (authenticated self-retrieval),
  `openapi/paths/v1/users/search.yaml`, `openapi/paths/v1/users/feed.yaml`.
- `openapi/components/schemas/{UserBaseInputRequest,UserResponse}.yaml`, plus the
  `requests/`, `responses/`, and `parameters/` fragments for users and search.
- `openapi/openapi.yaml` — the root document that `$ref`s the above. The sample entries here
  live inside `# sample-api:begin … # sample-api:end` marker blocks under `paths`,
  `components.parameters`, and `components.schemas`.
- In the same file, the `BearerAuth` and `BearerAuthRegistration` entries under `components.securitySchemes`. The reset
  removed the entries but kept the files they point to.
- In the same file, the root `tags` of these endpoints.

Skip the fragments of the endpoints you do not build, such as the roles and the registration status.
Where the description of an operation promises a part you leave out, such as the check of open purchases, drop it.
For `DELETE`, that also means the revocation of subscriptions and the `409` response; `POST` keeps its `409`, for a
duplicate email.

**Why:** **OpenAPI-first is non-negotiable** (`rules.md`). The handler interface, request,
and response types are *generated* from this; you may not hand-write a handler for an
endpoint that has no contract. Each `operationId` (`GetUsers`, `PostUsers`, `GetUsersSearch`,
…) becomes one method on the generated `ServerInterface`.

### 2b. Database

**Files:**

Number them after the last migration that stayed. With five left, that is:

- `database/migrations/000006_create_prefectures.up.sql` / `.down.sql` — the `prefectures` table and its rows, which `users`
  references. It is not part of this exercise, so copy the pair from the reference worktree under the new number,
  and add the grant that its table needs.
- `database/migrations/000007_create_users.up.sql` / `.down.sql` — the `users` table
  (`id` UUID PK, `email` UNIQUE, `prefecture_id` FK, address columns, `created_at` /
  `updated_at` / `deleted_at` for soft delete). It also grants the application's group role what it needs:
  `GRANT SELECT, INSERT, UPDATE ON users TO app_readwrite;`
- `database/migrations/000008_add_users_table_search_text_column.up.sql` / `.down.sql` — a
  `GENERATED ALWAYS` `search_text` column + a GIN trigram index for keyword search.
- `internal/infrastructure/rdb/role_grants_test.go` — add both tables to `appGrants`, with the same operations.
- `database/seed/000001_users.sql` — sample rows (including a soft-deleted one).

```bash
ref=../user-reference/database/migrations
cp "$ref/000003_create_prefectures.up.sql" database/migrations/000006_create_prefectures.up.sql
cp "$ref/000003_create_prefectures.down.sql" database/migrations/000006_create_prefectures.down.sql
echo 'GRANT SELECT ON prefectures TO app_readwrite;' >> database/migrations/000006_create_prefectures.up.sql
```

**Why:** **migrations are append-only** — never edit an existing migration; add a new
numbered `NNNNNN_name.up.sql` / `.down.sql` pair. The models and the DAO are generated from a
database built by these migrations. You write no query here: queries are Go code in Step 5, and you
change them there, without regenerating.

**Verify:** apply the migrations and the seed to your dev/test DBs:

```bash
make db-local-migrate-up
make db-test-migrate-up
make db-local-seed
make db-test-seed
```

---

## Step 3 — Generate

**Goal:** turn the contracts into Go. This is the boundary between "what you write" and
"what you must never edit by hand."

`make gen-api` generates the handler code from the `//go:generate` lines of the handler packages, which the reset removed.
First create `v1_users_handler.go` in `users/`, and a handler file in each of `detail/`, `feed/` and `search/`, with only
the two `//go:generate` lines of the real file and the `package` clause. `me.yaml` has no package of its own: its code
goes to `detail/gen`.

```bash
make gen-api     # bundles OpenAPI → openapi.gen.yaml, runs oapi-codegen + mockgen
make gen-query   # migrations → schema dump, schema page, models + DAO → fmt
```

**What appears (generated — do not edit):**

- `internal/controller/handler/v1/users/gen/server.gen.go` + `type.gen.go` (and the same
  under `detail/gen`, `feed/gen`, `search/gen`) — the `ServerInterface` and request/response types.
- `internal/infrastructure/rdb/dao/gen/app/model/users.gen.go` and `query/users.gen.go` — the model of
  a row and the typed DAO of the `users` table.
- `*_mock.go` for any interface carrying a `//go:generate mockgen` directive (added in the
  next steps; re-run `make gen-api` after you declare them).

**Why:** `**/*.gen.go`, `*_mock.go`, and `openapi.gen.yaml` are generated and
**protected**. You change behavior by changing the *contract* and regenerating, never by
editing the output.

---

## Step 4 — Domain layer

**Goal:** implement the aggregate from `docs/spec/domain/user.md`: the entity, its invariants, behavior
methods, value objects, sentinel errors, constants, and the Repository interface.

**Files (in `internal/domain/user/`):**

- `user_domain.go` — the `User` struct + `New(...)` constructor + getters + behavior methods.
- `constant.go` — `min*/max*` length bounds derived from the spec's field constraints.
- `error.go` — `ErrInvalid<Field>` sentinels + `ErrAlreadyDeleted` etc.
- `email.go` / `postal_code.go` — value objects (`Email` / `PostalCode`) that validate their
  raw string in a factory (`NewEmail` / `NewPostalCode`) and expose it via `Value()`, so an
  invalid form can never be constructed.
- `user_repository.go` — the Repository interface, carrying a `//go:generate mockgen`
  directive (→ `mock/`).
- `lock_repository.go` — the interface that reads a user under a row lock, for `DeleteUser`.
- `user_feed.go` — the cursor of the feed.
- `*_test.go` — invariants, behavior methods, VO boundaries.

The user usecase also reads prefectures. Copy that package instead of writing it:

```bash
cp -R ../user-reference/internal/domain/prefecture internal/domain/
```

**The conventions that make it correct** (`internal/domain/README.md`):

- **Fields are unexported, exposed via getters.** Outside code cannot bypass an invariant.
- **Pointer getters/setters copy with `ptr.Copy`** so internal state never leaks by
  reference.
- **Validation failures wrap a named sentinel** with `xerrors.Wrap(ErrInvalidEmail, msg)`.
- **The layer is pure:** no `time.Now()`, no `uuid.New()`, no I/O, no context in domain
  logic. Time and IDs arrive as constructor arguments.

The constructor is the shape every aggregate follows — validate, then build:

```go
// internal/domain/user/user_domain.go  (excerpt — see the file for the full body)
func New(id uuid.UUID, firstName /* … */ string, /* … */ ) (*User, error) {
 if id.IsNil() {
  return nil, xerrors.Wrap(ErrInvalidID, "id is required")
 }
 if err := validateProfileFields(firstName /* … */); err != nil {
  return nil, err
 }
 // … updatedAt/deletedAt ordering checks …
 return &User{id: id, firstName: firstName /* … */, building: ptr.Copy(building)}, nil
}
```

Mutations are methods that re-check invariants (e.g. `UpdateProfile`, `MarkAsDeleted` — each
calls `ensureNotDeleted` first). Read the real file: it is the canonical template for any
future aggregate.

**Verify:**

```bash
make gen-api                        # regenerate the repository mock
go test ./internal/domain/user/...
```

---

## Step 5 — Infrastructure layer

**Goal:** implement the domain Repository interface by writing queries with the generated DAO.
**No spec file** — this layer is derived from the interface + the generated DAO.

**Files:**

- `internal/infrastructure/rdb/repository/user/user_repository.go` — implements the domain
  `user.Repository` (Create / FindByID / Update / active listing / keyword search / count). User keeps
  the keyword search on the Repository rather than splitting a QueryService — the read side returns
  entities, not a separate projection.
- `internal/infrastructure/rdb/repository/user/user_lock_repository.go` — the implementation of `user.LockRepository`.
- `*_test.go` — integration tests against a **real DB** with transaction rollback (via the
  rdb `testkit`). Leave out `user_access_test.go` and `user_access_outbox_test.go`: they run on the roles and the coupons.
- `userfixture/` — inserts users for the tests.

Copy the prefecture repository too. It uses the DAO that Step 3 generated from the migration you copied:

```bash
cp -R ../user-reference/internal/infrastructure/rdb/repository/prefecture internal/infrastructure/rdb/repository/
```

**The conventions that make it correct** (`internal/infrastructure/rdb/README.md`,
`pgerror/README.md`):

- **Every error the DAO returns is normalized through `pgerror`** (`NormalizeError`, or `NormalizeExecResult` for an update) so PostgreSQL
  SQLSTATEs become `apperror` values (`gorm.ErrRecordNotFound → ErrNotFound`, unique violation →
  `ErrConflict`). Outer layers decide by the `apperror` value. The PostgreSQL error stays in the chain, where the
  transaction manager reads its code to decide whether to retry.
- **Each method opens a tracer span** (`r.tracer.Start(ctx)` / `defer endSpan()`).
- **Generated models never leak.** Rows are converted to domain entities (repository) or DTOs
  (query service) before returning. The query service may skip the domain and project
  straight to a DTO.

The repository method shape — span, DAO operation, normalize, convert:

```go
// shape only — see user_repository.go for the real body
func (r *repository) Create(ctx context.Context, u *user.User) error {
 ctx, endSpan := r.tracer.Start(ctx)
 defer endSpan()
 q := query.Use(driver.Gorm(ctx, r.db))
 return pgerror.NormalizeError(q.User.WithContext(driver.WithQueryName(ctx, "user.create")).
  Omit(q.User.DeletedAt).
  Create(&model.User{
   ID: u.ID(), FirstName: u.FirstName(), /* … every other column … */
   CreatedAt: u.CreatedAt(), UpdatedAt: u.UpdatedAt(), // columns with a DB default: set or Omit
  }))
}
```

Register the implementations with `fx.Provide` in
`internal/di/module/persistence.go` (a `sample-api` marker block — Step 8).

**Verify:** needs the test DB migrated (Step 2b):

```bash
go test ./internal/infrastructure/rdb/repository/user/...
```

In a `git worktree`, leave this to `make go-test` in Step 11: a bare `go test` does not get the name of your slot's database.

---

## Step 6 — Usecase layer

**Goal:** implement the application service from `docs/spec/usecase/user.md`: orchestrate domain + repository +
boundaries, and return DTOs. No business *rules* are invented here — this layer coordinates.

**Files (in `internal/usecase/user/`):**

- `user_usecase.go` — the `Usecase` interface + `usecase` struct + `New` constructor. The real file also takes purchase,
  coupon and identity dependencies. Leave them out, with the lines of `CreateUser` and `DeleteUser` that use them.
  The transaction callback of `CreateUser` then ends with `return nil` once the user is created.
- `feed_cursor.go` — encodes and decodes the cursor of the feed.
- `event/withdrawn.go` — the payload of the event that `DeleteUser` writes to the outbox.
- `event/payload_parity.yaml` — declares how that payload corresponds to the aggregate. Copy it as it is.
- `prefectures/prefectures.go` — resolves the prefecture names of a list of users.
- `search/user_search_usecase.go` — the keyword-search service. It reads through the domain
  `user.Repository`.
- `mock/…gen.go` — generated mocks for the usecase interfaces (for controller/integration
  tests).
- `*_test.go` — table-driven, domain repositories mocked.
- `internal/usecase/boundary/authz/action.go` — the four `ActionUser*` constants, which the reset removed, and their cases
  in `action_test.go`.

**The conventions that make it correct** (`internal/usecase/README.md`,
`boundary/README.md`):

- **Return DTOs, never domain entities.** Map `*user.User` → `UserView` before returning.
- **Time and transactions come through boundaries**, not the stdlib: `u.clock.Now()` (not
  `time.Now()`) for the current time, `u.txm.Do(ctx, fn)` for transaction boundaries. Every
  non-deterministic or external dependency arrives as a `boundary/` interface. Determinism and
  testability depend on this.
- **The usecase owns the transaction boundary**; the domain knows nothing about `tx`.
- **Orchestrate, don't re-implement rules.** Calling a domain behavior method is fine;
  encoding a new invariant here is not — that belongs in the domain.

Shape of a write use case — obtain time from the clock boundary, then run inside a transaction:

```go
// shape only — see user_usecase.go for the real body
func (u *usecase) CreateUser(ctx context.Context, dto *CreateParamsDTO) (UserView, error) {
 ctx, endSpan := u.tracer.Start(ctx); defer endSpan()
 now := u.clock.Now()                                   // boundary, not time.Now()
 // … u.txm.Do(ctx, func(ctx) { user.New(...now...); u.repo.Create(...) }) …
 return toUserView(entity /* … */), nil                 // DTO out
}
```

**Verify:**

```bash
make gen-api                          # regenerate usecase mocks
go test ./internal/usecase/user/...
```

---

## Step 7 — Controller layer

**Goal:** implement the OpenAPI-generated `ServerInterface` — one handler method per
`operationId` — plus the CLI job. **No spec file** — derived from the generated interface +
the usecase interface.

**Files:**

- `internal/controller/handler/v1/users/v1_users_handler.go` (+ `detail/`, `feed/`, `search/`
  subpackages mirroring the URL structure) — the `server` struct, the `BindHandler`
  constructor, the handler methods, and the presenter functions (`toUserResponse`, …). The real `detail` handler deletes
  through `internal/usecase/withdrawal`, which the reset removed. Drop that dependency from `server` and
  `BindHandler`, in the tests too, and call `DeleteUser` of the user usecase instead.
- `internal/controller/job/usercount/user_count_job.go` — a CLI batch job (not HTTP): parses
  flags, calls the usecase, logs. No `os.Exit` (the runner owns process exit).
- `*_test.go` — usecase mocked.

`GET /v1/users/me` needs the internal user ID, which the identity link resolves. Without that link it returns an error for
a real token. Its tests still pass, because they set the ID themselves.

**The conventions that make it correct** (`internal/controller/handler/README.md`):

- **`BindHandler(echo, tracerFactory, usecase)`** builds the `server`, then registers via
  `gen.NewStrictHandler` + `gen.RegisterHandlers`. This is the canonical reference snippet in
  the handler README. The observability `StrictMiddleware` passed there opens the controller
  span, so the handler body does not.
- **One method per `operationId`, name-matched 1:1** with the generated `ServerInterface`.
- **The handler body is a pure template:** parse request → call **one** usecase
  method → convert the DTO to the OpenAPI response type → return. No business logic, no infra
  access, no manual status codes (apperror → HTTP status is automatic).
- **HTTP vocabulary stays in the controller.** Convert OpenAPI types to domain types via
  `internal/controller/conv` (e.g. `conv.UUID`) so `http.*` / `openapi_types.*` never reach
  the usecase.

```go
// shape only — see v1_users_handler.go for the real body
func (s *server) GetUsers(ctx context.Context, req gen.GetUsersRequestObject) (gen.GetUsersResponseObject, error) {
 page, err := paging.NewPageFrom1Based(req.Params.Page, req.Params.PerPage)
 // … list, err := s.uc.<ListMethod>(ctx, …) …
 return gen.GetUsers200JSONResponse(/* mapped DTOs */), nil
}
```

**Verify:**

```bash
go test ./internal/controller/handler/v1/users/...
```

---

## Step 8 — Wire dependency injection

**Goal:** register the new providers/handlers in the Fx modules. These are the shared
`MARKER_FILES` the reset script strips — so re-adding the wiring inside `sample-api` marker
blocks keeps the feature self-contained and removable.

**Files (each edit lives inside `// sample-api:begin … // sample-api:end`):**

- `internal/di/module/controller.go` — `fx.Invoke(users.BindHandler, detail.BindHandler,
  feed.BindHandler, search.BindHandler)`.
- `internal/di/module/usecase.go` — `fx.Provide` the usecase constructors. `user.New` takes a `Deps` struct, so
  wrap it as `provideUserUsecase` does, without the dependencies you left out.
- `internal/di/module/persistence.go` — `fx.Provide` `user.New`, `user.NewLockRepository` and
  `prefecture.New`. Leave out `user.NewRoleRepository`.
- `internal/di/module/job.go` — register the `usercount` job.

```go
// internal/di/module/controller.go
fx.Invoke(
 health.BindHandler,
 // … core handlers …
 // sample-api:begin
 users.BindHandler,
 detail.BindHandler,
 feed.BindHandler,
 search.BindHandler,
 // sample-api:end
),
```

**Why:** DI is the only place these layers meet; there is **no business logic here**. The
marker comments are what let `make setup-remove-sample-api` cleanly excise the sample in the original repository.

---

## Step 9 — Integration tests

**Goal:** verify the HTTP boundary end-to-end with the usecase mocked — Router → Middleware →
Handler → Presenter.

**Files:** `internal/integration/v1_users_test.go`,
`v1_users_detail_test.go`, `v1_users_me_test.go`, `v1_users_search_test.go`, `v1_users_feed_test.go`.

In `v1_users_detail_test.go`, leave out `TestV1UsersDetail_WithdrawalClosesStreams_Integration`: it tests the removed
inquiry and worker samples.

In this file and in `v1_users_me_test.go`, call `BindHandler` without the withdrawal usecase, as in Step 7.

**Why these are different from Step 5's tests:** they boot a real Echo server via `httptest`
but **mock the usecase** (`internal/integration/README.md`). They are not DB tests — they
prove the HTTP wiring (status codes, JSON shape, path/param parsing, auth header handling),
which mocked unit tests of the handler cannot fully cover. One subtest per `operationId`.

**Verify:**

```bash
go test ./internal/integration/...
```

---

## Step 10 — The event-driven side (optional)

**Goal:** see the other entry point into the usecase layer. Everything so far was driven by an HTTP
request; withdrawal additionally emits a domain event that a **worker** consumes.

The reset removed this worker as well, so read this step in the reference worktree, and run it there if you want to see it
work. To run it in the reference worktree, acquire a DB slot there first (`make slot-acquire`), and free it with
`make slot-free` before you remove the worktree.

The withdrawal usecase there writes
`user.withdrawn.v1` to the outbox **inside the same transaction** as the deletion, so the event
cannot be lost, nor emitted for a withdrawal that rolled back. From there:

|#|Piece|File|
|---|---|---|
|①|business `Handler` — decode, classify, call the usecase|`internal/controller/worker/withdrawalarchive/withdrawal_archive_handler.go`|
|②|`Consumer` / `FailureHandler` adapter|`internal/infrastructure/queue/sqs` (constructed in DI, not here)|
|③|`Worker` — bundles name / consumer / handler / failure handler|`internal/controller/worker/withdrawalarchive/withdrawal_archive_worker.go`|
|④|registration|`withdrawalArchiveRegistration()` in `internal/di/module/withdrawalarchive.go`, called from `worker.go` on a `sample-api` marker line|
|⑤|broker client + adapter config|`internal/di/module/withdrawalarchive.go`|
|⑥|env|`CONSUMER_QUEUE_*` in `env/.env`|

**Why the adapter is built in DI rather than in the worker package:** the controller layer must not
import infrastructure (depguard enforces it), so the worker receives an already-constructed
`Consumer` and never learns which broker it is reading from. Same rule that keeps the HTTP handler
away from a repository.

**Two things worth opening the code for:**

- **Idempotency.** Delivery is at-least-once, so this handler will sometimes run twice for one
  withdrawal. Rather than detect the repeat, the *operation* is made idempotent: the object key is
  derived from the user ID alone and the body is the payload unmodified, so a second run writes
  identical bytes. That is stronger than propagating an idempotency key, which only works if the
  downstream honours it.
- **Selection.** One queue carries every event the outbox emits, so the handler checks the
  `event_type` attribute first and acks anything else without processing it. Treating a foreign event
  as a failure would route every purchase event to the DLQ.

**Verify** — three terminals (`make serve`, `make outbox-relay`, `make worker
NAME=withdrawal-archive`), then withdraw a user. The full recipe, with what to watch at each hop, is
in
[`internal/controller/worker/withdrawalarchive/README.md`](../../internal/controller/worker/withdrawalarchive/README.md).

---

## Step 11 — Full verification

**Goal:** prove the rebuilt feature is correct, formatted, and meets the coverage gate.

```bash
make go-fix    # gofmt + golangci-lint --fix
make go-lint   # golangci-lint (full config)
make go-test   # all tests, no cache; needs the test DB migrated
```

**Coverage:** `make go-test` must not drop coverage; new/modified packages must exceed **90%**
(`make cover-gate` enforces 90% of the total in CI). Generated packages (`gen`, `cmd`, `mock`,
`apperror`, `scripts`) are excluded from the calculation.

To check it locally, run `make go-test-cover-ci` first: it writes the profile that `make cover-gate` reads.

If a package is short of 90%, add the missing branch tests before moving on — this is part of
the Definition of Done, not an optional polish.

---

## Recap

|Step|Layer|Key files|The "why" in one line|Verify|
|---|---|---|---|---|
|0|reset|`make setup-remove-sample-api`|The manifest is the feature's table of contents|tree compiles without User|
|1|spec|`docs/spec/{domain,usecase}/user.md`|lean A: only the inner two layers are spec-driven|`/verify-spec user`|
|2|contracts|`openapi/**`, `database/migrations/**`|OpenAPI-first + append-only migrations|`make db-*-migrate-up`|
|3|generate|`make gen-api` / `make gen-query`|Change the contract, never the generated output|files appear under `gen/`|
|4|domain|`internal/domain/user/**`|Unexported fields + `ptr.Copy` + sentinel errors + purity|`go test ./internal/domain/user/...`|
|5|infra|`internal/infrastructure/rdb/repository/user/**`|`pgerror.NormalizeError` + tracer span + no type leak|`go test ./…/user/...` (DB)|
|6|usecase|`internal/usecase/user/**`|DTOs out; time/tx via boundaries; orchestrate only|`go test ./internal/usecase/user/...`|
|7|controller|`internal/controller/handler/v1/users/**`, `job/usercount/**`|One method per operationId; handler is a pure template|`go test ./…/users/...`|
|8|DI|`internal/di/module/*.go`|The only place layers meet; marker blocks keep it removable|`make go-lint`|
|9|integration|`internal/integration/v1_users*_test.go`|HTTP boundary with usecase mocked|`go test ./internal/integration/...`|
|10|worker|`internal/controller/worker/withdrawalarchive/**`|A second entry point into the usecase layer; the operation itself is idempotent|`make worker NAME=withdrawal-archive`|
|11|verify|`make go-fix` / `make go-lint` / `make go-test`|90% floor is part of Done|`make cover-gate`|

---

## Where to go next

- **Automate it.** With the `.claude/` skills, this entire flow is
  `/scaffold-endpoint user` (which chains `verify-spec` → `scaffold-domain` →
  `scaffold-infra-db` → `scaffold-usecase` → `scaffold-controller` →
  `scaffold-integration-test`). This tutorial is the manual ground truth those skills encode —
  read it once, then let the skills do the typing.
- **Check for drift.** After any multi-layer change, `/back-prop` and `/arch-check` confirm
  the READMEs and code still agree.
- **Add a second feature.** You already copied the domain and the repository of `prefecture`; writing its usecase and its
  list endpoint (`GET /v1/prefectures`) is the natural next exercise.

## Maintenance note

This tutorial references the **real** User implementation rather than transcribing it, so the
canonical files stay the single source of truth. If you rename a layer file or change a
convention, the drift surfaces here too — run `/back-prop` to catch it.
