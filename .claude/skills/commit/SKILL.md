---
name: commit
description: >-
  Analyze the current working-tree changes (staged + unstaged), group them into appropriately-scoped commits with the project's prefix convention (Feat / Fix / Refactor / Perf / Docs / Test / Build / CI / Chore / Style / Revert), and execute each commit in Japanese after user approval. Use it whenever changes are ready to be committed — 「コミットして」「変更をまとめて」. Respects `CLAUDE.md`'s git rules, and warns when the current branch's PR is already merged so a fresh branch is cut first. Do NOT use it to push or open a PR (`submit-pr`).
argument-hint: '[--dry-run] [--scope=staged|all]'
allowed-tools: Bash(git status:*), Bash(git diff:*), Bash(git log:*), Bash(git add:*), Bash(git commit:*), Bash(git branch:*), Bash(git rev-parse:*), Bash(git reset:*), Bash(git fetch:*), Bash(git switch:*), Bash(gh pr view:*), Bash(make gate-fix:*), Read, AskUserQuestion
---

# Commit

You have been invoked via `/commit`. Argument string: `$ARGUMENTS`

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

This command analyzes uncommitted changes in the working tree and produces one or more git commits with appropriate granularity and the project's prefix convention. All commit messages are in Japanese, per `CLAUDE.md`.

The git hooks run on every commit: the `commit-msg` hook checks the message with `commitlint`, while the message can still be corrected without rewriting history. Lint, tests and every other check run in CI after the push (ADR-0089 (local-hooks-irreversible-only)), so this command runs none of them. Formatting is the one exception (Step 0): it changes the files, so it has to come before the commit.

## Step 0. Auto-format

Before the first command that can change the repository, record the current HEAD as `ORIGINAL_HEAD`. It is the baseline every later failure inspection compares against, and the rollback target if anything fails during Step 5. Then run `make gate-fix` once to absorb formatting fixes (gofmt / goimports / auto-fixable lint rules). This removes the most common source of noise from the subsequent diff inspection.

```sh
git rev-parse HEAD   # save as ORIGINAL_HEAD
make gate-fix
```

`gate-fix` rather than `fix`, because this runs on every `/commit` and `fix` drives the same full-config golangci-lint as `lint`. `.makefiles/load.mk` therefore skips it in the `ci-first` band (`repo-ops` §19), and CI's lint reports the formatting drift instead. A bare `make go-fix` still runs unconditionally — an explicitly typed command does what it says.

