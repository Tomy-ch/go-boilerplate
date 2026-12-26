---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [ci, tooling]
---

# ADR-0089: Local git hooks hold only what a push makes irreversible

## Status

accepted

## Context

A check can run in a local git hook, in CI, or in both. A hook reports before the push, but it
runs on the developer's machine and can be bypassed. CI reports minutes later, but it runs on
every pull request.

Most checks lose nothing by reporting after the push, because the next commit fixes what they
find. A few do lose something: by the time CI reports, the harm is already done. Running every
check in both places also has a cost that grows with parallel work. Each worktree on one machine
pays for its own run, and a saturated machine makes checks fail for reasons unrelated to the
change.

## Decision

A local hook holds only what is too late to fix once the commits reach the remote. A secret stays
public even after the branch is fixed, and a commit message cannot change without rewriting pushed
history. A workflow runs as soon as it is pushed, so an unpinned action or a job without its egress
limit has already run by the time CI rejects it. Every other check runs in CI, because a later
commit can fix what it finds, and because several worktrees on one machine would each pay for a
check that CI repeats anyway.

lefthook (`.lefthook.yaml`) defines the hooks. The checks are:

- `commit-msg`: `commitlint`.
- `pre-push`: the secret scan, and `pin-actions` and `egress` when the push touches the files they
  read. The secret scan has two parts: `secret-scan` reads the working tree, and `secret-scan-push`
  reads the lines added by each commit being pushed, because those commits become public too.

All four also run in CI, because a hook can be bypassed and an edit made in the GitHub web UI
never meets one. The hooks that keep a checkout usable or record an event (`post-commit`,
`post-merge`, `post-checkout`) are not checks, and this decision does not limit them.

The `commit` skill does not bypass the hooks. Each commit message is checked when it is written,
which is the last moment it can be corrected without rewriting history.

## Consequences

### Positive Consequences

- Committing and pushing stay fast, however many worktrees are open.
- A malformed message, a secret, or an unprotected workflow is stopped while it can still be
  corrected.

### Negative Consequences

- Lint and test failures appear only after the push. Whoever wants the answer sooner runs the
  `make` target by hand.
- The secret scan does not read commit messages. When the hook is bypassed, a secret added in one
  commit and removed in a later one can go unreported until the weekly scan of the full history: on
  a pull request, CI reports such a secret only if its issuer confirms that it is live.
- `pin-actions`, `egress` and `secret-scan` read the checked-out tree. When another branch is pushed by
  name, only `secret-scan-push` reads what is being pushed, and CI is the first to check its workflows.
- `commitlint` and the secret scan run in a container, so committing and pushing need Docker.

## Alternatives Considered

### Mirror the CI contract in local hooks

Failures appear before the push. Rejected: every worktree pays the cost again, and nothing the
other checks find is lost by waiting for CI.

### No local hooks; rely entirely on CI

Simplest. Rejected: by the time CI reports one of the four, it can no longer be taken back.

## Notes

- Source: `.lefthook.yaml`.
- A hook command shares its gate definition with CI through a `make` target rather than
  restating the tool invocation, so the two cannot drift.
