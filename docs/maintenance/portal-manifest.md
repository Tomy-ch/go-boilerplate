# Documentation Portal — Manifest Contract

The documentation portal at `docs/portal/` is driven by an explicit **contract**: the visible structure (which groups exist, what each section is called, in what order things appear, which links go in the References section) is defined in `docs/portal/manifest.yaml`, and the build scripts under `scripts/` only **construct** the portal data by reading that manifest plus scanning the documentation filesystem.

```txt
manifest.yaml   ← structure   (what goes where, how it is labeled)
scripts/docs/portal ← construction (how it gets assembled)
```

This document is the single reference for that contract. When you add, move, rename, or remove documentation, the change you actually need to make almost always lives in `manifest.yaml`.

## 1. Files involved

| File | Role |
| --- | --- |
| `docs/portal/manifest.yaml` | Single source of truth for portal structure |
| `scripts/docs/portal` (`index`) | Renders the static index from `docs.json` |
| `docs/portal/index.html` | **Generated.** Output of `make gen-portal-build`; gitignored and rebuilt on deploy |
| `docs/portal/docs.json` | **Generated.** Do not edit. Output of `scripts/docs/portal` |
| `docs/portal/guides/**` | **Generated.** Do not edit. Output of `scripts/docs/portal` (flat copies of source READMEs) |
| `scripts/docs/portal` (`guides`) | Copies each manifest entry's `src` to `dst` under `docs/portal/guides/` |
| `scripts/docs/portal` (`docs-json`) | Reads manifest + scans `docs/` and writes `docs/portal/docs.json` |

## 2. Manifest schema

`docs/portal/manifest.yaml` has two parts:

1. A top-level `meta:` block that defines the **visible structure**.
2. Top-level **section entries** whose key is the section id and whose value is a list of `{src, dst}` copy pairs.

### 2.1. The `meta:` block

```yaml
meta:
  include_unlisted: false  # optional: omit sections outside groups and reference_links
  groups:           # ordered list of groups in the index
    - title: "<Group title>"
      sections: [<section_id>, <section_id>, ...]   # rendered in this order within the group

  subgroups:        # optional: split a section into role-based subgroupings
    <section_id>:
      - title: "<Subgroup title>"
        items: [<guide_id>, <guide_id>, ...]        # guide_id = guides/<id>.md without extension

  section_titles:   # optional: override the auto-titled section display name
    <section_id>: "<Display name>"

  reference_links:  # ordered list of section ids represented in the References section
    - <section_id>
    - <section_id>
```

| Key | Purpose | Required |
| --- | --- | --- |
| `meta.language` | Sets the language of the index after single-language setup. | Optional |
| `meta.groups` | Defines the groups, their sections, and their order in the index. | Yes |
| `meta.include_unlisted` | Set to `false` for a curated index. Unlisted sections stay in the repository and any copied guide URLs, but do not appear in the index. Defaults to `true`. | Optional |
| `meta.subgroups` | Subdivides a section into role-based subgroups (e.g., `Layer Top / HTTP Stack / Error Response`). Items not listed fall into an auto-appended `Other` subgroup. | Optional |
| `meta.section_titles` | Overrides the default section heading (which is auto-derived from the section id). Use this to fix capitalization (`DI`, `CLI`, `DB Schema`, `OpenAPI Reference`, ...) or to give a section a friendlier name. | Optional |
| `meta.reference_links` | Section ids whose **single representative item** appears in the References section. The generated HTML item takes precedence when Markdown shares its section; otherwise the first item is used. These sections are pulled out of the normal group/page flow. | Optional |

### 2.2. Section entries

Every key at the top level **other than `meta`** is a section id. The value is a list of copy pairs:

```yaml
<section_id>:
  # English
  - src: <source path in repo>
    dst: docs/portal/guides/<flat-name>.md
  - src: <another EN source>
    dst: docs/portal/guides/<another>.md
  # Japanese
  - src: <source path>.ja.md
    dst: docs/portal/guides/ja/<flat-name>.ja.md
  - ...
```

`src` is the canonical README in the repo. `dst` is where the build copies it to under `docs/portal/guides/`. The static index links to `src` at the deployed commit; the copied `dst` keeps existing direct URLs available.

**Naming rule for `dst`**: the basename (without `.md` / `.ja.md`) is the **guide id** that `meta.subgroups` references. Keep guide ids unique within the portal.

## 3. Filesystem auto-discovery (construction side)

For documentation that lives under `docs/` directly (rather than as `**/README.md` in a code package), `scripts/docs/portal` discovers files by scanning the filesystem. The placement and titles for these discovered sections still come from `meta:` — only the **enumeration of files** is on the construction side.

| Filesystem location | Becomes section | Notes |
| --- | --- | --- |
| `docs/*.md` | section id `architecture` | Root-level architecture docs (rules / decisions / development-flow / ...) |
| `docs/*.ja.md` | items of section `architecture` (lang: ja) | Japanese counterparts |
| `docs/<dir>/*.md` | section id `<dir>` | Auto for any subdir; e.g. `docs/maintenance/*.md` → section `maintenance` |
| `docs/<dir>/*.ja.md` | items of section `<dir>` (lang: ja) | Japanese counterparts |
| `docs/spec/domain/**/*.md` and `docs/spec/usecase/**/*.md` | sections `spec/domain` and `spec/usecase` (lang: all) | Feature specs appear in both language views because they have no translated counterparts |
| `docs/<dir>/index.html` | section id `<dir>`, single HTML item (lang: all) | For generated reference sites (godoc, coverage, ...) |

To control where an auto-discovered section appears in the portal, reference its id from `meta.groups` (for placement) and optionally `meta.section_titles` (for display name) / `meta.subgroups` (for subdivision) / `meta.reference_links` (to pull it out as a quick link).

