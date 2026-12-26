# git and PRs (worker)

This is the detail of `/cluster-worker` §2 and §3. The prohibitions (force push, rebase, push after amend, checkout of a
protected branch) are owned by `AGENTS.md` *Git conventions*. How to call the
repository's checks and hooks is in `local.md` *Checks and load* (`local.md` is
`.claude/skills/cluster-bootstrap/references/local.md`).

## 1. Branches and worktrees

- Cut the branch from the current origin release line (`local.md` *Names*). Before using an old branch that has been
  waiting, merge the release line into it again.
- When you cut a follow-up PR in the same worktree, do not make a protected branch its upstream.

  ```sh
  git switch --no-track -c <新しい branch> "origin/<線>"
  git push -u origin <新しい branch>
  ```

- Recreating a worktree loses the previous round's review records in `tmp/`. Copy them first if you need them.
- Under worktree isolation, compound git commands that cd into another worktree, and `git worktree add`, are blocked.
  Either move into the tree with the EnterWorktree path and split the work into single commands, or leave isolation
  (ExitWorktree with keep) and run `git worktree add -b <branch> <path> origin/<line>` → `git branch --unset-upstream`.
- Fetch only the lines you need.
- When you copy a worktree with `rsync` or similar, `.git` is a one-line file pointing at the gitdir, so git operations
  inside the copy rewrite **the original worktree's index**. Remove `.git` when copying (run `git init` in the copy if
  it needs git). For checks that need a copy of the tree, build it with `git archive HEAD | tar -x -C <destination>`.

## 2. Commits

- **`local.md` *Checks and load* sets whether commits run the hooks**, merge commits included. Use `--no-verify` on a
  commit only where that section says so. Where it says nothing, commit without `--no-verify`. In a cluster, do not run a verification step at
  the end of `/commit`, where it has one (`/cluster-worker` §6). In a single window, follow the `/commit` procedure. None of this touches the push (§3).
- **Do not put an issue number right after the subject prefix.** `Fix: #N` is read as a closing keyword, and the issue
  closes on merge into the default branch. Move the number to the end ("Fix: …の…（#N）"). Do not write `Closes #N` in
  the commit body either; write `Refs #N`. Only `Closes` in the PR body closes an issue.
- Keep the default subject for a merge commit that merges in the release line
  (`git commit --no-edit`). The commit message check rejects a home-made subject such as `Merge: …` as a type. Put extra
  fixes made inside the merge in the body, or in a separate typed commit.
- **`git mv` puts the move in the index, and a plain `git commit` takes the whole index.** If you `git add` another path and
  commit while a move is staged, the move goes into that commit too. When you split commits by path, use
  `git commit -- <paths>`, and stage a move right before its own commit.
- Do not amend even when a commit body contains a mistake. Write the correct fact in the PR body.
- If a value that must not go in (a secret-shaped value, a shape that would need a suppression) gets into an unpushed
  branch, cut a new branch from the same base and restack by role with
  `git restore --source=<old> -- <paths>` or `git cherry-pick -n`. `git restore` changes the working tree only, so run
  `git add -- <paths>` right after it; without that, a file that is new in the old branch stays out of the commit with no error.
  Before deleting the old one, confirm that `git diff <old> <new>` is empty and that the old
  branch is not on origin. The full-history secret scan reads all local refs, so it never reaches zero while the old
  branch remains.
- **Do not commit build output.** `go build` without `-o` leaves its binary in the current directory; write it under `tmp/`.
  Look at `git show --stat` after each commit. If a binary got in, a later commit that deletes it leaves it in the history,
  and amend is forbidden. Restack as in the previous item on a new branch that never contains the binary
  (`git diff <old> <new>` may then show only the binary). If the old branch is already pushed, open the PR from the new
  branch and close the old PR.

## 3. Push

