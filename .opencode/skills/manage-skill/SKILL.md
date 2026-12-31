---
name: manage-skill
description: >-
  Create, update, or port repository skills for OpenCode under .opencode/skills/.
  Use for OpenCode skill instructions, triggers, and compatibility overrides.
  For Claude Code or Codex targets, use the respective environment's workflow.
---

# Manage an OpenCode skill

1. Identify the target ID and requested behavior. For a port, inspect the source
   skill, its bundled resources, and any existing definition with the same ID.
   If the source variants differ materially and the request does not resolve the
   difference, ask which behavior to preserve.
2. Check whether OpenCode already discovers a working definition from `.claude/skills/`.
   Add an OpenCode override only when the request needs different behavior or tooling.
   Preserve the purpose, approvals, side effects, and validation of a port. Read
   [OpenCode's skills documentation](https://opencode.ai/docs/skills/) for the
   current format and use the tools available in this session.
3. Write `.opencode/skills/<id>/SKILL.md` with a lowercase kebab-case ID and a
   `description` that explains both the task and when to use it. Keep reusable
   resources at their existing paths when they still apply; bundle files only
   when they are specific to the OpenCode definition.
4. Verify that referenced resources resolve and that OpenCode registers the
   expected path for the ID, using the registered-skill list when available.
   Check the diff and report any behavior that could not be carried over.

For a request that targets `.claude/skills/` or `.codex/skills/`, read the
[`manage-skill` definition for Claude](../../../.claude/skills/manage-skill/SKILL.md)
or [for Codex](../../../.codex/skills/manage-skill/SKILL.md) directly. Loading
`manage-skill` by ID again loads this OpenCode definition. An OpenCode edit
does not trigger a handoff to another agent environment.
