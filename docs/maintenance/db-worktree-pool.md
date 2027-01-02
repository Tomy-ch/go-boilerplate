# Shared Infra and the DB Slot Pool (parallel worktree development)

The mechanism that lets several git worktrees (and the main checkout) use a **single shared infra**
in parallel without colliding. Compose services are split into two layers:

- **infra layer** — the services that can only run on fixed ports (`database` 5432 / `observability`
  3000, 4317, 4318, 3200 / `garage` 3900, 3902). They live in the fixed compose project
  `gobp-shared`, with **one instance for all checkouts**.
- **app layer** — `api_server` / `mock_auth_server`, which every checkout needs for itself. They are
  split into a per-checkout compose project and started in parallel on shifted host ports.

Worktree separation of the DB is "a different database inside the same instance"
(`wt<N>_local` / `wt<N>_test`), not "a different container on a different port". That removes the
need to allocate a host port per DB, so neither "another worktree holds 5432, so `make go-test` cannot
run" nor "the main checkout's serve collides with a worktree's DB" can happen. For o11y, sharing is
an advantage: the traces / metrics / logs of every checkout land in a single Grafana.

## The invariant: database : worktree = 1 : 0..1

**No database is ever reached from two places.** A worktree is free to take a slot or not, but a
worktree that takes none owns *no database* — it does not fall back to the default `local` / `test`.

| Who | Owns |
| --- | --- |
| main checkout holding no slot | `local` / `test` / `gen_schema` |
| any checkout holding slot N | `wt<N>_local` / `wt<N>_test` / `gen_schema_wt<N>` |
| worktree holding no slot | nothing — targets that touch a database fail |

Falling back to the defaults would put the main checkout's databases under two owners, and it would
do so *silently*: the failure surfaces later as a test that passes against another branch's
migrations, or as a generated artifact rebuilt from a schema someone else was mid-migration on.
`make require-db-owner` (`.makefiles/database/pool.mk`) is therefore a prerequisite of every target
that resolves a database name — `db-migrate-*` / `db-seed` / `db-drop-tables` / `db-ensure` /
`dump-schema`, plus `make go-test` / `go-test-cached` / `gen-test-repo` (a host-run `go test` reads
`DB_NAME_TEST`) and `make serve` / `serve-build` / `serve-build-clean` and their `dev-up` counterparts
(the app container reads the resolved `DB_LOCAL`). The check lives in `internal/cli/dbslot`. A linked worktree is identified by the
`git-dir` ≠ `git-common-dir` split, so the main checkout and CI pass through untouched. The exception
is a `.gobp-db-slot` that disagrees with the lease — it declares databases this checkout holds no lease
for, or names other than those of the leased slot. The check then fails in the main checkout too,
because `make` takes the database names from that file. The cases where `git` cannot answer at all are
not treated alike: a directory that is no repository passes through, since it cannot be a worktree,
while a directory that *is* a repository fails when `git` is not installed or will not report its
layout — a worktree cannot be ruled out there, and falling back silently is precisely what this guard
exists to prevent. `db-migrate-ci-down` and `db-migrate-ci-down-%` also run in the tool-runner
containers, which have no `git`. The target that starts the container makes the check first and only
then passes `--allow-no-git` into it; called directly on a host, the two fail without `git` like the
rest.

The targets that take `DB` also pass that name to the check, inside the recipe, and stop unless it is
one of the databases this checkout owns. A prerequisite runs once per `make` invocation and `make`
fixes `DB_LOCAL` / `DB_TEST` when it starts, so in `make slot-free db-local-reinit` neither would
notice that the slot has changed. Run `slot-*` and the database targets as separate `make`
invocations. The same check takes the in-use lock described below, so the slot cannot change hands
before the recipe ends. This covers the ordinary development targets, `db-migrate-ci-down` and
`db-migrate-ci-down-%`. `db-migrate-ci-up`, `db-seed-ci`, `sql-fix-collation-ci` and a direct
`go run ./cmd/` take whatever name they are given, because CI brings its own database.

The consequence to know about: in a worktree, `make go-test` fails until you run `make slot-acquire`.
That is the point — before this guard it quietly ran against the shared `test` database.

## How it works

