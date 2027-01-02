---
name: sync-ai
description: >-
  Compare or port a repository skill between OpenCode and Claude Code or Codex.
  Use when adapting a reusable workflow to OpenCode or preparing a transfer to
  another agent environment. Handles one authoritative source per transfer.
---

# Transfer a skill

Execute the full one-way contract, lock, and verification rules of the
[Claude procedure](../../../.claude/skills/sync-ai/SKILL.md) or
[Codex procedure](../../../.codex/skills/sync-ai/SKILL.md) for the selected
source. A Claude-to-Codex or Codex-to-Claude transfer uses the source's
existing script unchanged. Apply the substitutions below when OpenCode
participates.

1. Establish one skill ID, exact source path, and target environment. Ask if
   the source versions diverge and the request does not settle which to use.
2. Inspect the canonical body, scripts, references, and relevant metadata.
   Capture purpose, triggers, prerequisites, approvals, side effects,
   validation, and reusable resources. Preserve each operative condition,
   approval, and exception. Classify exact mechanism substitutions as
   adaptations and record unrepresentable behavior as blocked rather than
   dropping it. Write the complete contract under the source procedure's
   ignored `tmp/skills/sync-ai/<name>-contract.md`.
3. For an OpenCode target, use `manage-skill`: reuse the discovered Claude
   definition where possible, or add an OpenCode override with only the
   necessary differences. Preserve existing user edits. When already in
   OpenCode, invoke its `manage-skill` in-process as the receiving step; do
   not launch another CLI or outbound transfer. If no OpenCode session is
   available on the source side, give the operator the exact contract path
   for the OpenCode receiver and record the transfer as pending verification.
4. For a Claude Code or Codex target use its own `manage-skill` through the
   [Claude receiver](../../../.codex/skills/sync-ai/scripts/handoff-to-claude.sh)
   or [Codex receiver](../../../.claude/skills/sync-ai/scripts/handoff-to-codex.sh).
   Retain their shared `.handoff.lock` and refusal semantics. Do not acquire
   the lock before calling a script that acquires it itself. In-process
   OpenCode receiving must not overlap a separate transfer holding the lease
   or start a second receiver. A reverse transfer requires a separate owner
   decision.
5. Check `git status` and `git diff`, including new target files. Verify
   executable bits and shell syntax for bundled scripts, paired heading counts
   where applicable, the target's structural and behavior checks, local
   references, and effective registration when OpenCode is the target.
   Report direction, exact source path and revision, adaptations, changed
   files, validation results, and blocked behavior in Japanese. Do not
   install tools, publish, or change the source skill.