- Push with `git push -u origin <branch>`, with the setting for hooks in `local.md` *Checks and load*.
- **That section also decides whether the push hooks run locally or are left to CI.** When they are left to CI, run by
  hand, before every push, every secret scan that the push hooks hold, read their exit codes, and write each command and its result in the report. That
  section names them; when it names none, or fewer than the hooks hold, do not push; tell the lead. No setting lets a push go out without them.
- **Merge in the release line before the push, and confirm `mergeable` once the PR exists** (after `/submit-pr` opens it, and
  after each later push). A PR that conflicts with its base does
  not start `pull_request` workflows, so its check list stays at zero — that is not "still waiting". Read it with
  `gh pr view <PR> --json mergeable,mergeStateStatus`. If it is CONFLICTING, merge in (§6) and push again.
- **When pre-push fails, keep the log before retrying.** Run
  `lefthook run pre-push > <scratchpad>/pre-push.log 2>&1`, read which stage failed, then retry. Getting it through
  without knowing why is indistinguishable from skipping the check. Where the hooks run locally, state in the
  report that you used neither `--no-verify` nor `LEFTHOOK=0`, and give the log path.
- If it fails on something that `local.md` *Environment* lists, tell the lead.
- When deleting a remote branch, follow `local.md` *Workspace*.

## 4. PR body

- Japanese. Follow `.github/pull_request_template.md` (`/submit-pr`). The public-text scan is `/cluster-worker` §7.
- **In a cluster with that standing answer (`/cluster-bootstrap` §2), open the PR as a draft** (`gh pr create --draft`). CI runs on a draft as on any other PR. Do not turn it
  ready yourself; the lead does that right before the merge. Promotion PRs are the lead's and are not drafts.
- **Write `Closes #N` in the body for the issue it closes.** Without it, the issue does not close on merge. The keyword
  works only when the base is the default branch; with a non-default base, a manual Development link and a manual close
  after the merge are needed. Check the link with `gh pr view <PR> --json closingIssuesReferences`.
- Write the source of a decision in the fixed wording
  (`.claude/skills/cluster-lead/references/decisions-and-owner.md` §2).
- If you touch even one line of an agent configuration file (`.claude/`, `.codex/`), write under "下した決定" the lines
  you touched and that they do not change behavior.
- For a PR that depends on another PR being merged, write "#N の merge の後に merge します" at the top of the body, and add
  the order to the `merge 可` report too. If a review says the prerequisite section is not in the base, and the merge order
  resolves it, do not fix it; write the reason in the body.
- When the target branch is changed, fix the target line and the prerequisite statements in the body.
- **When you edit only the body without pushing, fetch the current body first and then edit it.** Restoring from a local
  draft erases what others wrote later.

  ```sh
  gh pr view <PR> --json body -q .body > <scratchpad>/body.md
  gh pr edit <PR> --body-file <scratchpad>/body.md
  ```

- **Do not edit the title or body right after a push.** An edit can start the PR's checks too, so the new head gets two runs and one is
  cancelled; the gate can read the cancelled one and turn red. Edit before the push, or once, all
  together, after the checks finish. If it turned red, follow the rule for a cancelled sibling run
  (`/cluster-worker` §3). After editing, send `merge 可` only once the new run is green.
- Neither `gh pr view` nor `gh issue view` can use `--comments` and `--json` together. Read comments with
  `--json comments`.

## 5. Chasing CI

- How to read the CI verdict is `/cluster-worker` §3.
- When it fails, read the failed step's log. Do not pull the whole log.
  - To read a failure in a run in progress early, pull it per job (`gh run view --log-failed` cannot read until the run
    completes).

    ```sh
    gh api repos/<owner>/<repo>/actions/jobs/<id>/logs --allow-escape-sequences | sed 's/\x1b\[[0-9;]*m//g' | rg '<語>'
    ```

  - Look at each step's conclusion first with `gh api repos/<owner>/<repo>/actions/jobs/<id>`, then pull the log.
