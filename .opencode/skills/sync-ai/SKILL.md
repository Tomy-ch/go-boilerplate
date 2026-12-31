---
name: sync-ai
description: >-
  Compare or port a repository skill between OpenCode and Claude Code or Codex.
  Use when adapting a reusable workflow to OpenCode or preparing a transfer to
  another agent environment. Handles one authoritative source per transfer.
---

# Transfer a skill

1. Establish one skill ID, exact source path, and target environment. Ask if
   the source versions diverge and the request does not settle which to use.
2. Inspect the canonical body, scripts, references, and relevant metadata.
   Capture purpose, triggers, prerequisites, approvals, side effects,
   validation, and the platform-specific steps to adapt or omit.
3. For an OpenCode target, use `manage-skill`: reuse the discovered Claude
   definition where possible, or add an OpenCode override with only the
   necessary differences. Preserve existing user edits. Verify tool behavior,
   local references, and the registered ID/path.
4. For a Claude Code or Codex target, prepare the contract under the ignored
   `tmp/skills/sync-ai/` and use the receiving environment's own
   `manage-skill` workflow. Use the existing
   [Claude–Codex procedure](../../../.claude/skills/sync-ai/SKILL.md) for
   transfers between those two environments. Do not run an unrelated CLI
   as a substitute for OpenCode, or start a second outbound transfer.
5. Report the authoritative source, adaptations, omissions and validation in
   Japanese. Do not install tools, publish, or change the source skill.