If `make gate-fix` itself fails or is interrupted, do not continue: follow [Failure inspection](#failure-inspection) against `ORIGINAL_HEAD`, report, and stop. Any changes it produces are folded into the working tree and become part of the candidate change set inspected in Step 2. When the band deferred it, it produces no changes by design — do not read that as evidence the tree was already formatted.

## Step 1. Pre-flight Checks

Run these in parallel:

```sh
git rev-parse --abbrev-ref HEAD                      # current branch
git rev-parse HEAD                                   # current HEAD commit (must still equal ORIGINAL_HEAD)
git status --porcelain                               # staged + unstaged
git diff --shortstat                                 # unstaged summary
git diff --staged --shortstat                        # staged summary
git rev-parse --verify MERGE_HEAD 2>/dev/null        # detect ongoing merge
git rev-parse --verify CHERRY_PICK_HEAD 2>/dev/null  # detect ongoing cherry-pick
git rev-parse --verify REBASE_HEAD 2>/dev/null       # detect ongoing rebase
```

`ORIGINAL_HEAD` was recorded in Step 0. If HEAD no longer equals it, something other than formatting moved the branch: follow [Failure inspection](#failure-inspection) and stop rather than re-recording the baseline. The only exception is the user-approved branch switch in the Merged-PR check below, which re-records `ORIGINAL_HEAD` after it succeeds.

Bail out (do not commit) if any of the following:

- Current branch matches `^(production|develop|staging|release/.+)$`. Per `CLAUDE.md` git rules, never commit to protected branches. Inform the user and ask them to create a feature branch first (e.g., `feature/<issue-or-topic>`).
- Both staged and unstaged porcelain outputs are empty. Tell the user there is nothing to commit and stop.
- Any of `MERGE_HEAD` / `CHERRY_PICK_HEAD` / `REBASE_HEAD` is set. The repository is mid-operation; ask the user to resolve that first. An open merge is concluded by `resolve-merge` (its Step 6), not here.

### Merged-PR check (recommend a fresh branch when the current branch's PR is already merged)

After the branch passes the protected-branch bail-out, check whether the current branch already has an associated pull request that has been **merged**. Adding new commits onto a branch whose PR is already merged is almost always unintended — the commits would pile up on a dead branch that no longer flows into its base, and a later `submit-pr` would try to reopen / update a merged PR.

Run (gh CLI; degrade gracefully when `gh` is missing, unauthenticated, or there is no remote — in that case skip this check and continue):

```sh
gh pr view --json number,state,mergedAt,baseRefName,headRefName,url 2>/dev/null
```

Interpret the result:

- **No PR found, or `gh` unavailable** → continue normally (no action).
- **`state` is `OPEN`** → normal "existing PR branch" case. Continue; Step 6 already enforces the ask-before-push rule for PR branches.
- **`state` is `MERGED`** (or `mergedAt` is non-null) → STOP before committing and use `AskUserQuestion` to recommend cutting a new branch from the (latest) base:
  - Question: 「現在のブランチ `<headRefName>` は PR #`<number>` が既にマージ済みです。このままコミットすると、base に流れない死んだブランチに積み増しになります。新しいブランチを切って作業しますか？」
  - Options:
    - 「新しいブランチを切る（推奨）」 — propose a branch name derived from the pending change (e.g. `feature/<topic>`), confirm it, then refresh the base and switch:

      ```sh
      BASE=$(make -s base-branch)
      test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
      git fetch origin "$BASE"
      git switch -c <new-branch> "origin/$BASE"
      ```

      The base here is the **current** active release line, which `make base-branch` resolves from `origin`'s live state — not the merged PR's `baseRefName`. That field records the line the old work merged into, and a release line may well have opened since; branching off it would start the new work one generation behind. This is also why `gh repo view --json defaultBranchRef` is not the answer: the GitHub default branch lags behind the active line too. Note that `git switch -c … origin/release/*` sets the new branch's upstream to the **protected** base, so the eventual push must use an explicit refspec (`git push -u origin <new-branch>`), never a bare `git push` (which would target the protected base). The uncommitted working-tree changes carry over to the new branch. After the switch succeeds, run `git rev-parse HEAD` and record the result as `ORIGINAL_HEAD` before Step 2 — the old branch's SHA does not mark where this run's commits start on the new branch (once merged it may even be an ancestor, making `<ORIGINAL_HEAD>..HEAD` list base commits as this run's), so it can serve as neither the failure-inspection baseline nor the rollback target. Then continue the normal flow (Step 2 onward) on the new branch. **Exception:** under `--dry-run`, do not switch branches — only surface the warning and the recommended command, then proceed with the dry-run proposal.
    - 「このブランチのまま続ける」 — the user accepts committing on the merged branch; continue on the current branch.
- **`state` is `CLOSED`** (closed without merge) → not blocked, but note it to the user once (the branch's PR was closed) and continue.

Parse `$ARGUMENTS`:

| Flag | Effect |
| --- | --- |
| `--dry-run` | Produce the grouping proposal but do not stage or commit. |
| `--scope=staged` | Only consider currently-staged changes. |
| `--scope=all` | Consider both staged and unstaged (default). |

## Step 2. Inspect Changes

Collect detailed diffs to understand the nature of each change:

```sh
git diff --staged                     # full staged diff
git diff                              # full unstaged diff
git diff --staged --name-only
git diff --name-only
```

Treat the following as **rider files** — they never form their own commit, but ride along with the source change that produced them:

- Generated files: `**/*.gen.go`, `**/*.sql.go`, `*_mock.go`, `**/openapi.gen.yaml`, generated content under the portal guide output directory
- Vendored content: `vendor/**`

Example: an `openapi/**/*.yaml` change brings its `*.gen.go` outputs with it in the same commit. A `database/dml/**/*.sql` change brings its `internal/infrastructure/rdb/sqlc/gen/*.gen.go` outputs in the same commit.

## Step 3. Prefix Reference

Use exactly **one** of the following prefixes per commit (capitalized, English, colon-suffixed):

| Prefix | Purpose | Examples |
| --- | --- | --- |
| `Feat:` | New feature, new endpoint, new migration | New handler, new API in `openapi/`, new SQL under `database/migrations/` |
| `Fix:` | Bug fix (correcting behavior that deviates from intent) | Error-handling fix, logic correction |
| `Refactor:` | Internal cleanup without changing external behavior | Function split, rename, responsibility move, layer reorganization |
| `Perf:` | Performance improvement | Query optimization, N+1 elimination, allocation reduction |
| `Docs:` | Documentation change | `README*`, `docs/`, `*.ja.md`, code comments, release notes |
| `Test:` | Adding or fixing tests | `*_test.go`, test fixtures, test helpers |
| `Build:` | Build system, dependencies, tooling | `Dockerfile`, `go.mod` / `go.sum`, `makefile`, `.makefiles/**`, `mise.toml` |
| `CI:` | CI/CD configuration | `.github/workflows/**`, `.lefthook.yaml`, GitHub Actions related |
| `Chore:` | Miscellaneous chores | `.gitignore`, editor settings, `.claude/**`, other small tasks |
| `Style:` | Formatting-only changes that do not affect logic | Output of `make go-fix`, `gofmt`, `goimports` |
| `Revert:` | Undoing an existing commit | Output of `git revert`, or an equivalent manual revert |

Do not invent prefixes outside this list. When ambiguous, choose the closest match (most cases are one of `Feat` / `Fix` / `Refactor`).

### Path-based hints

| Path pattern | Candidate prefix |
| --- | --- |
| `internal/**/*.go` (non-test) | `Feat` / `Fix` / `Refactor` / `Perf` (judge from the diff) |
| `**/*_test.go` | `Test` |
| `openapi/**/*.yaml` | `Feat` (API change) |
| `database/migrations/**/*.sql` | `Feat` (schema change) |
| `database/dml/**/*.sql` | `Feat` / `Refactor` (new query vs. cleanup) |
| `docs/**/*.md`, `README*.md`, `*.ja.md` | `Docs` |
| `Dockerfile`, `docker/**`, `go.mod`, `go.sum`, `makefile`, `.makefiles/**`, `mise.toml` | `Build` |
| `.github/workflows/**`, `.lefthook.yaml` | `CI` |
| `.gitignore`, `.claude/**`, editor settings | `Chore` |

## Step 4. Propose Grouping

Build a list of proposed commits with appropriate granularity. Each item:

```txt
[N] <Prefix>: <short Japanese title>
    files:
      - path/to/file1
      - path/to/file2
    rationale: <why these belong in one commit>
```

### Granularity guidance

- **One semantic change = one commit.** Do not mix feature + refactor + fix into a single commit.
- **Tests may co-locate with the implementation they cover** (a new handler and its tests belong together). If you are only adding tests for existing code, that goes into a standalone `Test:` commit.
- **Generated artifacts co-locate with their source change.** When `openapi/*.yaml` changes, the regenerated `*.gen.go` files belong in the same commit. The output of `make gen-api` / `make gen-query` follows the same rule.
- **Formatting-only changes are standalone `Style:` commits.** Output produced by Step 0's `make gate-fix` may be folded into the appropriate existing group when it is clearly part of the same change; if it is unrelated, surface it as a separate `Style:` commit.
- **`Docs:` is standalone by default.** Exception: when documentation is part of a new feature (e.g., a README added alongside a new package), they may co-locate.
- **One prefix per commit.** If you feel the urge to write two, the grouping is wrong.

### Confirmation

Confirm the proposal via `AskUserQuestion`:

- Question: 「提案したコミット分割でよいですか？」
- Options: 「この提案で進める」 / 「修正したい箇所を指摘する」

When `--dry-run` is set, print the proposal and stop. Do not stage or commit.

## Step 5. Execute Each Commit

For each approved group, run the following in order. Before its `git add`, record the group's baseline: the current HEAD as `GROUP_HEAD` and the already-staged paths, modes, and object IDs as `GROUP_STAGED`.

```sh
# Record this group's baseline before staging
git rev-parse HEAD                    # save as GROUP_HEAD
git diff --cached --raw --no-abbrev   # save as GROUP_STAGED

# Stage only the files belonging to this group (never use -A / .)
git add path/to/file1 path/to/file2

# HEREDOC is required (preserves the title / blank line / body / footer layout).
# The commit-msg hook checks the message with commitlint.
git commit -m "$(cat <<'EOF'
<Prefix>: <short Japanese title>

<Optional body: what changed and why>

Co-Authored-By: Claude {running model} <noreply@anthropic.com>
EOF
)"
```

### Commit message rules

- **Title**: `<Prefix>: <Japanese title>`, aim for 50 characters or fewer.
- **Body**: Optional. If present, leave one blank line after the title and wrap around 72 characters. Prefer "why" over "what".
- **Language**: Japanese (per the output rule in `CLAUDE.md`).
- **`Co-Authored-By` footer**: Required. `Claude <model> <noreply@anthropic.com>`, where `<model>` is the identity of the model actually executing the commit, as the harness states it (e.g. `Opus 5 (1M context)`) — never guessed. Do not write a version number into this file: it would be the same fact in two places, and the copy nobody re-reads is the one that goes stale.
- **`Refs:` footer (review-applied commits only)**: when a commit applies a finding from `full-apply` / `impl-review` / `code-review` (the change traces back to a review ledger), add a `Refs: <reviews-dir>/mod_*.md (<severity>)` line in the footer so the commit links to the finding. Omit it for ordinary commits.
- **HEREDOC**: Required (keeps the title + blank line + body + footer layout intact).
- **`--no-verify`**: Never. The `commit-msg` hook is the last check a message meets before it becomes history.
- **Never use `-a`, `git add -A`, or `git add .`.** Always stage files by name (avoids sweeping in `.env` or credentials).
- **`--no-gpg-sign` and `--amend` remain prohibited** (`--amend` is also hard-blocked by `permissions.deny`). To revise the last commit, `git reset` (mixed — never `--hard`) to unstage everything, then re-`git add` the intended files and recommit; a bare `git reset --soft` can leave stale index entries, so prefer the mixed reset + explicit re-add.

### Error handling

If `git add` or `git commit` fails or is interrupted for any group (file-path typo, mid-operation state that slipped through pre-flight, GPG signing failure, a killed process, etc.):

1. Pause immediately. Do not continue with the next group, and do not retry the failed command except through the two retries in [Failure inspection](#failure-inspection).
2. Follow [Failure inspection](#failure-inspection) against `GROUP_HEAD` / `GROUP_STAGED` before saying anything about recovery. A failed or interrupted `git add` / `git commit` can still have updated the index or created the commit, so the exit status alone does not say what state the branch is in.

### Failure inspection

Step 0's formatting and Step 5's staging and commit both come here when they fail or are interrupted. Inspect the worktree first: no retry, rollback, reset, or further commit happens before this inspection has been reported.

1. Run `git rev-parse HEAD` and compare it with the recorded HEAD for the phase that failed — `GROUP_HEAD` for a group failure, `ORIGINAL_HEAD` for Step 0.
2. Check that `ORIGINAL_HEAD` is still an ancestor of HEAD with `git merge-base --is-ancestor <ORIGINAL_HEAD> HEAD` (exit 0 = ancestor). This command is outside this skill's `allowed-tools`, so it may ask for permission; if it is denied or unavailable, record the ancestry as unverified and report it that way.
   - When it is an ancestor, list this run's commits with `git log --oneline <ORIGINAL_HEAD>..HEAD`. For each, read `git log -1 --name-status <commit>` (and `git log -1 -p <commit>` when needed) and compare it with the approved grouping, noting any path that belongs to no approved group.
   - When it is not an ancestor, or ancestry is unverified, do not attribute the history to this run: report the unexpected HEAD instead.
3. Run `git status --short --branch`, `git diff --cached --raw --no-abbrev`, and `git diff`. For a group failure, compare the staged entries — paths, modes, and object IDs — with `GROUP_STAGED` and the group's file list. Use the status output to account for untracked paths, which neither diff shows.
4. Treat anything you could not read, or a recorded baseline that is missing, as unknown — say so rather than inferring it.
5. Report in Japanese, then stop unless one of the two retries below applies:
   - the failed command and its exit status (if known) and captured stderr, plus which group failed (`[k]` index and proposed title) when it was Step 5
   - whether HEAD moved, and from which recorded HEAD
   - the commits actually created and their contents, and any unexpected paths
   - what remains staged and unstaged (including untracked paths)
   - what could not be verified

Recovery comes only after that report:

- **Step 5 `git add` refused by a permission boundary** (for example, the sandbox denied writing the index), not declined by the user → retry precisely the same `git add` with the same explicit paths, at most once, and only when all of these hold:
  - the branch still matches the one recorded in Step 1, HEAD equals `GROUP_HEAD`, and `git diff --cached --raw --no-abbrev` is identical to `GROUP_STAGED`
  - `git diff` and `git status --short` for the group's paths still show the working-tree change approved in Step 4
  - no Git operation is underway: Step 1's `MERGE_HEAD` / `CHERRY_PICK_HEAD` / `REBASE_HEAD` checks come back unset, and no `index.lock` exists at `git rev-parse --git-path index.lock`
  - the active Claude Code permissions authorize the retry: the current permission rules allow the same command, or it goes through the normal tool approval prompt and the user approves it

  Run the retry from the same worktree this run started in. A user denial, or a hard block (a `permissions.deny` rule, a hook, a classifier block), gives no authority to retry, to change the permission mode, to disable the sandbox, or to try a different tool, command, or directory. If staging succeeds, compare `git diff --cached --raw --no-abbrev` and `git diff --cached` with `GROUP_STAGED` plus exactly the group's files, then resume at that group's `git commit` and continue with the remaining groups. If the retry fails, any condition cannot be verified, or the retry is not authorized, report the current state in Japanese and stop; the options below still apply. A `git commit` failure never takes this route.
- **Step 5 `git commit` refused by `commitlint`** → the message is wrong, not the change. When HEAD equals `GROUP_HEAD` and the staged entries are `GROUP_STAGED` plus exactly the group's files, correct what `commitlint` named and run the same `git commit` again with the corrected message. If a second message is refused too, or the hook failed for another reason (Docker is not running, the image does not build), report and stop. Never pass `--no-verify` to get past it.
- **Step 5 group failure, and the inspected state shows commits from this run on top of `ORIGINAL_HEAD`** → use `AskUserQuestion`:
  - Question: 「ここまでに作成したコミットをどうしますか？」
  - Options:
    - 「ロールバックする (`git reset --mixed <ORIGINAL_HEAD>`)」 — rewinds HEAD to `ORIGINAL_HEAD`, keeps every change in the working tree, clears the index
    - 「そのまま残して停止する」 — keep the commits and hand control back to the user

  If the user chooses rollback, run `git reset --mixed <ORIGINAL_HEAD>` and confirm with `git status` and `git log --oneline -n 3`. Never use `--hard`.
- **Ancestry not verified, HEAD unexpected, or nothing to undo** → do not offer the reset; hand the reported state back to the user.

## Step 6. Push Policy and Final Reminder

- **Do not auto-push** (per `CLAUDE.md` git rules).
- Do not run lint or tests here to "make sure"; CI runs them on the pull request.
- Report to the user:

  ```txt
  N 件のコミットを作成しました。lint とテストは push 後に CI で走ります。
  プッシュは手動で実行してください: `git push`
  ```

- When working on an existing PR branch, follow `CLAUDE.md` and ask before pushing:
  「変更はローカルにコミット済みです。これらの変更をプルリクエストにプッシュしますか？」

## Constraints (Summary)

- ❌ Direct commits to `production` / `develop` / `staging` / `release/*` branches
- ❌ Auto-running `git push` / `git push --force` / `git reset --hard` / `git checkout --` / `git clean -f`
- ❌ `--no-gpg-sign` / `--amend`
- ❌ `git add -A` / `git add .` / `git commit -a` (always name files explicitly)
- ❌ Mixing multiple prefixes in one commit
- ❌ `--no-verify` on any commit
- ✅ Japanese commit messages
- ✅ HEREDOC for the message
- ✅ `Co-Authored-By` footer
- ✅ Stage only the files in the current group
- ✅ `make gate-fix` once at Step 0 before inspection
- ✅ Capture `ORIGINAL_HEAD` at Step 0 before `make gate-fix`, and `GROUP_HEAD` / `GROUP_STAGED` before each group's `git add`
- ❌ Retrying, rolling back, resetting, or committing again after a failure before Failure inspection has been reported
- ❌ Retrying a failed step other than the one `git commit` with a message corrected after a `commitlint` refusal, or the single same-path `git add` retry after a permission-boundary refusal, verified unchanged state, and authorization by the active Claude Code permissions
- ✅ At Step 1, detect a current branch whose PR is already merged (`gh pr view`) and recommend cutting a fresh branch from the base before committing (degrade gracefully when `gh` is unavailable)
- ✅ On a Step 5 group failure, propose `git reset --mixed <ORIGINAL_HEAD>` via `AskUserQuestion` only when the inspected state shows this run's commits on top of `ORIGINAL_HEAD`

## Checklist

Before reporting completion, confirm:

- [ ] `make gate-fix` ran successfully at Step 0
- [ ] `ORIGINAL_HEAD` captured before Step 0's `make gate-fix`, `GROUP_HEAD` / `GROUP_STAGED` before each group's `git add`
- [ ] On any failure or interruption, Failure inspection was reported in Japanese (failed command / exit status, HEAD movement, commit contents, unexpected paths, staged / unstaged / untracked state, anything unverified) before any retry, reset, or further commit
- [ ] Any staging retry was the single same-path `git add` after a permission-boundary refusal, with the branch, HEAD, staged entries, approved working-tree change, and absence of an in-progress Git operation verified, and authorized by the active Claude Code permissions
- [ ] Commits were made on a non-protected branch
- [ ] Checked whether the current branch's PR is already merged; if so, recommended cutting a fresh branch (and acted on the user's choice)
- [ ] Repository was not mid-merge / mid-rebase / mid-cherry-pick
- [ ] The user approved the proposed grouping (unless `--dry-run`)
- [ ] Each commit has a single prefix
- [ ] Each commit message is in Japanese and includes the `Co-Authored-By` footer
- [ ] Each commit was passed via HEREDOC, without `--no-verify`
- [ ] `git add` named files explicitly (no `-A` / `.`)
- [ ] Generated artifacts co-located with their source change
- [ ] No automatic push was performed
