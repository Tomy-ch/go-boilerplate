---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [foundational, docs]
---

# ADR-0011: Docs-as-canonical-source strategy

## Status

accepted

## Context

The project documentation serves two distinct audiences with different needs:

- **AI agents** — need precise, unambiguous English technical prose to generate correct code
  and follow correct workflows. They must read a single authoritative source; reading
  translations introduces translation-lag risk. Additionally, AI tools typically consume
  approximately 1.5–2.0× more tokens when processing Japanese text and carry a higher risk of
  misreading and hallucination, making English the more reliable input language for agents.
<!-- doc-pair:replace-begin -->
- **Human developers** — may prefer Japanese; benefit from a navigable portal rather than
  raw markdown files.
<!-- doc-pair:replace-with -->
<!-- = - **Human developers** — benefit from a navigable portal rather than raw markdown files. -->
<!-- doc-pair:replace-end -->

Structural concerns arise:

<!-- doc-pair:replace-begin -->
1. If two languages are maintained in parallel without a clear primacy rule, they diverge. A
   diverged translation misleads whichever audience reads it.
2. If the portal is the primary documentation surface rather than the source files, portal
   generation failures block documentation access and the portal format becomes a constraint
   on content.
3. If documentation is scattered without a stable directory convention, generators
   (`scripts/portal/gen-docs-json.ts`) and agent harnesses (`AGENTS.md`) cannot reliably locate
   canonical content.
<!-- doc-pair:replace-with -->
<!-- = 1. If the portal is the primary documentation surface rather than the source files, portal -->
<!-- =    generation failures block documentation access and the portal format becomes a constraint -->
<!-- =    on content. -->
<!-- = 2. If documentation is scattered without a stable directory convention, generators -->
<!-- =    (`scripts/portal/gen-docs-json.ts`) and agent harnesses (`AGENTS.md`) cannot reliably locate -->
<!-- =    canonical content. -->
<!-- doc-pair:replace-end -->

<!-- boilerplate-only:begin -->
A further concern is about who the documentation is for. Every language kept here is inherited
wholesale by the projects built from this scaffold, along with the cost of maintaining it. A team
that reads only one of the two would carry the other for nobody. So "which languages does this
documentation have" has two answers, and only the first of them is this repository's to give.
<!-- boilerplate-only:end -->

## Decision

<!-- doc-pair:replace-begin -->
Adopt a three-layer documentation strategy:

1. **English canonical** — `docs/**/*.md` (excluding `*.ja.md` and `docs/portal/**`) is
   the authoritative source. These are what agents read, what rules reference, and what the
   portal links to.
2. **Japanese translation** — `<name>.ja.md` beside its canonical `<name>.md`, human-maintained.
   Agents never read it (per `AGENTS.md`: agents must not read `*.ja.md` files). **The suffix is
   what excludes it, not its location**, so no parallel directory is needed and none is used —
   the same co-located form every other translation pair in this repository takes
   (`README.ja.md`, `SKILL.ja.md`).
3. **Generated portal** — `docs/portal/docs.json` and `docs/portal/guides/**` are generated
   by `scripts/portal/gen-docs-json.ts` from the canonical sources, driven by
   `docs/portal/manifest.yaml`. Portal content must not be edited manually.
<!-- doc-pair:replace-with -->
<!-- = Adopt a two-layer documentation strategy: -->
<!-- =  -->
<!-- = 1. **Canonical markdown** — `docs/**/*.md` (excluding `docs/portal/**`) is the authoritative -->
<!-- =    source. These are what agents read, what rules reference, and what the portal links to. -->
<!-- =    The documentation is maintained in a single language. -->
<!-- = 2. **Generated portal** — `docs/portal/docs.json` and `docs/portal/guides/**` are generated -->
<!-- =    by `scripts/portal/gen-docs-json.ts` from the canonical sources, driven by -->
<!-- =    `docs/portal/manifest.yaml`. Portal content must not be edited manually. -->
<!-- doc-pair:replace-end -->

<!-- doc-pair:begin -->
**The two languages do not navigate to each other.** A canonical file does not advertise that a
translation exists; a reader who wants the other language finds it by the suffix. That link was
maintained on both sides of 400-odd pairs and told the reader nothing the naming convention does
not. A translation may still declare its own source, because that states which side to edit first —
a direction the filename cannot carry.
<!-- doc-pair:end -->

