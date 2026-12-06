---
status: accepted
date: 2026-12-06
deciders: [maintainers]
tags: [documentation, deployment]
---

# ADR-0115: Link source Markdown from a static documentation index

## Status

accepted

## Context

[ADR-0011 (docs-as-canonical-source)](0011-docs-as-canonical-source.md) establishes Markdown in
the repository as the documentation source, and
[ADR-0107 (docs-via-github-pages)](0107-docs-via-github-pages.md) publishes `docs/` through GitHub Pages.
The React documentation viewer duplicates GitHub's
Markdown rendering and brings its own dependencies, build, tests, and deployment checks.
Readers still need a browsable entry point, generated reference HTML, and working links from
previously shared portal URLs.

## Decision

Generate a small static index from `docs/portal/docs.json` at deployment. Link English and
Japanese Markdown to its source file at the deployed commit on GitHub. Keep generated reference
HTML on Pages and preserve existing portal hash routes and direct guide URLs. Remove the
`docs-viewer/` application and its dedicated build and check paths.

This refines how ADR-0011's generated portal and ADR-0107's Pages site present the source;
the canonical Markdown and hosting choices remain in force.

## Consequences

### Positive Consequences

- Readers can open the canonical Markdown without a separate client renderer.
- The portal no longer needs a React dependency tree or viewer build.
- The existing manifest and generated reference links remain the navigation source.

### Negative Consequences

- Reading Markdown from the index requires access to the repository on GitHub.
- Pages and GitHub are two origins in one reading flow.
- Direct guide copies remain generated to keep old URLs valid.
- The Pages artifact still contains `docs/`, including those guide copies; Pages visibility
  must be assessed separately from repository access when deploying a private project.

## Alternatives Considered

### Keep the React viewer

It preserves in-page rendering and search but retains a second Markdown presentation stack and
its maintenance cost.

### Render Markdown on Pages with another client or static site generator

It keeps reading on one origin but replaces one rendering stack with another when GitHub already
renders the canonical source.
