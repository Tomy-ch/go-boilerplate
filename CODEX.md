# Codex CLI Operational Safeguards

This file applies only to Codex CLI. It supplements `AGENTS.md`; shared repository rules remain
authoritative unless this file states a Codex-specific execution detail.

## Closed Loop feedback

- When you find a concrete problem in a skill, rule, document, CI check, or tool, save a finding
  during the work with `sh .agents/closed-loop/marks.sh --feedback-note` before the context may be
  compacted. Give it a `kind: skill`, `kind: documentation`, `kind: tooling`, `kind: ci`,
  `kind: ai-misread`, `kind: architecture`, or `kind: developer-experience` first line, then
  `## Friction`, `## Evidence`, and `## Suggested Improvement` sections on stdin.
- Write a checkable result or a same-repository reference for the evidence and name the concrete
  change that would help. Routine activity and aggregate counts alone are not findings. Leave out
  transcript excerpts, sensitive values, and local paths. An updated note replaces the previous
  one, so carry forward any finding that still applies.

## Git operations

- When synchronizing a feature branch with its PR base, run `git merge origin/<pr-base>` without
  supplying a commit message. Preserve Git's generated merge subject and body; do not rename it
  to a conventional-commit-style subject such as `Merge: ...`.
- Do not amend, rebase, squash, or force-push unless the user explicitly requests that operation.
- When a GBP pull request merge is authorized, run
  `sh .codex/scripts/gh-pr-merge.sh <PR number> <approved head SHA>` wherever a workflow calls for
  `gh pr merge`, from a checkout whose merge check matches the pull request's base.
- Use this repository's `/commit` workflow for every commit. Do not stage, commit, or push
  manually; `/commit` owns change grouping, verification, and an ordinary push for an open PR.
  The one exception is concluding a conflicted merge: after the user chooses to commit,
  `resolve-merge` stages the resolved paths and commits the open merge itself, because `/commit`
  stops while a Git operation is in progress. The exception does not cover pushing.
- Use this repository's `/submit-pr` workflow to create or update a pull request. It owns the
  PR template, review decision, and required push confirmation.

## Scope and confirmation

- A user request to implement, change, fix, or configure this repository authorizes every
  non-destructive edit required anywhere inside the repository. Do not ask whether an individual
  file may be changed.
- Treat an implementation request as active until its stated acceptance criteria are met. Do not
  present partial work as complete, ask whether to continue after an ordinary implementation step,
  or end a turn merely because one check is pending. Continue through implementation, verification,
  and remediation; report a genuine blocker only when a human decision, new authority, or an
  external-state change is required.
- Do not ask for confirmation of normal implementation commands, including `git add`, `git
  commit`, and an ordinary `git push` to the current feature branch. Check the worktree to avoid
  including unrelated changes, but perform that check without pausing for confirmation.
- Do not broaden the task: configuration changes for Codex belong under `.codex/` or this file.
  Do not modify `AGENTS.md` for Codex-only behavior unless the user explicitly asks.
- Before changing behavior outside the user's stated scope, report the consequence and ask for
  direction.
- When a skill asks the user to choose, show the choices in the user-facing response as a numbered
  list. Put the recommended choice first as `1. (推奨) ...`; number the remaining choices in order.
  Make a numeric reply sufficient even when the interface shows no separate choice controls.

## Execution and approval policy

- Act autonomously inside this repository and an assigned Git worktree. A prior `go`, `proceed`,
  `fix`, or implementation request authorizes ordinary reversible work required to complete it.
- Do not ask for confirmation for repository-local inspection, edits, file moves/removals owned by
  the task, generation, formatting, compilation, tests, lint, validation, Git inspection,
  synchronization, or GitHub metadata reads related to a user-referenced repository, issue, PR,
  or branch.
- Treat an explicitly assigned worktree as trusted task workspace even when its path differs from
  the primary checkout. Do not stop merely because of that path difference.
- When relying on an existing command allow rule, pass the target directory as the execution tool's
  `workdir` and invoke the command directly in the argument order matched by the rule. Do not add
  leading environment assignments, `env`, shell wrappers, or options before a matched subcommand
  when they would change the matched prefix. Keep any arguments required by the task.
- If a command that should be covered fails with a sandbox permission error, compare the actual
  invocation with the applicable rule and check which rules the session loaded before changing
  worktree locations or widening permissions. Retry a matching invocation only if it preserves the
  intended operation and the failed attempt did not partially apply the change.