<!-- boilerplate-only:begin -->
**The pair belongs to this repository, not to what is built from it.** Which languages a project
keeps is its own decision, and `make setup-remove-doc-language` folds the documentation and the
skills down to one of them — deleting the translations, or renaming them onto the canonical names
so the filename contract (`SKILL.md`, `README.md`) still holds. The checks that require a pair
(`doc-ref-lint`, `skill-lint`) come out with it: a rule with nothing left to check is a rule that
only fails.
<!-- boilerplate-only:end -->

`docs/portal/manifest.yaml` is the structural control file for the portal: it maps source
files to portal destinations, defines the navigation hierarchy (groups, sections,
subgroups), and controls section display titles. It is human-maintained.

The following directories are reserved by the generator and cannot be used as normal
documentation sections: `docs/portal`, `docs/openapi`, `docs/coverage`, `docs/er-diagram`.

### Static documentation index

Generate a static index from `docs/portal/docs.json` for GitHub Pages
([ADR-0107](0107-docs-via-github-pages.md)). The index lists setup, feature specs, OpenAPI,
and DB Schema. Markdown links point to source files on GitHub at the deployed commit.
Generated reference HTML remains on Pages. Keep existing hash routes for sections listed in the
index and keep direct guide URLs.

GitHub already renders the source Markdown. A dedicated viewer would duplicate that
rendering and add its own dependencies, build, tests, and deployment checks.

## Consequences

### Positive Consequences

- AI agents have a single unambiguous reading target (English canonical); the rule is
  enforceable in agent harnesses.
<!-- doc-pair:begin -->
- Translation lag is bounded: the Japanese mirror may trail behind English updates, but the
  English canonical is always authoritative.
<!-- doc-pair:end -->
- Portal content is always reproducible from source; `docs/portal/docs.json` is a generated
  artifact and can be regenerated on any machine or CI runner.
<!-- doc-pair:replace-begin -->
- Adding a new documentation section follows a clear convention: a `docs/<section>/` directory
  holding both languages, and an entry in `docs/portal/manifest.yaml`.
<!-- doc-pair:replace-with -->
<!-- = - Adding a new documentation section follows a clear convention: a `docs/<section>/` directory, -->
<!-- =   and an entry in `docs/portal/manifest.yaml`. -->
<!-- doc-pair:replace-end -->

### Negative Consequences

<!-- doc-pair:begin -->
- Maintaining two language versions of every document is labor-intensive; Japanese mirrors
  can lag behind English canonical updates.
<!-- doc-pair:end -->
- `docs/portal/manifest.yaml` must be updated when new sections are added or renamed; an
  out-of-date manifest causes new docs to not appear in the portal.
- The reserved directory list limits naming choices for new documentation sections.

- Opening source Markdown from the index requires access to the GitHub repository. Assess
  Pages visibility separately for private projects because the published artifact contains
  documentation under `docs/`, including copies kept for direct guide URLs.

## Alternatives Considered

### Dedicated viewer or static HTML for Markdown

A viewer preserves in-page search and rendering and requires a separate application.
Generating HTML for every Markdown file keeps readers on Pages and requires a separate
conversion and verification pipeline.

<!-- doc-pair:begin -->
### Auto-translation

Generate Japanese translations automatically from English. Rejected: machine-translation
quality is insufficient for precise technical content; a mistranslated architectural rule
can mislead developers.

<!-- doc-pair:end -->
<!-- boilerplate-only:begin -->
### Fixing the language set here

Maintain the pair and hand it on as a settled property. Rejected: it makes every project built
from this one pay for a language it may never read, and the payment recurs — each document edited
twice, indefinitely. It is also the more expensive of the two possible errors: adding a translation
later is ordinary work, while removing 400 of them together with the checks and the portal wiring
that assume they exist is not.

<!-- boilerplate-only:end -->
### Portal as primary source

Maintain documentation in the portal's native format and derive markdown from it. Rejected:
the portal is a rendering concern; making it the canonical source ties content to a specific
rendering pipeline and complicates direct agent consumption.

## Notes

- Source: [`docs/index.md`](../index.md) — documentation overview and recommended reading
  order for humans and agents.
- Source: [`docs/maintenance/docs-structure.md`](../maintenance/docs-structure.md) — full
  structure rules for the documentation portal generator.
- Source: [`docs/portal/manifest.yaml`](../portal/manifest.yaml) — portal navigation and
  source-to-destination mapping.
- Agent reading rule: `AGENTS.md` §§ "Canonical Documentation" and "Documentation scope for
  agents".