- When a cancelled run on the same SHA leaves the gate red, do not re-run by hand; judge by the rule for a cancelled sibling run
  (`/cluster-worker` §3).
- For transient failures (runner preparation failure, "error sending request" when fetching a tool, Go test flakiness),
  first see whether `gh run rerun <run> --failed` passes, then investigate the cause.
- A skip is a check not selected by path. Confirm by name that the checks the diff touches passed, and report that.
- Stop the background mechanism that waits for CI by head SHA. Rebuild it for the new head on every push.

## 6. Merging in the release line

- The line to merge in is the base of that PR (`gh pr view <PR> --json baseRefName`); before the PR exists, it is the base the
  PR will have: the live release line, or the base the owner gave.
- Merge it in (do not rebase). Resolve conflicts with `/resolve-merge`. Do not fix generated files by hand; regenerate
  them.
- When a PR conflicts with an earlier PR in the batch and becomes DIRTY, the lead asks you to merge in.
- After retargeting to a new release line, merge in `origin/<new-line>`. Changing the target alone leaves the merge ref
  on the old base. Confirm that the checks `local.md` *Promotion* names for it are green before sending `merge 可` again.
- If adjacent paragraphs were each deleted by the other side and by you and they conflict, delete both, normalize to a
  single blank line, and confirm with `rg` that neither wording remains.
- If the other PR also rewrote the same item of `AGENTS.md`, take the new wording from the release line side and
  reapply only your intent.
- When you want to split your own fixes into a separate commit in the middle of a merge, do not unstage them with
  `git restore --staged` (the merged-in side's content of that file drops out of the merge commit). Commit the merge
  with the resolution only, and add the fixes after.
- When a table on one long line conflicts, bring up the three versions with `git checkout --conflict=diff3` (where that
  cannot be used, write them out with `git show :1:<path>`, `:2:<path>` and `:3:<path>`; when one of
  them does not exist, a side added or deleted the file, so leave it to `/resolve-merge`), split them at punctuation, and run
  `git merge-file`; this often resolves it mechanically. Do not use NUL as the split marker (the file is treated as binary).
- For a generated or resolved file that conflicts, follow `local.md` *Files to regenerate*.
- Even without a conflict, search with `rg` whether the new entry points or tests you merged in read what your PR removed
  (declaration fields, fixtures, addresses).
- For lines you settled as "the other PR deletes it, so resolve it by merge order", confirm after merging in that they are
  gone and that the replacing section does not depend on your premise, then correct the statement in the body to the
  facts.
- If you stacked a fix that changes the meaning of a feature or a test while resolving conflicts or merging in, put just
  that fix through review before `merge 可`.

## 7. Cleanup

- Worktree cleanup in a cluster is `/cluster-worker` §10.
- After `/submit-pr`, do the step that `local.md` *Steps added to the cleanup* gives for it.
- If you stacked implementation commits before the ADR wording was approved (against the paragraph after the list in
  `/cluster-worker` §2), cut a new branch from the base, put the approved ADR commit first, then cherry-pick the
  implementation commits. Delete the old branch only after the lead agrees.

## 8. gh pitfalls

- `gh run list --workflow X` returns 404 if X is not on the default branch. `--branch` also matches the head name of a
  fork's PR, so filter by event. The target of a query follows `GH_REPO` and set-default, so use `-R` to name origin.
- `gh api --paginate` emits each page's JSON back to back. Check total_count and duplicate IDs to confirm you read
  everything; do not say "none" from the first page alone.
- `env.X` in `gh ... --jq` reads only exported variables.
- The stderr of `gh release view <missing-tag>` is exactly "release not found". `gh api --include` prints the status line on
  the first line of stdout even for 4xx.
- When a Dependabot PR fails in the way `local.md` *Files to regenerate* describes for Dependabot, follow it.
- If a push dismisses approvals (`local.md` *Names*), pushing to a Dependabot PR removes the owner's approval, so mention that
  in the `merge 可` report.
