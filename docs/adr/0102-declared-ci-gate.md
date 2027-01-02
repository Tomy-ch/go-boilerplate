---
status: accepted
date: 2026-12-25
deciders: [maintainers]
tags: [ci]
---

# ADR-0102: Decide the required pull request checks from a declaration

## Status

accepted

## Context

Branch protection requires one check, `ci-gate`, which reports for all the others. Most checks
start only when a pull request changes a path they read, so a check that did not start is
usually correct.

A gate that waits for whatever runs appear on the head commit cannot tell a check that was not
needed from one that should have started and did not. Such a pull request merges with nothing
reported as failed.

## Decision

Declare when each check starts in `.github/settings/checks.json`. Generate `on.pull_request` of each
workflow from it, and have `ci-gate` work out from the same declaration which checks to wait for.

**Which checks are required.** The gate reads the merge commit. It takes the declaration of the
base, adds the checks that the merged tree declares, and applies both to the changed files. When
the base has no declaration, it uses the merged tree alone. A declaration that cannot be read
fails the gate.

**What counts as passing.** The latest workflow run of every required check must have concluded
`success`. A check that started without being required must also succeed. The gate fails as soon as
one of them has failed, without waiting for the rest, and its summary shows the state of every
check. It gives no result, passing or failing, in its first two minutes, because runs may still be
appearing. A required check with no run five minutes after the gate starts fails by name. The gate
reads workflow runs only, because anyone who can push can write a commit status or a check run.

**Which runs belong to a pull request.** Every declared check names its runs after the pull request
number, the base and the action that started them. The gate counts only the runs on its head commit
that carry its own number and its base, and takes the latest one of each workflow, identified by its
file. A run whose name it cannot read does not count, so a check with no matching run fails as one
that never started.

**Removing a check.** A pull request cannot delete the workflow of a check that its base declares,
even when the check would not start for that pull request. The exception is a check the base
already marks `removable`; the gate then names it in a warning. The checks that a project is
expected to remove during setup carry the mark from the start. Any other removal or rename takes
two pull requests.

**Promoting a branch.** A pull request from `release/*` or `hotfix/*` of the same repository into
`develop`, `staging` or `production` is a promotion. The removals it carries were decided when
they entered that branch, and the mark may not have reached the promotion target yet. The gate
therefore names a deleted check in a warning instead of failing. Every check that remains is
judged as in any other pull request.

**Changing the base.** Changing the base invalidates the runs created before the change, even when
the base is later changed back. It does not matter whether the change was made by hand or by GitHub,
which changes the base when the branch of a merged parent is deleted.

**What a declaration may contain.** A declared path must exist, and a declared pattern must start in
a directory that exists, unless the declaration gives a reason why it does not. A job must not skip
its own check on a pull request or continue on error, because either leaves the workflow run
successful. The exception is a check that needs a credential the project may not have configured.
The gate verifies this on every pull request, because renaming a file can break a declaration without
starting any check that reads it.

## Consequences

### Positive Consequences

- A check that should have started and did not blocks the merge, and the gate names it.
- The start conditions and the gate cannot disagree, because both come from one file.
- Removing a check is visible in review before it takes effect.

### Negative Consequences

- After its base changes, a pull request has to be closed and reopened, or pushed to, before the
  gate can pass. A stacked pull request needs this every time a parent is merged and its branch is
  deleted.
- GitHub evaluates `paths` against a limited number of changed files. A pull request above 3,000
  files can be left with checks that never start, and the gate fails it. Such a pull request is
  split. Only when it cannot be split does an administrator lift the `ci-gate` requirement to merge
  it, because every other pull request can merge without the gate until the requirement is restored.
- The gate reports the first failure it sees. A check that fails later shows only in its own result.
- The Actions list shows the pull request number and the base instead of the pull request title.
- The gate needs a checkout and a Go toolchain.

### What the gate does not catch

- **A declaration that is too narrow.** The gate waits for what is declared. The checks whose
  result depends only on the tree can be run without the path filter by hand before a promotion,
  but nothing requires that run.
- **A pull request that changes the gate.** The workflow and its code come from the pull request.
- **A removal that reached a release branch without the gate.** A direct push, or a merge made
  while the `ci-gate` requirement was lifted, is not stopped at the promotion either. The warning
  still names the check.
- **The moments after a base change.** A gate already running can pass before GitHub lists the
  change. The gate started by the change decides again and normally cancels the earlier one. A run
  whose creation was delayed past the change is counted as well, if its name carries the new base.
- **A pull request that forges a run name.** The workflow comes from the pull request, so its runs
  can claim another number and base. This matters when both pull requests share a head commit.
- **Pull requests from forks.** The run names have not been tried on one.
  <!-- boilerplate-only:begin -->
- **Every check, in the upstream boilerplate.** There the gate passes at once and reads nothing, so GitHub lets a
  pull request with failed checks merge. Only `make ci-verdict`, run before each merge, finds them. The reason is
  in [boilerplate-only conventions](../get-started/boilerplate-only-conventions.md).
  <!-- boilerplate-only:end -->

## Alternatives Considered

### Wait for the runs that appear

This needs no declaration. It cannot see a check that did not start.

### Wait for every check before reporting a failure

One result would then name every failure. The gate would also hold a runner until the slowest check
finished, although its result could no longer change.

### Read the pull request from the run

GitHub lists pull requests on each run. With several open on one head commit, every run lists all of
them, so the list does not say which one started it.

### Require every run on the head commit to succeed

No run name would be needed. A pull request would then fail for a check that another one started,
and would not notice that its own run was missing.

### Let a pull request state that it removes a check

This takes one pull request instead of two. It also lets any pull request drop its own checks.

### Require the mark at the promotion target

The promotion would need no rule of its own. A removal would then take two promotions, or an
administrator lifting the requirement, although the release branch had already accepted it.

### Rerun every check when the base changes

Adding `edited` to every workflow would discard the old results. The same event fires when a
title or a description is edited, which is far more common than a base change, and each edit would
cancel and restart every check.

### Keep the results after an automatic base change

A stacked pull request would not have to be pushed to or reopened after its parent merges. The
earlier results did not test the combination with the new base, which matters when the parent was
squash-merged and resolving a conflict changed its content.

### Run the gate from the base with `pull_request_target`

A pull request could no longer change its own gate. GitHub restricts this trigger on public
repositories by default, so every project created from this repository would have to relax its
Actions policy.

### Declare the checks in TOML

TOML allows comments. The Go and Node.js standard libraries do not read it, so the gate would need
its own parser or a dependency. A reason that matters is a value in the declaration instead.

### Call every check from one workflow

The gate would know the full set without asking GitHub. Checks could no longer be cancelled one
at a time, and one workflow would carry the wiring of all of them.

### Treat a check that never started as a warning above 3,000 files

No administrator would be needed. The gate would then miss exactly what it exists to catch.

## Notes

- [ADR-0097 (multi-layer-security-scanning)](0097-multi-layer-security-scanning.md) decides which
  scanners may block a change. This decision covers how their results reach the merge requirement.
- `.github/workflows/README.md` describes how to declare a check, and
  `docs/get-started/setup-repository.md` holds the procedure for a pull request above 3,000 files.