A section id that is referenced from `meta:` but has no matching manifest entry **and** no matching filesystem location will be skipped with a `⚠` warning. An unlisted section goes into `Uncategorized` only when `meta.include_unlisted` is `true`. The curated index sets it to `false`; it shows setup, feature specs, OpenAPI and DB Schema while keeping other source documents available in the repository.

## 4. How to make common changes

### 4.1. Add a new README to the portal

Most code-package READMEs (`internal/<layer>/<sub>/README.md`, `pkg/<sub>/README.md`, ...) are surfaced this way.

1. Pick the section it belongs to (e.g., `controller`, `infrastructure`).
2. Add an EN + JA pair under that section in `manifest.yaml`:

   ```yaml
   controller:
     # English
     - src: internal/controller/<new-package>/README.md
       dst: docs/portal/guides/controller-<new-package>.md
     # Japanese
     - src: internal/controller/<new-package>/README.ja.md
       dst: docs/portal/guides/ja/controller-<new-package>.ja.md
   ```

3. If the section uses `meta.subgroups`, also list the new guide id (`controller-<new-package>`) in the appropriate subgroup — otherwise it lands in `Other`.
4. Run `make gen-docs`.

### 4.2. Add a new section

Two paths depending on where the source lives:

- **Source is a README in code** (`internal/<x>/README.md` etc.) → add the section as a new top-level key in `manifest.yaml`, then add the section id to `meta.groups`.
- **Source is a markdown file under `docs/<new-dir>/`** → just put the file there; auto-discovery picks it up. Add `<new-dir>` to `meta.groups` to control where it appears, and optionally to `meta.section_titles` to give it a nicer name.

### 4.3. Move a doc to a different group

Edit `meta.groups` only. The section id stays the same; just move it from one group's `sections:` list to another's.

### 4.4. Rename a section heading

Add or change `meta.section_titles.<section_id>`. The id itself does **not** change.

### 4.5. Subdivide a hot section by role

Add an entry under `meta.subgroups`:

```yaml
meta:
  subgroups:
    <section_id>:
      - title: "<Role A>"
        items: [<guide_id>, <guide_id>]
      - title: "<Role B>"
        items: [<guide_id>]
```

Any item not listed lands in an auto-appended `Other` subgroup, so partial coverage is safe.

### 4.6. Add a new reference link (generated HTML)

1. Make sure the source generator puts the HTML at `docs/<name>/index.html`.
2. Add `<name>` to `meta.reference_links` in the desired display order.
3. Optionally override the title via `meta.section_titles.<name>`.

The HTML is **not copied** into `docs/portal/guides/` — the link points directly at the original location.

## 5. Build commands

| Command | What it does |
| --- | --- |
| `make gen-portal-docs` | Copies every `src` → `dst` declared in manifest entries. Validates that all sources exist and that no `dst` escapes `docs/portal/guides/`. |
| `make gen-docs-json` | Reads `manifest.yaml` + scans `docs/`, writes `docs/portal/docs.json`. |
| `make gen-docs` | Copies guides and generates `docs.json`. Use `make gen-portal-build` for the static index. |

The `*-ci` variants (`make gen-portal-docs-ci`, `make gen-docs-json-ci`) run the Go tool directly — used by CI.

## 6. Local preview

Serve the `docs/` directory with any static HTTP server and open the portal:

```sh
# pick any static server you have handy
python3 -m http.server 8082 -d docs
# then open
open http://localhost:8082/portal/
```

The portal index is generated from `docs.json` by `scripts/docs/portal` (`index`). Run `make gen-portal-build` to update the local preview. For publication, `deploy-docs.yaml` generates `db-schema/index.html`, the portal index, and the legacy guide copies in its staging directory. The index consumes `docs.json` during the build, so that file is not published. Of these outputs, only `docs/db-schema/index.html` is also tracked in Git; Pages publishes the copy it generates.

## 7. Anti-patterns

- **Do not hand-edit `docs/portal/docs.json` or `docs/portal/guides/**`.** They are regenerated wholesale; your edits will vanish.
- **Do not bypass the manifest** by adding sections directly inside `scripts/docs/portal`. Anything structural belongs in `meta:`.
- **Do not introduce a third level of grouping** inside subgroups. If a subgroup is getting too dense, split the section instead.
- **Do not give two manifest items the same `dst`.** Guide ids must be unique.

## 8. Summary

| Concern | Lives in |
| --- | --- |
| Which groups appear (group titles + order) | `manifest.yaml` → `meta.groups` |
| Whether unlisted sections appear | `manifest.yaml` → `meta.include_unlisted` |
| Which sections appear in each group (in what order) | `manifest.yaml` → `meta.groups[].sections` |
| Role-based subdivision inside a section | `manifest.yaml` → `meta.subgroups` |
| Section heading override | `manifest.yaml` → `meta.section_titles` |
| References section links | `manifest.yaml` → `meta.reference_links` |
| Which source files are copied to `guides/` | `manifest.yaml` flat entries |
| File enumeration under `docs/<dir>/` and `docs/*.md` | `scripts/docs/portal` (`docs-json`) (FS scan) |
| Filename → link text (`autoTitle`) | `scripts/docs/portal` (`docs-json`) (deterministic) |
| EN / JA item ordering and slugification | `scripts/docs/portal` (`docs-json`) (deterministic) |

If a change touches anything in the upper half of the table, the change is **in the manifest**. If a change touches the lower half, the change is **in the script**. Splitting the responsibility this way keeps the manifest small enough to scan in one sitting while letting the build stay self-maintaining for the long tail of READMEs.