- **infra layer** = the fixed compose project `gobp-shared` (`GOBP_DB_SHARED_PROJECT`). A worktree
  gets a different default compose project name per directory, so the shared side is pinned to an
  explicit fixed name. `make infra-up` starts it; `make serve` / `make job` / `make worker` also call
  it idempotently first. While another checkout is in use, an already-running container is
  left alone rather than re-created (see Caveats).
- **app layer** = `APP_PROJECT`: `gobp-app-<directory name>` in a main checkout that holds no slot,
  `gobp-wt-N` when one is held. `docker-compose.attach.yaml` is overlaid so the shared infra is reached through
  `host.docker.internal` on its host-published ports (`DB_HOST` / `ENDPOINT_OTLP` /
  `ENDPOINT_OBJECT_STORAGE` are overridden as runtime env; `loader.go` gives runtime env priority
  over `env/.env`). A linked worktree that holds no slot has no app project, because `make serve`
  refuses to start one there.
- **slot N** = the database-name pair `wt<N>_local` / `wt<N>_test` inside the shared DB (MAX 12 by
  default = wt1–wt12), plus the throwaway `gen_schema_wt<N>` that schema generation rebuilds.
  Acquiring a slot is an **opt-in for parallel work**: the main checkout needs none, and a worktree
  that wants no database need not take one. What a worktree cannot do is use a database it does not
  own (see the invariant above).
- **implementation** = the host-run Go CLI `cmd/db-slot` (core in `internal/cli/dbslot`), which owns
  lease decisions, database creation, and compose startup in a testable form. The make targets call
  `go run ./cmd/ db-slot <sub>`.
- **lease** = the lock directory `${GOBP_DB_POOL_DIR:-~/.cache/gobp-db-pool}/slot-N.lock` on the
  host. A new acquisition relies on the atomicity of `os.Mkdir`, stale reclaim seizes ownership
  atomically via `rename`, and every step that checks an owner and then writes — the acquire scan,
  re-acquiring a held slot, the heartbeat, and release — runs under one `flock`, so two worktrees never
  double-lease the same slot and a late heartbeat never overwrites the next owner. `meta` is replaced
  by `rename`, so a reader never sees it half-written. `meta` (owner / heartbeat / branch) is `0600`,
  and a pool dir pointing at a symlink is rejected as a pre-read attack countermeasure.
- **runtime environment guard** = db-slot refuses to run when `APP_ENV` is a deploy environment
  (dev/stg/prd), since it creates and destroys databases and is therefore dev/test only. The test
  configuration in `internal/config` likewise ignores the DB_NAME override in deploy environments.
