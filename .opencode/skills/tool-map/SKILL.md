---
name: tool-map
description: >-
  Inventory this repository's OpenCode, Claude Code, and Codex skills, compare
  their definitions, and map their dependencies. Use to find which skills exist,
  where OpenCode loads them from, or which skills call one another.
---

# Map project skills

1. Read the request for scope and output. Default to all three project skill
   directories and an inline report in Japanese. Read only repository files.
2. Enumerate skill entries in `.opencode/skills/`, `.claude/skills/`, and
   `.codex/skills/`. For OpenCode sources, use root-level Markdown files and
   nested files named exactly `SKILL.md` and derive the ID from the file or its
   parent directory, respectively. In Claude and Codex inventories, identify
   untracked local entries separately. Skip translations and supporting files
   as inventory entries.
3. Group by ID and show the path in each environment and the definition OpenCode
   resolves. If the session can read its registered-skill list, use that to
   verify the effective path for repository IDs. Show when a project definition
   is shadowed without inspecting definitions outside the checkout. Otherwise,
   label resolution as inferred from project paths and configuration. Claude
   and OpenCode directories are automatically searched; `.codex/skills/` is not.
4. If the user asks how workflows connect or requests a dependency map, read
   the relevant bodies and record actual skill calls as Mermaid edges. Keep
   definitions with the same ID distinct when their calls differ; distinguish
   missing project targets from confirmed external dependencies.
5. Report counts by environment, an ID/path table, and any requested graph.
   Write only when the user requests a file and use the authorized output path.
   Do not edit any inventoried definition.
