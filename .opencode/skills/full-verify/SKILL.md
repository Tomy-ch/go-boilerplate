---
name: full-verify
description: >-
  Audit the whole repository's architecture and implementation independently
  of a diff. Run the shared resumable background runner by default or use
  read-only OpenCode workers for an inline review under tmp/skills/reviews/.
---

# Full repository verification

Execute the [complete source procedure](../../../.claude/skills/full-verify/SKILL.md).
Use the [Codex procedure](../../../.codex/skills/full-verify/SKILL.md) if the
caller selected it. Both use the shared repository background runner.

## Default background run

Preserve the source's one-time Pass 0 confirmation, then use its Background
Launch step and bundled runner with the confirmed arguments. In OpenCode,
use the shell tool's persistent background execution for the runner (without
a redundant shell `&`), preserving the source's log redirection and selected
output path. The shared runner invokes `claude -p` for its read-only passes;
require the existing CLI and runner prerequisites before launch. Report the
launch and progress paths, and keep its `run.log`, `run.err`, timeout,
rate-limit retry, resume, and aggregation semantics. Do not silently switch
to inline mode if the runner is unavailable. Use the same runner's
`--detect-only` path for its inventory without a review.

## In-session fast-path

Follow the source's inline pass order and completion conditions. The main
session manages the run and writes artifacts; `workflow-reader` subagents only
read. Use the existing
[architecture rubric](../../../.claude/skills/full-verify/prompts/verify-arch.md)
and [implementation rubric](../../../.claude/skills/full-verify/prompts/verify-impl.md).
Only the shared background runner performs timed retries and stays resident.

1. Confirm the review basis once. Read canonical architecture, rules, README,
   and other design documents. If none exist, ask for intent; record the
   missing basis and mark general-principles findings accordingly.
2. From the repository root enumerate tracked implementation files with
   `git ls-files`. Use modules by default, or files for `--granularity file`.
   Apply `--module-depth`, `--include-tests` (for file scope), `--exclude-ext`,
   and `--exclude-path` as in the
   [source procedure](../../../.claude/skills/full-verify/SKILL.md#arguments-with-defaults).
   Exclude generated files, translations, and portal assets. Under
   `tmp/skills/reviews/` (or the explicitly authorized `--out`), write
   `_structure/modules.txt` as stable ID/tab/path rows and `_structure/meta.txt`
   with scope, exclusions, basis, and the reviewed snapshot. Record the current
   commit and content fingerprints of the scoped files and basis documents;
   a dirty-tree status alone is not a snapshot. Keep each unit ID unique and
   a safe filename component. Record a tree and design-document list; supply
   import and signature inventories when available and label them best-effort.
3. On resume, compare the stored unit list, basis, and reviewed working-tree
   content with the current snapshot. Resume only matching completed artifacts
   from this run; use a new output directory if these changed or provenance
   cannot be established. Stay in the current session until the inline review
   is done. Preserve the source's ability to resume interrupted output through
   the background runner when the inputs and output layout match.
4. Send one `workflow-reader` the architecture rubric, snapshot and structure
   paths. Supply the rubric's placeholders from those values. Save its
   successful result to `architecture.md`. Then send one fresh worker per
   unfinished unit the implementation rubric, unit ID and path, basis,
   structure files and architecture result. Limit concurrent units to
   `--parallel` (default 1). Apply `--effort` or `--timeout` only when the
   client supports them; tell the user explicitly if it cannot honor a flag.
5. Before saving worker results, recheck that their inputs still match the
   snapshot. Write each complete result atomically as `mod_<id>.md`; use `問題なし` for
   an audited unit with no findings. Record failed or unfinished units in
   `_progress.md` without treating them as completed. Once all units finish,
   write `_index.md` unless `--no-index` was requested. Separate design-derived
   and local implementation findings and sort by severity. Preserve the file
   format used by `full-apply` (severity, path and line, problem, rationale,
   and suggested fix). Report output paths, coverage and incomplete units in
   Japanese. Do not edit source.
