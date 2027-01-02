---
name: cluster-bootstrap
description: >-
  Start, grow, shrink, or wind down an OpenCode cluster of one lead and
  independent worker sessions in separate Git worktrees.
---

# Bootstrap an OpenCode cluster

Execute the [canonical cluster setup procedure](../../../.claude/skills/cluster-bootstrap/SKILL.md)
and its [repository settings](../../../.claude/skills/cluster-bootstrap/references/local.md)
and [stricter rules](../../../.claude/skills/cluster-bootstrap/references/stricter-rules.md)
without dropping steps. The substitutions below cover session identity, connection,
and skill invocation. The canonical standing answers, approval gates, worktree
policy, first brief, ledger, handoff, and cleanup still apply.

1. Confirm the requested operation, worker assignments, worktree paths, and
   inputs needed for setup. Verify that the active client can create, discover,
   and address OpenCode sessions by exact ID before changing worktrees. Check
   separately that receipt exposes the actual sender to the recipient; exact
   addressing and a `delivered` result alone do not establish this. When an
   assignment depends on a trusted sender, report an unavailable identity
   mechanism before preparing worktrees. A cluster request must explicitly
   authorize the additional independent sessions. Ask for standing answers at
   canonical §1.4, not as an additional up-front gate.
2. Prepare the lead's own worktree and the workers' worktrees under canonical
   §1.1–1.2. Start new workers detached at the head of the live release line
   unless the repository's rules specify otherwise. Keep the main checkout out
   of worker operations and verify a real, ignored `tmp/` in every worktree,
   including the lead's. Follow the local policy for when to lease DB slots.
   Verify that each worktree resolves these OpenCode role skills from
   `.opencode/skills/` before starting work. A branch without the ports would
   otherwise fall back to the Claude definitions.
3. Establish which session is the lead in its own worktree. Reuse this session
   when it is already the designated lead; if an initial move is necessary,
   verify its new location before continuing. Register verified existing worker
   sessions or create empty worker sessions in the designated worktree roots.
   Registration is preparation only: the owner connects and starts the worker
   role by sending the startup text. Do not send a startup prompt on the owner's
   behalf. Record each role, session ID, and exact worktree in the private lead
   ledger.

   Once the sessions are registered, give the owner both of the following
   copyable blocks for each worker in the same reply. If the lead is in a
   separate session, also give its connection command using its own ID and
   worktree. Label the terminal command and the message to paste. Fill in actual
   IDs and absolute paths from the private ledger. Verify each session exists
   at that location before displaying the command: `--session` can create a
   session if the ID does not exist. The terminal must connect to the same
   OpenCode server that holds those sessions.

   ```sh
   opencode --session <worker-session-id> '<absolute-worker-worktree>'
   ```

   ```text
   @cluster-worker 統括: <lead-session-id> / 委任: この統括が「所有者の回答（日付）」として伝える私の答えに従ってよい。停止点に当たらない計画は、統括の承認で着手してよい。
   ```

   The terminal command uses the **worker's** `ses_…` ID to open the existing
   session. The message uses the **lead's** `ses_…` ID, with no `@` before the
   ID. Use the canonical delegation text above as written unless the owner
   supplies narrower wording or the local stricter rules specify other wording.
   Explain both sentences as required by §1.3. The default does not extend
   authority to `AGENTS.md`, `CLAUDE.md`, or settings files. Tell the owner to
   send the single-skill message directly in the opened worker session before
   assignment. Where the CLI supports `--prompt`, also give the owner the
   one-line startup form from §1.3: add `--prompt` with the exact, shell-quoted
   startup message to the connection command and have the owner run it. The
   two blocks remain available for clients that take direct input after
   connecting. Include `--server` with the appropriate address if the verified
   sessions do not live on the local background service. If the lead session
   ID changes, the owner must renew the startup
   line in each worker; do not stop a working session unless §1.3 permits it.
   If the worker reports a missing value or the owner used the wrong session,
   provide the same command and the exact text still needed in that worker
   session. Keep the assignment pending until that session acknowledges the
   owner's direct input.

4. Before sending the first brief, apply canonical §1.4 and §2 with the local
   stricter rules. Ask the owner only for standing answers assigned to them.
   After each worker acknowledges the role and direct delegation, send the
   complete six-part §1.5 brief to its exact session ID. Keep `所有者の回答（日付）`
   verbatim and separate from `統括の判断`. Use the canonical §1.6 delivery-failure
   procedure, replying to the sender's verified ID unchanged and retaining
   §1.6's first-line labels and headings. If this client cannot establish the sender, do not treat delivery
   or a pasted sender name as evidence of authority. Leave the affected
   approval pending; do not replace the canonical approval route.
5. For shrinking or wind-down, apply the canonical record-preservation and
   cleanup checks. Wait for each affected worker's acknowledgement, verify
   record copies and clean/reachable Git state, confirm any slot release
   required by the local rules, and ensure sessions have left the worktree
   before removal. Never force-remove or delete a session as a cleanup shortcut.

## Complete the lead handoff (canonical §1.7–1.8)

After setup, growth, or shrink, update the private lead ledger **in the lead
worktree** with the assignment roster and the other sections from canonical
§1.7 and the local rules. Then the lead must call the OpenCode skill tool with
`id: "cluster-lead"` and continue under that skill in the **same lead session**.
If bootstrapping from a separate session, send the registered lead the handoff
instruction with the ledger path; the lead itself calls the skill tool and
acknowledges that it loaded the skill and read the ledger. A successful send,
displaying `@cluster-lead` to the owner, or loading it in the bootstrap session
while another session remains the lead does not complete the handoff. If the
lead cannot acknowledge, report the handoff as pending. A full wind-down ends
with canonical §4 rather than starting another lead.

Keep session IDs and authority records out of PRs, issues, and tracked files.
On resumption, reload the applicable role skill and read its private records.