- Continue until acceptance criteria and validation succeed. Routine implementation steps are not
  synchronization points. Ask only for a material, non-derivable design/security decision, a
  repository-boundary crossing, sensitive-data access, a new dependency, unusually costly work,
  external persistent state, or a destructive/shared-state operation.
- Evaluate risk by effect: repository/worktree boundary, reversibility, shared mutation, external
  side effect, sensitive-data exposure, resource or deletion blast radius, and architectural or
  user-visible scope. Repository-local, reversible, task-scoped work proceeds without approval.
- For a real escalation, ask once at the highest meaningful level, explain the risk or unresolved
  decision, and group directly related operations. Never ask solely because a routine command is
  needed for an already-approved task.
- Treat starting task-owned services, sending HTTP requests to them, reading their traces, and
  stopping them as one authorized runtime-verification sequence when the user has approved the
  implementation or its plan. Do not ask in chat whether to perform each check, whether to inspect
  traces, or whether to continue after a check succeeds.
- If the sandbox blocks the Docker socket or loopback network, use the tool's permission escalation
  for the smallest scope that covers the remaining runtime checks. Group related checks into one
  request where the tool permits it, and reuse an approved scoped rule instead of prompting for
  `docker ps`, each HTTP request, and the trace lookup separately. A tool permission prompt does not
  create a new design decision or invalidate the user's existing authorization.
- If permission escalation is rejected, do not switch tools to evade the rejection. Finish checks
  that remain possible and report the exact blocked operation and reason once.
- Never force-push, delete remote refs, use `git branch -D`, `git reset --hard`, `git clean -fd*`,
  destroy shared stashes, or perform destructive DB/filesystem operations without explicit
  authorization or a governing repository policy. Do not modify another agent's worktree or branch
  unless the task explicitly requires it.

## Approval review

- After an observable, explicit command approval, record the work item and a stable operation
  identifier using `sh .codex/scripts/approval-review.sh record WORK_ITEM OPERATION`. Use the same
  work item identifier across retries. Store identifiers only. Tool success does not establish
  that a person approved a command.
- The GBP merge wrapper surfaces operations approved in at least two distinct work items across
  the repository's registered worktrees when GitHub confirms the merge. Evaluate those candidates
  in the completion response without waiting for another request. At other work boundaries, use
  `sh .codex/scripts/approval-review.sh candidates` for the same list. Treat missing records as
  unavailable evidence.
- For surfaced candidates, check the active rules and sandbox first. Propose a rule only when the
  operation is low risk and the proposed pattern cannot run arbitrary commands or code through
  extra arguments, environment variables, configuration, or a replaceable execution target.
  Consider a validated, fixed-purpose wrapper when a prefix cannot express these limits. Show the
  counts, the exact scope, and examples the rule would allow or block.
- Wait for explicit approval of each proposed rule. Put approved rules in a separate pull request
  and verify both allowed and rejected invocations. Keep the local approval records out of the PR.

## Separate Codex tasks

- When coordinating workers in separate Codex TUI tasks, have each worker report progress,
  blockers, and results in its own task. The coordinator uses the read-only `wait_threads` and
  `read_thread` tools to collect those reports instead of asking workers to send updates back.
- Use `send_message_to_thread` only when a worker needs a decision, an approval outcome, or new
  instructions to continue. Combine pending directions for the same worker into one message.
  This reduces inter-task approval prompts without skipping any required human decision or tool
  approval.

<!-- boilerplate-only:begin -->
## CI-first validation

- Unless the user explicitly asks for local verification, run test and lint workloads in CI. Do
  not consume the host machine's resources by running `make go-test`, `make go-lint`, `make sql-lint`,
  or their equivalent local commands; push the scoped change and use the resulting CI checks as
  the validation record.

## Generated SQL artifacts

- Generate the schema dump and the DAO from the assigned Git worktree, never from the primary checkout.
  With the shared database running and a slot held (`make slot-acquire`), run `make gen-query` from the
  worktree root: it builds a throwaway database from the worktree's migrations and generates both from it.

<!-- boilerplate-only:end -->

## Worktree and release synchronization

- Before investigating or changing an implementation request, fetch `origin`, resolve the latest
  numeric `release/*` branch, and update the local release branch to that remote state. Treat this
  as the work's required starting point, not as a later synchronization step.
- Never implement directly on a release branch. Create the task feature branch from the updated
  release branch.
- Perform every implementation task in a Git worktree beneath `$CODEX_HOME/worktrees/` (default:
  `~/.codex/worktrees/`). Do not use the primary checkout as the implementation location. When a task
  already has an assigned worktree, continue there rather than creating or modifying another checkout.
