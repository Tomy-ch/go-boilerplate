---
name: tool-map
description: >-
  Inventory this repository's OpenCode, Claude Code, and Codex commands, skills,
  and agents, compare their definitions, and map their dependencies. Use to
  find which tools exist, where OpenCode loads them from, or what calls what.
---

# Map project skills

Execute Steps 1–7 and the checklist from the
[Claude procedure](../../../.claude/skills/tool-map/SKILL.md), retaining
`--lang`, `--output`, `--output-path`, and `--include`. For a Codex-only
inventory use the [Codex procedure](../../../.codex/skills/tool-map/SKILL.md)
with the same input, output, and validation contract.

- Use the OpenCode question tool for unresolved inputs before scanning. Use
  glob and read in place of the source discovery commands.
- Unless the user narrows the environments, enumerate all three project
  directories for each requested entry type. Apply the source entry rules to
  Claude and Codex. In `.opencode/commands/` and `.opencode/agents/`, read
  project Markdown definitions; include project JSONC definitions of those
  types as well. For `.opencode/skills/`, accept top-level Markdown definitions
  and nested files named exactly `SKILL.md`. Exclude translations and support
  files in every environment. Report missing directories as zero and identify
  untracked local entries separately.
- Use the original metadata and dependency rules. Qualify Mermaid IDs by
  environment and entry type so namesakes are distinct; preserve isolated
  entries, explicit cross-references, and broken-edge notes. Include the
  source's four report sections, including the graph, with per-environment
  counts and paths. Identify the project skill definition OpenCode resolves
  using its registered list where available; otherwise label resolution as
  inferred. Do not inspect global or plugin definitions to resolve shadows.
- For file output use the source's Markdown-fix/lint loop with
  `make ai-md-fix` and `make ai-md-lint`. Account for repository-wide formatter
  changes as Step 7 requires. Inline output does not write or lint a file.
