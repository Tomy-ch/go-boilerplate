# git and PRs (worker)

Details of `cluster-worker` §2 and §3. The steps themselves belong to `/commit`, `/submit-pr` and
`/resolve-merge`; this is what working in a reused worktree beside other windows adds.

## 1. Branching

**New work.** The worktree outlives a single assignment, so each one starts by cutting a branch from the
live line:

```sh
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git fetch origin "$BASE"
git switch --no-track -c feature/<n>-<slug> "origin/$BASE"
```

- `--no-track` keeps the upstream from being the protected line. The first push names the branch:
  `git push -u origin <branch>`.
- The base in the brief wins over the resolver when they differ; report the difference to the lead.
- Start from a clean tree. Leftovers of the previous assignment are reported, not carried along.
- The checkout hook resyncs `vendor/`. If a build still reports inconsistent vendoring, see `repo-ops` §18.
- Fetch only the ref that is needed; several windows share one object store and its ref locks.

**Continuing an existing PR.** Take the branch and base from the PR, and confirm this worktree is on it:

```sh
gh pr view <PR> --json headRefName,baseRefName,headRefOid
git branch --show-current
git worktree list
```

If another worktree holds the branch, git refuses to switch to it here. Tell the lead: the window has to
be started in that worktree, where the earlier plan and run record are as well.

## 2. Commits

- Do not put an issue number right after the prefix: `Fix: #N …` reads as a closing keyword and closes
  the issue when it reaches the default branch. In commit bodies write `Refs #N`.
- A mistake in a pushed commit message stays; put the correct fact in the PR body.

## 3. The PR body

- A PR that depends on another says so in its first line, and in the 「merge 可」 report.
- Fetch the current body before editing it; restoring a local draft drops what others added.

  ```sh
  gh pr view <PR> --json body --jq .body > tmp/pr-body.md
  gh pr edit <PR> --body-file tmp/pr-body.md
  ```

- A PR that touches `.claude/`, `.codex/` or `.agents/` names the behavior that changes for agents.

## 4. CI

- Read the failed step first: `gh run view <run> --log-failed`. While the run is still going, read the
  finished job instead: `gh api repos/<owner>/<repo>/actions/jobs/<id>/logs`.
- Retrying a transient failure follows `submit-pr` Step 8. After rerunning a single workflow, rerun CI
  Gate as well, or it keeps its old verdict.
- A skipped check is one the paths did not select. Confirm by name that those the diff should trigger
  ran.
- Tie a background watch to the head SHA, and start a new one after each push.

## 5. Taking the base in

- When the lead returns the PR as conflicting, merge the PR's own base with `/resolve-merge`. Run it
  even when git reports no conflict: derived artifacts go stale silently.
- Conclude a fully resolved merge with `git commit --no-edit`. `/commit` stops while `MERGE_HEAD` exists,
  so it cannot make this one commit.
- A conflict in the implementation is the worker's to resolve when one side is its own change. When it is
  unclear which behavior is right, leave the markers and ask the lead.
- If the base branch of the PR changed, merge the new line in. Changing the base alone does not
  re-test the PR against it.
- After the merge, search for uses of anything this PR removed or renamed. Code that arrived with the
  base may use it without a textual conflict.
- A resolution that changed behavior or a test's meaning is an unreviewed change (`cluster-worker` §5).
- A migration number, an ADR number or a glossary key taken by both sides goes to the lead: which side
  yields is about the order of the queue.
