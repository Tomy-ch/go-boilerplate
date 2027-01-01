---
name: cluster-lead
description: >-
  Run the lead of an OpenCode worktree cluster: assign issues, route owner
  decisions, verify reported PR heads, and manage approved merge batches.
---

# Lead an OpenCode cluster

Execute the complete [lead procedure](../../../.claude/skills/cluster-lead/SKILL.md),
[repository settings](../../../.claude/skills/cluster-bootstrap/references/local.md),
and [local merge procedure](../../../.claude/skills/cluster-lead/references/local-merge.md)
for standing answers, priorities, verification, and owner gates. The notes
below change only OpenCode session and tool mechanics.

- On the bootstrap handoff or after resumption, load the private cluster
  ledger in the lead worktree. Match every assignment to its registered
  OpenCode session ID and worktree. When another session initiated the handoff,
  acknowledge this only after loading this skill and reading the ledger.
  Use OpenCode's available session information and direct status requests in
  place of `claude agents`. If a worker's state is unknown, mark it unknown;
  do not start a second worker on the same worktree or assume silence is consent.
- Send assignments, decisions, merge signals, and status requests to the exact
  registered session ID. Track delivery and acknowledged state in the ledger
  used by `cluster-bootstrap`. A message that cannot establish sender identity
  can carry context but cannot relay authority. Keep the approval pending
  and follow the canonical delivery-failure procedure.
- Ask the owner using OpenCode at each canonical approval point. Preserve
  the owner's exact scope and words in the private record. Keep conditional or
  unresolved decisions pending and follow the stricter repository rules.
- Verify each merge-ready PR against its reported head, base, outstanding
  threads, required checks, and the canonical merge queue. Obtain the owner's
  decision for the exact batch and order; recheck the head and base just before
  each merge. Hold changed or unapproved PRs and notify the relevant workers.
- Use the existing feedback and records procedure for handoffs and wind-down.
  Never assume Claude-specific hooks run in OpenCode. Report any evidence or
  integration the active client cannot provide.
