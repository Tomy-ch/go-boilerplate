---
name: manage-skill
description: >-
  Create, update, or port repository skills for OpenCode under .opencode/skills/.
  Use for OpenCode skill instructions, triggers, and compatibility overrides.
  For Claude Code or Codex targets, use the respective environment's workflow.
---

# Manage an OpenCode skill

Apply the [Claude authoring procedure](../../../.claude/skills/manage-skill/SKILL.md)
as the repository overlay, with OpenCode substitutions below. If the caller
selects the [Codex authoring profile](../../../.codex/skills/manage-skill/SKILL.md),
apply its methodology and fallback rules instead. Read the selected procedure
directly; loading `manage-skill` by ID again loads this definition.

Resolve `skill-creator` through OpenCode for the official creation, test-run,
benchmark, viewer, and description optimization flows. Preserve the selected
source's rule for unavailable methodology; do not run a different client's
plugin bootstrap in OpenCode.

1. Identify the target ID and requested behavior. For a port, inspect the source
   skill, its bundled resources, and any existing definition with the same ID.
   If the source variants differ materially and the request does not resolve the
   difference, ask which behavior to preserve.
2. Check whether OpenCode already discovers a working definition from `.claude/skills/`.
   Add an OpenCode override only when the request needs different behavior or tooling.
   Preserve the purpose, approvals, side effects, and validation of a port. Read
   [OpenCode's skills documentation](https://opencode.ai/docs/skills/) for the
   current format and use the tools available in this session. Before a
   material update, snapshot the existing definition and bundled resources
   under ignored `tmp/skills/manage-skill/`.
3. Write `.opencode/skills/<id>/SKILL.md` with a lowercase kebab-case ID and a
   `description` that explains both the task and when to use it. Keep reusable
   resources at their existing paths when they still apply; bundle files only
   when they are specific to the OpenCode definition.
   Apply the source's placement, trigger admission, English canonical and
   Japanese output rules, including companion translation through
   `canonicalize-doc` and protected paths.
4. Exercise each completed skill on a real problem with an unknown
   answer. Record missing output fields and required fields the run could
   not fill. Fix the gaps and recheck affected cases. This exercise is separate
   from output-quality evaluation. Keep baselines, eval and viewer artifacts
   in the ignored workspace and use the actual OpenCode model for description
   optimization.
5. Verify that referenced resources resolve and that OpenCode registers the
   expected path for the ID, using the registered-skill list when available.
   Run `make ai-opencode-check`, check the diff, apply the selected procedure's
   completion checklist and obtain user review of the exercise. A registration
   check does not count as the real-problem exercise. For a Claude or Codex
   target, preserve its own skill-lint and pairing checks as well.

For a request that targets `.claude/skills/` or `.codex/skills/`, read the
[`manage-skill` definition for Claude](../../../.claude/skills/manage-skill/SKILL.md)
or [for Codex](../../../.codex/skills/manage-skill/SKILL.md) directly. Loading
`manage-skill` by ID again loads this OpenCode definition. Use `sync-ai` for
new or materially changed shared behavior that also needs a native copy in
another environment. A platform-only override or a receiving child does not
start an outbound transfer.
