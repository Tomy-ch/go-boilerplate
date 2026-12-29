---
name: commit
description: >-
  Analyze working-tree changes, propose coherent Japanese Git commits, and create them after explicit approval. Use when the user asks to commit current changes or split a mixed change set. Enforces this repository's protected-branch, staging, commit-prefix and confirmation-gated push rules. Supports `--dry-run` and `--scope=staged|all`. Do not use to push or open a pull request (`submit-pr`).
---

# Scoped Git Commit

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

Parse `--dry-run` and `--scope=staged|all` (`all` is default). Never commit without first presenting the proposed grouping and receiving explicit approval.

## Preflight

1. Record the current HEAD as `ORIGINAL_HEAD` before running `make gate-fix` once. It runs on every commit, while `fix` uses the same full-config lint as `lint`, so the load band defers it in `ci-first` and CI's lint reports formatting drift instead; a bare `make go-fix` still runs unconditionally. When the band defers it, producing no changes is by design and does not mean the tree was already formatted. If it fails, follow [Inspect a failure](#inspect-a-failure). Otherwise include its resulting changes in the candidate set.
2. Inspect branch, `HEAD`, staged and unstaged status, diff summaries, and merge/cherry-pick/rebase state. If HEAD moved after the baseline was recorded, follow [Inspect a failure](#inspect-a-failure) and stop.
3. Stop without writing if the branch is `production`, `develop`, `staging`, or `release/*`; if there is no in-scope change; or if a Git operation is in progress.
4. When available, inspect the current branch's PR. If it is merged, recommend a fresh feature branch before committing from the current active release line resolved by `make base-branch` from `origin`'s live state—not the merged PR's `baseRefName`, which records the line where the old work merged and may now be one release behind, nor `gh repo view --json defaultBranchRef`, whose default branch can lag behind the active line. Stop and report rather than guessing if that base cannot be resolved. If `git switch -c` from `origin/<base>` establishes the protected base as the new branch's upstream, the eventual push must use the explicit refspec `git push -u origin <new-branch>`, never a bare `git push`. Do not switch branches without approval. If the PR is open, retain the branch; after verification, report that the commits are local and wait for explicit push confirmation.
5. Read `.lefthook.yaml` when present so the proposal can name the checks that will be run once after all split commits.

After an approved switch to a fresh feature branch, record its HEAD as the new `ORIGINAL_HEAD` before continuing.

## Inspect and propose

Read both staged and unstaged diffs, unless `--scope=staged` was supplied. Treat generated output and `vendor/` as riders: they belong with the source change that caused them.

Use exactly one prefix per commit:

`Feat:`, `Fix:`, `Refactor:`, `Perf:`, `Docs:`, `Test:`, `Build:`, `CI:`, `Chore:`, `Style:`, or `Revert:`.

Create one commit per semantic change. Tests can accompany the implementation they validate; documentation is otherwise independent; unrelated formatting is a separate `Style:` commit. Propose the result in Japanese, with every file and a short rationale. State that each commit uses `--no-verify`, then that the complete pre-commit gate runs once after the final commit.

When asking for approval, show numbered choices in the user-facing response. Put the recommended
grouping first as `1. (推奨) ...`; make a numeric reply sufficient even if no choice UI appears.

For `--dry-run`, provide the proposal only.

## Create approved commits

For each approved group:

1. Stage only the listed paths. Never use `git add .`, `git add -A`, or `git commit -a`.
2. Commit with `git commit --no-verify` and a Japanese message headed `<Prefix>: <title>`. If the change applies a documented review finding, add its `Refs:` footer. Follow the [Codex attribution format](https://github.com/openai/codex/blob/main/codex-rs/ext/git-attribution/src/world_state.rs): leave one blank line before the footer block, preserve other trailers, and end the message with `Co-authored-by: Codex <noreply@openai.com>` exactly once.
3. Do not amend, force-push, disable signing, or use destructive reset commands.

Before running `git add` for each group, record the current HEAD as `GROUP_HEAD` and record the staged paths, modes, and object IDs with `git diff --cached --raw --no-abbrev`. If either `git add` or `git commit` fails, pause the group and follow [Inspect a failure](#inspect-a-failure).

## Inspect a failure

Inspect the current worktree before retrying the command or offering recovery. A failed or interrupted invocation can leave the index updated or a commit already created.

- Run `git rev-parse HEAD` and compare it with `GROUP_HEAD` for a group failure, or with the recorded HEAD before formatting or verification. Use `git merge-base --is-ancestor <ORIGINAL_HEAD> HEAD` to check the baseline before listing commits in `git log --oneline <ORIGINAL_HEAD>..HEAD`. For each new commit, use `git log -1 --name-status <commit>` and inspect its patch with `git log -1 -p <commit>` when needed to compare it with the approved grouping. If the baseline is not an ancestor, report the unexpected HEAD instead of attributing the history to this run.
- Run `git status --short --branch`, `git diff --cached --raw --no-abbrev`, and `git diff`. Compare the staged entries with the recorded index state and the approved group. Use status to account for untracked paths, which the diffs omit.
- In Japanese, report the failed command and exit status if available, whether HEAD moved, the completed commits and any unexpected paths, and what remains staged or unstaged. If a read fails or the prior state is unavailable, report what could not be verified.

Stop after reporting unless the Codex staging recovery below applies. After a group failure, offer `git reset --mixed <ORIGINAL_HEAD>` only if the inspected state confirms the commits to undo belong to this run. Explain its effects on HEAD, the index, and the working tree. Run it only after explicit approval. Never use `--hard`. After a verification failure, leave the commits in place.

### Resume after a Codex sandbox denial at staging

If Codex blocked `git add` from writing the index in the assigned worktree, retry the same path-limited staging command once only when the inspection confirms that the branch, HEAD, and staged entries match the pre-staging state, the worktree still matches the approved group, and no Git operation is in progress. Use the assigned worktree as the execution directory and the permission route authorized by the current Codex session. Keep the approval scope and the original paths.

If staging succeeds, inspect the staged diff against the approved group and resume at its commit step. If the retry fails or the required state or permission cannot be confirmed, report the current state and stop. A `git commit` failure still follows the stop-and-report procedure above.

## Verify and hand off

After every commit succeeds, run `lefthook run pre-commit --force` when available, then `make gate-fix`.

The hook sizes itself: `.makefiles/load.mk` decides from the number of open worktrees whether heavy Go gates run at full speed, throttled, or are deferred to CI. `make load-status` reports the current band; `repo-ops` section 19 explains it. Do not work around that decision by invoking `make go-lint` or `make go-test` directly to "really" verify: with several worktrees open, a full local lint costs minutes of saturated host to rediscover what CI re-runs identically. Report what the band did and let the push carry the rest.

1. Run `make -s load-status` and note the resolved band, so the later summary can state which verification actually happened: locally under `full` / `low`, or deferred to CI under `ci-first`.
2. Record HEAD before verification. Run `lefthook run pre-commit --force` when available. Run `make gate-fix` only if the hook succeeded or was unavailable.
3. If verification fails, follow [Inspect a failure](#inspect-a-failure) and stop.
4. If the final formatter changes files, show the diff and ask whether to create a follow-up commit.
5. Do not push automatically. For an existing PR branch, report that the commits are local, ask exactly 「変更はローカルにコミット済みです。これらの変更をプルリクエストにプッシュしますか？」, and stop for the user's answer. Never force-push, rebase, or push directly to a protected branch.

Report created commits, verification outcome, remaining changes, and that no push was performed. When the band was `ci-first`, state plainly which gates were deferred and that CI is what verifies them; do not say 「検証が通りました」 without that qualification.
