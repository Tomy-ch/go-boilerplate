# architest

`internal/architest` holds **only tests**: machine-verified checks of cross-cutting invariants that no
single package owns — layer dependency rules, and agreement between implementation, data and
documentation across the repository. It contains no production code.

## Role

A regular package's tests verify that package's behaviour. The invariants here have no such owner: they
hold *between* packages, or between code and a file that is not code at all (an OpenAPI spec, an `env`
file, a Dockerfile, a README table). Left to review, each one fails silently — the repository stays
green while a route quietly stops being served, or a timezone is propagated to three of four places.

Because the subject is a contract rather than a function, these tests have no production counterpart, and
the one-directional 1:1 mapping in [`docs/testing-conventions.md`](../../docs/testing-conventions.md)
makes no claim about them.

## Test Strategy

This package is not a layer, so no layer README governs it; per section 11 of
[`docs/testing-conventions.md`](../../docs/testing-conventions.md) its viewpoints live here. The
cross-cutting structure rules (`t.Parallel()`, subtest groups, assertions) still come from that document
— only the viewpoints below are local.

- **Name the sets being reconciled, and what each direction detects.** A contract test asserts a relation
  between two or more sets (`X == Y`, `Z ⊆ X`). Each direction catches a *different* mistake and is worth
  stating separately: one direction is usually the reason the test exists, while the reverse direction
  exists to fail loudly if the scan itself silently shrinks. A test that only says "these must match"
  leaves the next reader unable to tell which failure they are looking at.
- **Pin the scanning logic against synthetic sources.** A collector whose matching is non-trivial gets a
  companion `Test_collectXxx` / `Test_scanXxx` driving it over inline sources rather than the real tree.
  This is the viewpoint that keeps the others honest: a scanner that stops recognising a syntax shape
  reports "no violations" and stays green forever, so the scan's own coverage cannot be left to the
  repository's current contents. The real-tree walk that finds files stays outside this viewpoint: it
  reads the filesystem and has no syntax shape to recognise, so what gets a companion is the pure
  function it hands each file's lines to.
- **Report violations with their declaration site, in a stable order.** Findings carry the file (and line
  where meaningful) that declared them and are sorted before assertion, so a failure is deterministic and
  points at what to edit rather than at the invariant in the abstract. Collecting into a slice and
  asserting once also reports every violation together, which iterating a map with a per-item assertion
  cannot do in a reproducible order.
- **Pin each deliberate carve-out as a case of its own.** Generated files, `main` / `init`, a test file
  excluding itself from its own scan, and documented `t.Skip` forms are all *expected* not to trip a
  check. Asserting that explicitly is what distinguishes a carve-out from a hole opened later by
  accident.

Allowlists are deliberately avoided: an allowlist is itself a drift source, so an exception is either
expressed as a structural carve-out with a test pinning it, or it is a failure.

A **complete declaration owned by the subject** is not an allowlist, and the difference is worth
stating because the two look alike from here. An allowlist lives on the checking side and enumerates
what the check agrees to ignore, so nothing fails when it goes stale. A declaration lives beside the
code it describes, covers that code exhaustively *within the scope it declares* rather than by
exception, and is itself checked in both directions — a stale entry and an unclassified one both
fail. Read the scope, not the word: `payload_parity.yaml`'s `notification` kind declares that the
payload does not track its aggregate, so nothing about that payload's own fields is checked. `payload_parity.yaml` next to each
`Build*` is the current instance: it does not exempt a payload from the check, it is what the check
reads to know what that payload promised.

## Notes

- `TestMockConfigIsConfinedToTestSupport` and `TestEgressGuardBypassIsConfinedToTestSupport` tell test
  support from production code by one structural sign: the file imports `testing`. A helper that tests of
  other packages need therefore goes in a file that imports it, not in an exception to the check.
- `depguard` forbids `go/ast` here, so detection is text scanning over gofmt-normalised sources.
  Assuming gofmt's output (indentation depth, `var (` blocks at column 0) is what makes that tractable.
- `TestStrictMiddlewareRegistration` requires at least one generated strict handler, because the health
  probes remain after sample removal. It does not require one that declares `Idempotency-Key`: every such
  operation is a sample.
- `TestRawSQLIsConfinedInTests` reads the table names from `database/migrations`, and reports any string literal in a
  test where one of them follows `FROM`, `USING`, `JOIN`, `INTO`, `UPDATE` or `COPY`. That leaves out what a DAO
  cannot express — DDL, `SET`, `TRUNCATE`, `LOCK TABLE`, `SELECT NOW()`, system tables, tables that a test creates —
  without listing it. A `SELECT` that reads a system column such as `xmin` or `ctid` is left out as well, when the
  column and the table are in the same literal. This holds for the whole statement, so the ordinary reads in it are
  not reported either; `SELECT INTO` is reported. Tests that stay on raw SQL are excluded by location, and an excluded
  location that no longer holds such SQL fails the check. SQL whose table name is put together at run time is not
  seen, and neither is a constant of a production package that a test sends by name; the check of `fixed_sql.yaml`
  owns the fixed SQL that production sends.
- Helpers that several checks share for walking the tree and selecting files live in `walk_test.go`. The
  starting directories, the selection and the handling of an empty result stay in each check, because they
  differ on purpose. A check that outgrows one file keeps its contract test in `<contract>_test.go` and moves
  its source parsing, with the tests for it, to `<contract>_parse_test.go`.
- A check may legitimately match zero subjects — the code it scans may hold none. The scan-logic tests
  above are what keep a zero count from being indistinguishable from a broken scanner.
- **A `require.NotEmpty` canary over the subject set is only safe when that set survives sample removal.**
  Removing the sample APIs empties whole categories of subject — every request body, for instance, since
  the endpoints that carry one are all samples — so a canary guarding such a set turns `sample-removal-check`
  permanently red. Decide it per check by asking whether the set is non-empty *after* removal, never by
  copying a canary from a sibling: the sets differ, and a canary that is correct for routes is wrong for
  request bodies. Where the set can legitimately empty, the companion scan-logic tests are the guard.
  When the subject also leaves a textual trace, a canary can compare against that trace instead of a
  fixed expectation: `TestOpenAPIResponseDeclaration` fails when `openapi/paths` mentions a shared
  component yet no operation is detected as using it, and passes when both are empty.