- **slot record** = acquire writes `.gobp-db-slot` (gitignored) at the worktree root. `make`
  `-include`s it, overriding the defaults from `.makefiles/docker/compose.mk` and propagating to
  every target:
  - `DB_NAME_LOCAL` / `DB_NAME_TEST` = `wt<N>_local` / `wt<N>_test` (default `local` / `test`; a
    host-run `go test` connects through the shared DB on localhost:5432 to its own worktree database
    under this name — read by the test configuration in `internal/config`; the test targets set it from
    the resolved `DB_TEST`, and refuse an `APP_ENV` that would make the configuration ignore it). The app container does not
    read this key: it takes the resolved `DB_LOCAL` that `db-slot env` emits, the same way it takes the
    Realtime names
  - `API_HOST_PORT` = `8080+N` / `MOCK_AUTH_HOST_PORT` = `2010+N` / `DLV_HOST_PORT` = `2345+N` /
    `PPROF_HOST_PORT` = `6060+N` (every app-layer host port is relative to the slot number)
  - `SERVE_PROJECT` = `gobp-wt-N` (the app layer's compose project = `APP_PROJECT`)
  - `COMPOSE_PROJECT_NAME` = `gobp-shared` (moves the default project to the infra layer so DB
    tooling — migrate / seed / psql / gen — runs on the shared infra's network; `compose.mk` sets the
    same default even when no slot is held)
- **persisted data that follows the shifted ports**: a host port is not only something to connect to —
  it can also be *stored* in the database. The JWT issuer is one such value: the mock auth server
  publishes on `2010+N`, so the `iss` of the tokens it issues shifts with the slot, and the
  row that the resolver matches on `(issuer, subject)` has to shift with it — with a
  pinned literal, every authenticated endpoint answers 401 in a worktree that holds a slot. The seed
  file therefore stores `${AUTH_ISSUER}` instead of the URL and `make db-seed` passes this slot's value
  in (see `database/seed/README.md`), so `db-reinit` / `db-seed` / `slot-acquire` all leave an identity
  that matches the environment. Data of this kind that you add later has to follow the slot the same
  way, rather than pinning the default port. Like the database name, the value reaches a host-run
  `go test` only through `make` (`make go-test` / `go-test-cached` export it) — run DB-backed tests through
  those targets, since a bare `go test` gets neither `DB_NAME_TEST` nor the slot's issuer.
- **extension bootstrap**: after `CREATE DATABASE` (guarded by an existence check) for
  `wt<N>_local` / `wt<N>_test`, acquire sets the `pg_trgm` extension on each database (a
  dynamically created worktree database needs it set explicitly). The rebuild that follows prepares the
  roles and the ownership with the same SQL that the init script runs on `local` / `test`
  (`docker/database/sql/lib/prepare-database.sql`). Timezone is *not* set per database: the `database` service's `TZ` is written into
  `postgresql.conf` at `initdb` time, so it is the cluster default and a database created later
  inherits it. The consequence is that a shared volume initialised before `TZ` was set keeps its old
  cluster default, and a slot leased in it shows that timezone in `psql` — the application is
  unaffected, because it sets the timezone per connection in the DSN. To pick the new default up,
  recreate the volume (`docker compose -p gobp-shared down -v` → `make db-init`) once every slot has
  been freed; the volume is shared by every worktree. See `env/README.md` (Changing the Timezone).
- **schema safety**: after acquiring, acquire rebuilds `wt<N>_local` / `wt<N>_test` to the current
  branch's schema via drop → migrate → seed. Inheriting a slot another branch used is therefore safe.
- **schema-generation isolation**: `dump-schema`, `gen-db-schema` and `gen-dao` (behind `make gen-query`) read
  neither the shared `local` nor your own working database. They drop a throwaway database (`SCHEMA_GEN_DB` —
  `gen_schema_wt<N>` when a slot is held, `gen_schema` for the main checkout), create it again from
  *this* branch's migrations, and read that. Deterministic output needs an unconditional
  drop → migrate immediately before it, which cannot be aimed at a working database — it would wipe
  the seed on every `gen-query` and pull the tables out from under a running `make serve`. Because
  the throwaway database is per-owner like every other one, and its name comes from the held lease
  rather than from a `make` variable, two checkouts running `make gen-query`
  at the same time no longer rebuild the same database underneath each other. One generation runs at
  a time per throwaway database. A second one in the same checkout waits until the first has written
  its files, and resolves the database name only once for all of its steps. The lock is an flock on a
  per-user file whose location does not depend on `GOBP_DB_POOL_DIR`, so it does not outlive the
  processes that hold it. While a generation runs, its slot cannot be released, and no other worktree
  can lease it. This is a local-only guard: CI migrates a fresh postgres service and calls `dump-schema-ci`,
  `gen-dao-ci` and `gen-db-schema-pages-ci` directly, so it never takes this path.
- **in-use lock**: every target that checks the ownership of a database inside its recipe, and
  `make realtime-reset`, holds a shared lock on the slot from that check until the work ends. `db-init`
  and `db-reinit` hold it across all of their steps, and `slot-acquire` holds it across every step after
  the lease. While it is held, `slot-free`, `slot-release` and `slot-acquire` in this checkout stop without
  changing the slot or its databases, and no other worktree
  can lease the slot. The targets do not block each other. A main checkout that holds no slot takes the
  lock for its default databases, so it cannot switch to a slot in the middle of a target. The lock is an
  flock on a per-user file whose location does not depend on `GOBP_DB_POOL_DIR`. It is found through `HOME`,
  so checkouts that share a registry must run with the same `HOME`, and the file must not be deleted while
  a target is running. It ends with the processes
  on the host, so a tool-runner container that outlives them is not covered.
- **release**: `slot-free` stops the containers of this slot's app project (`gobp-wt-N`) before
  deleting the lease and `.gobp-db-slot`. The databases are kept warm for the next tenant.
  It exits non-zero, and can be retried, in four cases. When a schema generation or a database
  target is using the slot, it changes nothing. When it cannot tell who holds the slot (the lock, the lease, or the slot file cannot
  be read, or the lease is gone while the app still runs), it leaves the containers, the lease, and the slot file as they are. When the containers do not stop, it
  keeps the lease and the slot file, so a retry starts again from the stop. When the lease
  cannot be released or the slot file cannot be deleted, it reports which one. A directory left over from
  a lease that was already released is only a warning.
- **safe stale reclaim**: a lease whose heartbeat has exceeded the TTL (1800 seconds by default,
  `GOBP_DB_POOL_TTL`) can be re-acquired by another worktree, so a crashed worktree does not hold a
  slot forever. Free slots are taken first; a stale lease is reclaimed only when no slot is free. A free
  slot goes through the same two checks, because a container or a connection can outlive the lease.
  Because the heartbeat is sent only by `make slot-acquire` and at the end of `make serve` / `make dev-up`, a slot whose
  app is left running also goes stale once the TTL passes. Before rebuilding the databases, therefore, two checks confirm
  the slot is genuinely unused; if it is in use, the slot is skipped rather than destroyed:
  1. the app project (`gobp-wt-N`) has no running container
  2. `pg_stat_activity` shows no connection to that slot's databases

  Connection pools drain when idle, so check 2 alone would miss a worktree that is serving.
  Conversely check 1 alone cannot catch a host-run `go test`, so both are used. Neither catches a
  database target that has not connected yet; the in-use lock does.

## Usage

A main checkout that takes no slot reaches the shared infra with a plain `make serve`.

```sh
make serve           # start the shared infra and the app as gobp-app-<dir> → curl localhost:8080
make serve-stop      # stop only this checkout's app (the shared infra stays up)
make infra-up        # start just the shared infra
make infra-down      # stop the shared infra (affects every checkout)
```

Acquire a slot when working in a worktree in parallel.

```sh
make slot-acquire    # lease a free slot and create/rebuild this worktree's databases
make go-test            # connects from the host through localhost:5432 to wt<N>_test
make dev-up          # start the app as gobp-wt-N → curl localhost:$API_HOST_PORT (DB is the shared wt<N>_local)
make slot-status     # show slot occupancy (database names / API ports)
make slot-free       # release only the slot (databases stay warm, the worktree stays)
```

**In a worktree, start the app with `make dev-up`.** It starts whatever part of the shared infra is
missing or stopped and never re-creates a running container; `make infra-start` does the same for the
infra alone. `make serve`, `serve-build`, `serve-build-clean`, `infra-up`, `tools` and `all` are for
humans. From the main checkout they also bring the shared infra in line with that checkout's definition,
which can re-create the PostgreSQL, garage and queue emulators every checkout shares and drop their open
connections. While another checkout is in use, or when that cannot be determined, they start without
re-creating and say so; from a linked worktree they never re-create. To apply a definition change anyway,
run `make infra-up INFRA_NO_RECREATE=` once every checkout can afford the interruption. AI agents are
denied these targets and `make infra-down`.

Use `slot-release` when the work is done and the worktree itself is being retired. It stops the app
and removes locally built images, releases the slot, and removes the worktree, in that order.

```sh
make slot-release    # stop app + remove images → release the slot → remove the worktree
```

The order cannot be rearranged. Once `slot-free` deletes `.gobp-db-slot`, this worktree no
longer has an app project, so releasing first would leave its images behind. Without a slot, the first
step is skipped. `git worktree remove` deletes the cwd along with everything else, so it must come
last. Git refuses the removal when uncommitted or untracked files remain, which is why `--force` is
not passed. Its first step runs before that check, so a later failure leaves the app stopped and its
images removed. The worktree stays, and whether the lease and the slot file remain depends on the step
that failed. Run by mistake in the main checkout, it exits with an error without doing anything.

## Environment variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `GOBP_DB_POOL_DIR` | `~/.cache/gobp-db-pool` | Where the lease registry lives (a symlink is rejected). One PostgreSQL instance accepts one registry: slot-acquire stops when the instance is recorded under another one. To move the registry, free every slot, then run go run ./cmd/ db-slot move-registry with the new value set. |
| `GOBP_DB_SHARED_PROJECT` | `gobp-shared` | Fixed compose project name of the shared infra |
| `GOBP_API_POOL_BASE` | `8080` | Base for `API_HOST_PORT` (slot N = base + N) |
| `GOBP_MOCK_AUTH_POOL_BASE` | `2010` | Base for `MOCK_AUTH_HOST_PORT` |
| `GOBP_DLV_POOL_BASE` | `2345` | Base for `DLV_HOST_PORT` |
| `GOBP_PPROF_POOL_BASE` | `6060` | Base for `PPROF_HOST_PORT` |
| `GOBP_DB_POOL_MAX` | `12` | Number of slots (= the cap on concurrent parallel work) |
| `GOBP_DB_POOL_TTL` | `1800` | Heartbeat grace period for the stale decision (seconds) |

## Caveats

- **Blast radius of a shared instance**: every checkout shares one Postgres / o11y / object storage.
  Databases are isolated, so DDL cannot cross a database boundary, and `db-init` / `db-local-reinit` /
  `db-test-reinit` now resolve their target from the slot you hold rather than hardcoding
  `DB=local` / `DB=test` — so they rebuild your own databases. Passing `DB=` explicitly does not
  get around this: a name this checkout does not own is refused. `make infra-down` likewise stops every checkout.
- **Parallel tests contend over establishing connections, not over capacity**: when tests run at the
  same time, packages unrelated to your change fail with `failed to ping DB`, while `too many clients`
  never appears. The instance has connections to spare; what saturates is how many are being
  *established* at the same instant, and the ping budget expires while they queue. It does not take two
  worktrees — running `make go-lint` and `make go-test` at the same time in a single checkout is enough. The test path is already tuned against this: see `DBCONN_MIN_CONNS`
  and `DB_PING_TIMEOUT` in `env/README.md` for what `ci` sets and why, mirrored by the test
  configuration in `internal/config` for the paths that do not load an env file. To diagnose a
  recurrence: `pgrep -fl "go test"` then
  `lsof -a -p <pid> -d cwd` identifies which checkout is running tests, sampling `pg_stat_activity`
  shows whether the peak is a momentary spike rather than a plateau, and a re-run with `go test -p 1`
  that comes back green means the failure was load rather than the change under test.
- **Re-creation of the infra layer**: compose decides whether a container is current by hashing its
  resolved service definition, and that hash includes bind-mount sources and build contexts as
  *absolute* paths. Every worktree resolves them under its own directory, so the hash differs
  between checkouts of the very same commit — re-creation is the norm, not a branch-divergence edge
  case. `database`, `garage`, `elasticmq` and `goaws` are affected, because each bind-mounts files from the
  checkout; `observability` is not, because it mounts nothing. An `up` against
  `gobp-shared` from a worktree therefore passes `--no-recreate` (`INFRA_NO_RECREATE` in
  `.makefiles/docker/compose.mk`), which keeps a container another checkout is using rather than
  replacing it. The cost is that a *legitimate* definition change, such as a new image digest pin,
  no longer takes effect on its own: run `make infra-up INFRA_NO_RECREATE=` at a point where every
  checkout can afford the interruption. An edit inside a mounted file such as `garage.toml` does not
  change the definition, so it needs `make infra-down && make infra-up`. The same applies to the `tools`
  profile, so `docs_server` keeps serving the `docs/` of whichever checkout first created it.
  In the main checkout, the targets for humans pass the flag only while another checkout is in use, or
  when that cannot be determined. Otherwise the flag stays empty there and compose re-converges on a
  definition change as usual. `make dev-up` and `make infra-start` always pass it.
- **Object storage is shared**: the `garage` bucket is common to every checkout (unlike a database it
  has no schema, so it does not break across branches). Point a branch at a different
  `OBJECT_STORAGE_BUCKET` to isolate it. The access key is shared the same way — `garage_init` imports
  it under one fixed key name from the running checkout's `env/.env`, so a branch that edits
  `OBJECT_STORAGE_ACCESS_KEY_ID` / `_SECRET_ACCESS_KEY` changes what every other checkout authenticates
  with. Isolate by bucket, not by credential.
- **The queue is shared and cannot be isolated by configuration alone**: `elasticmq` serves one set of
  queues to every checkout, and unlike the object-storage bucket, pointing `OUTBOX_QUEUE_URL` at a
  different name is not enough — ElasticMQ creates only the queues declared in
  `docker/elasticmq/elasticmq.conf` and expands no environment variables, so a name nothing declared
  is simply absent. Two checkouts running `make outbox-relay` at once therefore publish into the same
  queue, and whichever consumer reads first takes the message. Nothing consumes it today
  unless a worker is registered, in which case two checkouts running the relay do contend. To isolate a
  branch, declare an extra queue in `elasticmq.conf` and point `OUTBOX_QUEUE_URL` at it — the conf is
  read at start-up, so the change needs `make infra-down && make infra-up`, which interrupts every
  checkout. Per-slot queues are not pre-declared because the pool size is configurable
  (`GOBP_DB_POOL_MAX`), and a static list in the conf would silently stop covering the pool as soon as
  that value changed.
- **The Realtime Delivery emulators are shared instances that isolate by name.** Neither one needs a
  conf change or an `infra-down` to separate two checkouts, which is what distinguishes them from
  `elasticmq` above: `dynamodb_local` runs `-sharedDb`, so a single table namespace serves everyone,
  and `goaws` creates topics and queues at runtime (`docker/goaws/goaws.yaml` declares none). In both
  cases a branch isolates itself by choosing different names, and the `Resolver` in
  `internal/cli/dbslot` chooses them: it suffixes `REALTIME_TOPIC`, `REALTIME_QUEUE_PREFIX` and
  `REALTIME_TABLE_SUFFIX` with the slot and emits all three from `db-slot env`, so each worktree's
  serve subscribes to its own topic and reads its own tables (`realtime_event_log_local_wt<N>` and its
  two siblings, created by `make realtime-init` from the same value). `docker-compose.attach.yaml`
  reads those values instead of deriving them a second time, and — unlike the host ports — keeps no
  default of its own: it demands a value (`${REALTIME_TOPIC:?…}` and its two siblings). The no-slot
  name already has an owner in the embedded `env/.env` that `LoadRealtimeBase` reads, and `db-slot env`
  emits all three for every checkout that owns them, so a default here would be a copy that drifts the day
  `env/.env` is edited. Demanding the value also closes what a `:-` default is: a sink for the empty
  string, which compose would replace with the no-slot name and hand this worktree the main checkout's
  resource. A `docker compose` invocation that bypasses `make` therefore stops at interpolation instead
  of joining the main checkout's namespace in silence. A main checkout holding no slot still
  keeps the unsuffixed names, while a linked worktree holding no slot gets none. The table suffix is joined with `_` rather than the `-` the topic
  and queue use, because `REALTIME_TABLE_SUFFIX` admits only lowercase letters, digits and underscores.

  Both halves matter, and they fail differently when absent. Unsuffixed **tables** let one worktree
  read a stream another wrote. An unsuffixed **topic** fails more narrowly but more surprisingly: a
  wakeup for an unknown stream is a no-op, whereas a revocation is matched on `(subject, destination)`
  and every worktree's database is seeded from the same fixtures, so revoking a ticket in one window
  would close another window's connection for the same subject. `make realtime-smoke` isolates itself
  the same way, under a per-run random name it deletes on exit.
- **A slot's two stores are reset together.** Realtime Delivery allocates stream sequences in
  PostgreSQL and keeps the delivered events in the DynamoDB EventLog, so rebuilding one without the
  other leaves the allocator issuing numbers the log already holds. `Append` refuses that position —
  correctly, since a different event ID at the same sequence is a real conflict — and the relay's
  head-of-line blocking then stops that stream. Every path that rebuilds a **local** database
  therefore ends in `make realtime-reset`, which drops that checkout's three tables — `slot-acquire`,
  `db-local-reinit` and `db-init-local` alike, since the hazard follows the database rather than the
  slot. `db-reinit DB=<name>` rebuilds only the database it is given, so use `db-local-reinit` for a
  local one. `realtime-provision` creates them again on the next `make serve`; the test database has no
  paired store, so its rebuild does not carry the reset. Only streams with a fixed identifier can
  collide at all (a per-subject stream gets a fresh UUID from the reseed), which is what makes the
  failure rare enough to be confusing rather than obvious.
- `sql_editor` / `docs_server` / `mock_auth_server` sit in the `2000` range
  because none of them has a de-facto port of its own. The rule, and why that range is safe, are in
  [`local-environment.md`](local-environment.md).
- The wiring spans `docker/`, `internal/cli/dbslot`, and `.makefiles/`, so update this document
  whenever it changes.
