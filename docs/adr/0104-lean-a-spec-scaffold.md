---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [process, ai, scaffold]
---

# ADR-0104: Scaffold only domain and usecase from spec files; derive controller and infra from generated code

## Status

accepted

## Context

Scaffolding an onion-architecture endpoint requires human input for the parts of the design
that cannot be mechanically derived: domain invariants, behavior method semantics, value
object validations, and usecase workflow steps. However, the controller layer, and the simple part
of the infrastructure layer, follow deterministic templates once their generated inputs exist:

- A controller handler is a pure mapping from an OpenAPI `ServerInterface` method to a
  usecase method call. Its shape is fully determined by the generated interface and a
  naming convention heuristic.
- A Repository method that has a direct form in the generated DAO, such as inserting a row or
  reading one by its key, follows from the domain Repository interface and the generated model. A
  method that locks rows, handles a conflict or has conditions of its own does not: its query has
  to be written.

Writing separate spec files for controller and infra would duplicate the OpenAPI YAML and
the schema, creating a second source of truth that can drift silently. What a Repository method
must return, and what a missing row or a conflict means, is already stated by the domain
interface and the usecase spec; the query implements it.

## Decision

The spec scaffolding follows a **lean-A constitution**: only domain and usecase spec files
are required. The controller layer is derived from generated code and naming conventions, and the
infrastructure layer as far as its queries allow — no controller or infra spec files exist.

Specs are filed by layer, and within a layer a spec's path mirrors the package it specifies:
`docs/spec/<layer>/<rest>.md` ⇔ `internal/<layer>/<rest>`. The domain spec for
`internal/domain/product/category` is `docs/spec/domain/product/category.md`; the usecase spec
for `internal/usecase/user/search` is `docs/spec/usecase/user/search.md`. Each spec's own
`package:` declaration restates that target, which makes the correspondence checkable rather
than conventional. `docs/spec/glossary.md` specifies no package and stays at the root.

- `scaffold-domain` consumes the domain spec (sections: Overview, Entity, Cross-field
  Invariants, Behavior Methods, Value Objects, Repository Methods) to generate the entity,
  value objects, constants, errors, and Repository interface.
- `scaffold-usecase` consumes the usecase spec (sections: Overview, Interface, DTOs,
  Dependencies, Workflow) to generate the Application Service, DTOs, and boundary wiring.
- `scaffold-controller` derives the handler from the OpenAPI-generated `ServerInterface`
  and the usecase Interface via name-match heuristic. It halts with a hand-off message if
  an `operationId` cannot be mapped to a usecase method — no auto-resolution.
- `scaffold-infra-db` derives the Repository from the domain Repository interface and the
  generated DAO. It writes only the methods whose key, columns, result and errors all follow from
  those two. For the others — row locks, conflicts, conditions of their own — it emits TODO stubs
  rather than halting, because partial Repository compilation remains valid.
- `scaffold-endpoint` orchestrates all four in dependency order after `verify-spec`
  validates the two spec files.

Conformance of controller and infra to their derivation rules is audited with `arch-check`,
which serves as the safety net when a naming-convention template is violated.

## Consequences

### Positive Consequences

- Reduced authoring burden: engineers write two spec files that cover the non-derivable
  design choices, not four.
- No separate description of controller and infra: the generated code (OpenAPI gen, the DAO) gives
  their shape, and the domain interface and usecase spec give their behavior, so there is no infra
  spec to drift.
- Spec files cover only the decisions requiring design judgment (invariants, behavior,
  workflow), making them useful review artifacts rather than mechanical transcriptions.
- `arch-check` can audit controller and infra against their templates without a spec file.

### Negative Consequences

- Controller scaffolding halts when an `operationId`-to-usecase name mapping cannot be
  derived. Naming mismatches require manual resolution before scaffold can proceed.
- `arch-check` audits the layer rules and the DAO checker limits the forms of a query, but neither
  shows that a query returns what the domain interface promises. Tests on a real database have to.
- A method `scaffold-infra-db` cannot derive becomes a TODO stub rather than an early error. The endpoint
  is not finished until its query is written.
- The lean-A constitution requires the OpenAPI YAML, the SQL migrations and the code generated
  from them to exist before scaffold runs.

## Alternatives Considered

### Four-layer spec (domain + usecase + controller + infra)

Explicit but redundant. Controller and infra spec content would duplicate the OpenAPI YAML,
the schema, and the behavior that the domain and usecase specs already state, creating a second
source of truth that drifts silently as they evolve. Rejected for that reason.

### No spec files (pure derivation)

Would require the scaffolding to infer domain invariants, validation rules, behavior method
semantics, and usecase workflow orchestration from the SQL schema and OpenAPI spec alone.
Domain invariants and usecase Workflow are design decisions that cannot be reliably derived
from data schema definitions. Rejected because the spec captures design judgment that is
genuinely non-derivable from the generated artifacts.

## Notes

- Source: `.claude/scaffold-spec/lifecycle.md` (§ "なぜ 2 spec か"),
  `.claude/skills/scaffold-endpoint/SKILL.md`,
  `.claude/skills/scaffold-controller/SKILL.md`,
  `.claude/skills/scaffold-infra-db/SKILL.md`,
  `.claude/scaffold-spec/domain-spec.md`,
  `.claude/scaffold-spec/usecase-spec.md`.
- Spec files are committed to the repository under `docs/spec/domain/` and
  `docs/spec/usecase/` as permanent design artifacts; they remain after scaffold completes
  and are reviewed alongside the PR.
- Naming convention enforcement for controller and infra is governed by `arch-check`; see
  [`docs/rules.md`](../rules.md) for the layer dependency and purity rules that underpin it.
- Controller derivation halts on unmapped `operationId`; infra derivation continues with
  TODO stubs. This asymmetry reflects that a partial infra impl compiles, while a partial
  handler impl would violate the generated `ServerInterface`.
