# scripts/setup

One-time rewrites for the initial setup of the repository.

Scripts for configuring the boilerplate when creating a new project from this template.

|Script|Description|
|---|---|
|`replace-module/`|Replace Go module name across all `.go`, `go.mod`, etc. <!-- setup-localize:line -->|
|`replace-app-metadata/`|Replace app name/description in env files and OpenAPI spec <!-- setup-localize:line -->|
|`replace-license-copyright/`|Replace LICENSE copyright holder and year <!-- setup-localize:line -->|
|`replace-repository-reference/`|Replace GitHub repository references in READMEs and OpenAPI <!-- setup-localize:line -->|
|`replace-codeowners/`|Replace the owner of every rule in `.github/CODEOWNERS`. Comment lines keep their example owner, and a rule whose owner field is unrecognizable is reported instead of rewritten. <!-- setup-localize:line -->|
|`verify-setup/`|Check that the module name, the app name, the titles, the copyright notice, the code owners, and the repository reference were replaced, then remove the replacement tools and itself <!-- setup-localize:line -->|
|`remove-boilerplate-identity/`|Remove what holds only while this repository is a boilerplate, then remove itself <!-- boilerplate-only:line -->|
|`remove-sample-api/`|Remove the samples registered in `manifest.go`: deletes the paths declared there and strips `sample-api` marker blocks from the shared DI modules and `openapi.yaml`. Run via `make setup-remove-sample-api` to also regenerate/format/lint. <!-- sample-api:line -->|
|`verify-sample-removal/`|Check that the sample removal left nothing and took nothing else, then remove itself. Takes no options, `--dry-run` included <!-- sample-api:line -->|
|`remove-doc-language/`|Fold the documentation / skill translation pairs into a single language (`--lang en\|ja\|both`). `en` deletes every `*.ja.md`; `ja` renames each translation onto the canonical name and transplants the canonical's frontmatter, so `SKILL.md` stays loadable; `both` keeps the pairs and only resolves the markers, because a declaration left in a tree that has chosen reads as a choice still open. Prose that explains the pairing convention is not folded mechanically — it is carried by `doc-pair` markers, or declared in `manifest.go`, and an undeclared line stops the run before anything is written. <!-- lang-choice:line -->|
|`remove-licensed-scanners/`|Remove the scanners that need a credential or a paid licence (SonarQube Cloud, CodeQL), with one commit per product. The CodeQL commit also removes this script, its `make` target, and its check workflow|

Unless its row says otherwise, a setup script supports `--dry-run` for preview.
<!-- sample-api:begin -->

The deletion targets are declared in [`manifest.go`](remove-sample-api/manifest.go) and the marker-stripping rules in [`lib/markers`](lib/markers). The sample spans several full-stack domains, so expanding it only requires appending paths to the matching domain block and wrapping interleaved lines with the `sample-api:begin … sample-api:end` markers (or `sample-api:line`).

## Where a marker may sit

A marker only fires inside a comment, and which comment forms are available is decided by where the
line lives, not by the file's extension. Getting this wrong fails in two directions: the marker is
not recognised and the line survives the removal, or it is recognised but its own presence breaks
the document while the sample is still there. Both are silent until a lint or a post-removal build
catches them, and only `sample-removal-check` sees the second half of that.

Below, `<marker>` stands for the marker name and suffix (`sample-api` + `:begin` / `:end` / `:line` /
`:replace-*`) — spelled out here with its comment prefix, this page would become a marker itself.

|Context|Form that works|Why the others do not|
|---|---|---|
|Markdown prose|`<marker>` in an HTML comment, `:begin` and `:end` on their own lines|Nothing else is a comment here|
|Markdown table row|The `:line` form **inside the last cell**, before the closing `\|`|A comment on its own line ends the table. Match the table's own spacing: a tight table (`\|a\|b\|`) takes the comment with no surrounding space, a loose one (`\| a \| b \|`) with it — otherwise MD060|
|Markdown list item|Marker lines indented to the item's continuation indent|A comment at column 0 splits the list (MD032 / MD007)|
|Fenced code|The fence language's own comment (`//` for Go)|An HTML comment inside a fence renders as text|
|mermaid fence|`%%`, and **block form only**|mermaid takes comments on their own line, so there is no trailing form. Mark the edges and the `class` line that name the node too, not just the node|
|YAML block scalar|Nothing works inside it — wrap the whole key from outside with `replace`|YAML has `#` comments, but inside a block scalar (`>-`, `\|`) a `#` line is part of the string, so the marker becomes the value's own text and the scalar keeps it after the removal|
|Go declaration|`:begin` goes **above the doc comment**|A doc comment left outside survives alone at end of file, and `gofmt` does not remove it|
|Go import|The `:line` form on the import line|An import used only inside a marked region fails `typecheck` once the region is gone|

Two rules for the `replace` escrow (the lines beginning `=`):

- The resulting indentation is the escrow line's own leading whitespace **plus** whatever the content
  carries. Write the indent once, not twice.
- Never put an HTML comment inside an HTML-comment escrow. The first `-->` closes the outer comment
  and the remainder leaks into the rendered page. Keep such a comment outside the `replace` block —
  which is where a guidance comment belongs anyway, since it has to survive the removal.

A whole construct that cannot hold a marker — a `sql` or `text` fence, a table the change restructures
— is wrapped from the outside with `replace`, substituting the entire construct rather than a line
inside it.

Adding or removing a marker line moves the count `scripts/lint/marker-baseline/baseline.json` pins, so
regenerate it (`go run ./scripts/lint/marker-baseline --write`) in the same change. A file that carries the
marker form as *data* rather than as an instruction goes in `markerLiteralFiles` instead — but only
a file with no real markers of its own, since that declaration removes it from the scan entirely.

`sample-api` needs that reverse declaration in a way `boilerplate-only` does not: tutorials, fixtures
and the convention write-ups carry the `sample-api` marker form in their own prose, so a naive scan
would harvest text that was never an instruction. Declaring the file is therefore the exception that
keeps the scan honest, and forgetting one corrupts that file — `sample-removal-check.yaml` catches it
as a failing `make go-test` / `md-markdownlint-ci` / `go build`.
<!-- sample-api:end -->
