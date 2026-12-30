---
name: submit-pr
description: >-
  Push the current feature branch to `origin` and create or update its GitHub pull request, filling the body from `.github/pull_request_template.md` in Japanese and asking before any push. Its first action is to offer a pre-push `impl-review`; choosing to review cancels submit-pr, since the fixes it produces must be committed first. Use it whenever the branch is ready to go up — 「PR 作って」「プルリクにして」. Do NOT use it to commit the working tree first (`commit`) or to merge the PR.
---

# Submit PR

This skill pushes the current branch to `origin` and ensures a GitHub pull request exists for it. It handles two cases automatically:

- **Create**: no PR exists for the current branch → push (with `-u` if no upstream) and open a new PR.
- **Update**: an open PR already exists → confirm with the user, then push (the PR's diff auto-updates).

The PR body is filled from `.github/pull_request_template.md`. The skill never auto-pushes, never overwrites an existing PR's title/body, and never force-pushes.

At every confirmation with choices, show a numbered list in the user-facing response. Put the
recommended choice first as `1. (推奨) ...`, followed by the remaining choices in order, so a numeric
reply suffices even if no choice UI appears.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

## Preconditions

- `gh` CLI is installed and authenticated (`sh .codex/scripts/gh-read.sh auth-status` succeeds).
- Current branch is not a protected branch (`production` / `develop` / `staging` / `release/*`).
- Working tree is clean. If there are uncommitted changes, the skill aborts and suggests running `/commit` first.

## Step 0. Pre-flight Checks

Run in parallel:

```sh
git rev-parse --abbrev-ref HEAD                          # current branch
git status --porcelain                                   # working-tree state
git rev-parse --verify '@{u}' 2>/dev/null                # upstream existence
git log '@{u}'..HEAD --oneline 2>/dev/null               # unpushed commits (if upstream)
sh .codex/scripts/gh-read.sh auth-status
```

Bail out if any of the following:

- Branch matches `^(production|develop|staging|release/.+)$` → tell the user to switch to a feature branch.
- `git status --porcelain` is non-empty → tell the user to run `/commit` (or stash) first.
- `sh .codex/scripts/gh-read.sh auth-status` fails → tell the user to run `gh auth login`.

The four valid working states going into Step 2:

| Upstream | Unpushed commits | Meaning |
| --- | --- | --- |
| none | n/a | First push case |
| set | > 0 | Subsequent push case |
| set | 0 | Nothing to push; PR may still need to be created |
| set | 0 + PR open | Link-only update when requested (Step 2) |

### Step 1. Pre-push Local Review Gate (confirm)

For an existing PR with no unpushed commits and a link-only request, skip this gate and go to Step 2.

Immediately after the pre-flight bail-outs pass — **before composing anything or pushing** — ask whether to run a pre-push `/impl-review`. This is the single decision point for local review: a local review inspects the local diff on a different model than the implementer and catches gaps (auth / IDOR, DI / SQL, shared-schema propagation) that mocked tests miss, and it belongs before the change leaves the machine. Do NOT auto-run it.

Do not offer `settle-comments` as a review option. It runs unconditionally as the last implementation
step; if it has not run, the change is unfinished rather than unreviewed. Cancel this workflow and
send the user back to `settle-comments` instead of adding a checkbox that implies it may be skipped.

`ask the user explicitly`:

- Question: 「push 前に `/impl-review`（実装者とは別モデルの独立・敵対レビュー）を実行しますか？」
- Options:
  - 「`/impl-review` を実行する（submit-pr はキャンセル）」 — cancel-and-guide, see below.
  - 「実行済み / 不要（このまま進める）」 — continue to Step 2.
  - 「キャンセル」 — abort.

**On the review choice, cancel submit-pr and guide the user to review — do NOT chain `/impl-review` inline and do NOT try to resume this run.** Print:

> submit-pr をキャンセルします。`/impl-review` を実行し、指摘を修正してから `/commit` で確定し、改めて `/submit-pr` を実行してください。（clean tree でないと push できないため、レビュー修正の commit を先に済ませる必要があります。次回はこの Step 1 で「実行済み」を選べばそのまま進みます。）

Why a clean cancel rather than a pause-and-resume: a local review commonly produces fixes, which must be committed *before* submit-pr can run at all (the clean-tree precondition in Step 0, and the push in Step 6). Since the working tree will change anyway, there is nothing to "resume" — the next `/submit-pr` is a fresh, cheap run that flows straight through once the fixes are committed. Guiding (not inline-chaining) keeps submit-pr free of a review + fix + commit loop it should not own.

**Depth by change type** — scale the recommendation to what the diff touches (this same scaling also drives the post-PR review at Step 9):

- **Behavior-affecting code** (`internal/**`, `pkg/**` `.go`, SQL, OpenAPI) → recommend the review by default.
- **Docs / tooling-dominant changes** (`docs/**`, `*.md`, `.codex/**`, `AGENTS.md`, CI config — no production behavior change) → note the lower ROI so the user can decline quickly; still ask.

Judge the dominant nature of the diff (changed paths / commit prefixes) for the default recommendation, but the user's choice always wins.

## Step 2. Detect Existing PR and Base Branch

```sh
gh pr view --json number,state,baseRefName,headRefName,url,title,body 2>/dev/null
make -s base-branch
```

Branch on the result:

- **PR exists and state is `OPEN`** → "update" path. Base branch is fixed (`baseRefName` from the result): the PR's own base is what it is already merging into, and nothing may re-resolve it.
- **PR exists but state is `MERGED` / `CLOSED`** → ask the user via `ask the user explicitly`:
  - Question: 「このブランチには `<state>` 状態の PR #N があります。新規 PR を作成しますか？」
  - Options: 「新規 PR を作成する」 / 「キャンセル」
- **No PR exists** → "create" path. Base branch is the branch resolved by `make base-branch`: the latest release line read from `origin`'s live state. Do not use `gh repo view --json defaultBranchRef`; the GitHub default branch lags behind the active release line, and a PR opened against it targets a generation-old base. If `make base-branch` fails, stop and report the failure rather than guessing: a PR opened against the wrong branch cannot be corrected by editing it afterwards.

For the "create" path, always confirm the resolved base via `ask the user explicitly`; a backport or deliberate hotfix target is outside what the resolver can determine:

- Question: 「ベースブランチをこれで作成しますか？」
- Options: 「`<resolved-base>` を使う」 / 「別のブランチを指定する」

Special early-exit cases:

- "update" path with 0 unpushed commits → skip the push. If the invocation covers only an issue link,
  proceed with the link and its approval. Otherwise print the existing PR URL and report that the branch is current.
- "create" path with 0 unpushed commits but the remote branch exists → continue to Step 3 (we will create a PR for whatever is already on the remote).

## Step 3. Gather Context and Read Template

Collect the inputs needed to compose title and body. `<base>` is the base branch decided in Step 2.

```sh
git log <base>..HEAD --pretty=format:'%h %s'                # commit titles
git log <base>..HEAD --pretty=format:'%h%n%s%n%b%n---'      # commit titles + bodies
git diff <base>...HEAD --shortstat                          # diff summary
git diff <base>...HEAD --name-only                          # changed files
```

Read `.github/pull_request_template.md` and identify sections by `#` / `##` headers. The current template defines:

- `# 概要`
- `## 変更内容`
- `## 動作確認方法`

Strip the HTML comment placeholders. If the template is absent, fall back to the same three-section structure inline.

## Step 4. Compose Title and Body

### Title

- Derive from the most significant change. Single-commit PR → use that commit's title (strip the leading `<Prefix>:` only if redundant). Multi-commit PR → summarize the overall intent in Japanese.
- ≤ 70 characters.
- For a confirmed originating issue in this repository, include its number in the title naturally.
- For the "update" path: keep the existing PR title unchanged unless the user explicitly asks to change it.

### Body

Fill each template section in Japanese:

- **概要**: 1–3 sentences summarizing the PR's intent. Use commit messages as the primary source.
- **変更内容**: Bullet list grouped by area (API / DB / 内部ロジック / テスト / ドキュメント など). Reference changed files and commit titles. Group meaningfully — do not paste a raw file list.
- **動作確認方法**: Concrete verification steps. Adapt to what actually changed: `make serve` + curl for API changes, `make db-local-migrate-up` for migrations, `make go-test` for logic, etc.

### Resolve the originating issues

Read each originating issue using its exact URL. A number in the branch name can suggest a candidate
for lookup. Determine completion from the issue's acceptance conditions and the evidence for the PR
head. Accept the issue URL, conditions, and evidence from `impl-issue` when it delegates this step.

To propose a link for a complete issue, compare the actual PR base with the repository's
current default branch (`gh repo view --json defaultBranchRef --jq .defaultBranchRef.name`). The
default branch is used here to determine the link and closure behavior. For a same-repository PR
targeting that branch, propose `Closes #N` in the PR description and disclose automatic issue closure
on merge. When the base differs, use the manual **Development** link instead and treat the issue
state separately after merge. Follow the per-case cross-repository approval rule in `AGENTS.md`.

For incomplete or unverified acceptance conditions, use a plain reference as appropriate and keep
the link pending. If CI or runtime checks are pending, creation can proceed with the plain reference
and the approved conditional link can be applied after verification.

## Step 5. Confirm with the User

If this path pushes commits, keep the pre-push review decision from Step 1.

Display the resolved title, base branch, push command if applicable, and full body. Include each
exact issue URL, its completion status, the proposed link and any automatic closure on merge. If
linking depends on pending acceptance checks, state that condition in the approval. Obtain explicit
approval for the link and its closure effect. A push approval covers the push alone. For a link-only
update, show the exact PR and issue URLs and the planned body edit or Development action.

### Create path

`ask the user explicitly`:

- Question: 「以下の内容で PR を作成しますか？」
- Options:
  - 「この内容で作成する」
  - 「draft で作成する」
  - 「title / body を修正したい」
  - 「キャンセル」

If the user chooses "修正したい", collect free-text feedback, regenerate the relevant section, and re-confirm.

### Update path

For a link-only update, confirm the link and any body change, then skip Step 6.

Display the unpushed commit list and diff summary. Then ask with the wording required by `AGENTS.md`:

- Question: 「変更はローカルにコミット済みです。これらの変更をプルリクエストにプッシュしますか？」
- Options: 「push する」 / 「キャンセル」

## Step 6. Push

```sh
# First push (no upstream)
git push -u origin <branch>

# Subsequent push
git push
```

A branch cut from `origin/release/*` (the merged-PR recovery flow in `commit`) has its upstream pointing at that **protected** base, so a bare `git push` would target the protected branch. Always do the first push with the explicit refspec `git push -u origin <branch>` to repoint the upstream at the feature branch; only after that is a bare `git push` safe.

Never use `--force` or `--force-with-lease` unless the user has explicitly requested it.

### Resume after a failed push

Before pushing, record the local branch and HEAD, the approved destination, and that the worktree
is clean. Read and record the destination's current branch SHA or confirmed absence. For the usual
single push destination on `origin`, run this against the exact feature ref:

```sh
git ls-remote --exit-code --branches origin "refs/heads/<branch>"
```

Use the approved push destination for the read if it differs from the fetch remote. Exit 2 from a
successful remote connection with this exact ref means the branch is absent. Treat other read errors
as an unknown result.

If push fails, record the exit status and relevant error, with sensitive values redacted. Check the
local branch, HEAD, and worktree again, then re-read the same remote ref before deciding where to
resume:

- If the remote contains the intended HEAD and the local state is unchanged, recheck whether a PR
  already exists and continue at Step 7 when required checks from the push were satisfied or
  deferred to CI. Resolve any reported hook failure through the hook's existing procedure.
- If the remote is still absent or still at its pre-push SHA, and the local state and authorized
  destination are unchanged, retry the same ordinary push once after resolving a transient
  transport error. Keep the first push's explicit refspec if the upstream was never set. After
  another failure, re-read the remote before reporting where work can resume.
- If the remote moved to another SHA, the local state changed, the destination is uncertain, or a
  permission or check failure needs intervention, report the observed state and use the existing
  procedure for that cause. Preserve the local commit. Do not repeat completed work or overwrite
  remote changes.

Report what failed, what was observed locally and remotely, and whether the push was retried or
the PR step resumed.

### Let the Pre-push Hook Size Itself — Do Not Pre-empt It

`pre-push` scans the working tree and the commits being pushed for secrets. It also runs the action-pin
and egress checks when the push touches their inputs. Go lint and tests run in CI.

Do **not** run `make go-lint` or `make go-test` manually before pushing "to make sure." With several worktrees open, that needlessly saturates the host for minutes to rediscover what CI runs identically, and the saturation itself can make unrelated gates fail. In the `ci-first` band, pushing is the verification step.

Keep pre-push hooks enabled. Diagnose and fix a hook failure before retrying, using `repo-ops` section 10. When the resolved band deferred gates to CI, state that in the Japanese report in Step 8 and treat the PR as unverified until its checks land; never describe local verification as passed when it did not run.

## Step 7. Create or Update the PR

Stamp the phase as soon as the PR exists. GitHub records a creation time too, but the two answer
different questions and the join to it holds only about two thirds of the time:

```sh
.agents/closed-loop/marks.sh prOpenedAt 2>/dev/null || true
```

### Create the PR

```sh
gh pr create \
  --base "<base-branch>" \
  --title "<title>" \
  --body "$(cat <<'EOF'
<body>
EOF
)" [--draft]
```

### Update the PR

Step 6's push already updated the PR's diff. Do NOT touch the PR's title or body by default.

Only if the user explicitly approved the text change, including a closing keyword in the link
approval, run:

```sh
gh pr edit <number> [--title "<new-title>"] [--body "$(cat <<'EOF'
<new-body>
EOF
)"]
```

### Verify the Development link

For each complete issue with an approved link, check the existing link first:

```sh
gh pr view <pr> --json closingIssuesReferences --jq '.closingIssuesReferences[].url'
```

If the exact issue URL is absent, apply the approved closing keyword on a default-base PR, or use
the GitHub **Development** sidebar for an approved manual link. Verify the URL again. A plain body
reference serves as context only. When a link or its verification is unavailable, report both the
PR and issue URLs and leave the link pending. Re-enter this step when the acceptance checks are
complete and before merging. Recheck the PR head, base, and repository default branch before
applying a deferred link. If the scope or automatic closure effect changed, ask for updated approval.

## Step 8. Report

Print the PR URL, the verified or pending Development links, and a brief summary in Japanese.
Run `make -s load-status`. Always wait for CI after creating or updating the PR, using
[Check CI before waiting](#check-ci-before-waiting). If CI supplies the last acceptance evidence,
return to [Verify the Development link](#verify-the-development-link) before reporting. Include
the CI result or the reason it remains unverified. Report failed checks and keep the link pending.

### Check CI before waiting

Read the open PR directly before starting a CI watch:

```sh
gh pr view <pr> --json state,headRefOid,baseRefName,baseRefOid,mergeable,mergeStateStatus,statusCheckRollup
```

Record the PR head SHA and base branch with the result. Resolve the live base tip with
`git ls-remote origin "refs/heads/<base-branch>"` in this repository, since the PR's
`baseRefOid` can lag behind it. Apply these checks in order:

- If the PR is no longer open, report its state. If the read fails or mergeability is `UNKNOWN`, re-read after a short delay. Report a persistent read error or unknown result as unverified.
- If `mergeable` is `CONFLICTING` or `mergeStateStatus` is `DIRTY`, report the conflict and the observed checks. Use the PR's actual base and the existing base-sync and `resolve-merge` procedure when authorized. Recheck the head, base, and CI once the resolution is pushed.
- If no checks are reported, or an expected check is absent, inspect workflow triggers and runs for the current head (`gh run list --commit <head-sha>`) after allowing for scheduling. Report which checks have not appeared or why none are expected. An empty result does not satisfy an expected check.
- When expected checks are queued or running, watch them with `gh pr checks <pr> --watch`. If no check changes state for 20 minutes, or the watch returns, re-read the PR, its mergeability first, before relying on the result. A changed head or base requires a fresh check.
- If a check fails on the initial read or during the watch, follow [Resume after a transient CI failure](#resume-after-a-transient-ci-failure) when eligible. Report failures, and use only the completed results for the verified head and base as acceptance evidence.
- When the checks have finished, read what the tools reported without failing a check: the bot comments on the PR, the unresolved review threads, and the open code scanning alerts (`repos/<owner>/<repo>/code-scanning/alerts?ref=refs/pull/<pr>/merge&state=open`). Fix each finding that this change introduced. Such a finding may stay only when it is a false positive or a note, with the reason in the PR. Until each is fixed or explained, do not describe the PR as verified. Push a fix only within the approval this run already has, then start again from the top of this list.

For the create path:

```text
PR を作成しました: <url>
ベース: <base-branch>
タイトル: <title>
コミット数: N
CI 委譲: <なし / ci-first。gh pr checks の最終結果>
Issue 紐付け: <Issue URL、確認済みまたは保留の理由>
```

For the update path:

```text
PR を更新しました: <url>
追加コミット数: N
CI 委譲: <なし / ci-first。gh pr checks の最終結果>
Issue 紐付け: <Issue URL、確認済みまたは保留の理由>
```

### Resume after a transient CI failure

1. Open the run linked by the current PR check. Match the run's head SHA to the PR head, or verify the tested merge commit against the current head and base. If a run's PR association is present, confirm it also matches. For checks that test a merged tree, verify that the tested base is still current before retrying. Record the head, base branch and live base tip, run ID, attempt, and minimal evidence from the failed step. If the PR or base moved, verify the new checks. If this failure already has a later attempt, follow that attempt.
2. Start a retry only for attempt 1, with a verified head and base, when the log isolates a transient external failure before the relevant check produced a verdict, such as a registry returning HTTP 502 during setup. Verify that every failed job included in the retry has that explanation and that rerunning it and its dependent jobs is safe. Test or lint findings, unclear causes, and workflows that could repeat a deployment or publication stay on the normal failure path.
3. Use `gh run rerun <run-id> --failed --repo <owner/repo>` with existing authorization. This retains the original run's commit and ref and includes dependent jobs. If the request returns an ambiguous error, re-read the run's attempt and status after allowing for scheduling. Follow a new attempt when one appears. If submission remains uncertain, report it as unverified and keep the retry pending.
4. Follow the new attempt to completion and re-read the PR checks for the same head and base. Record the original failure and retry result. A repeated failure or unverified result stays pending for diagnosis. See [GitHub's rerun behavior](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs).

## Step 9. Post-PR Review (confirm)

After the PR URL is reported, **always ask the user whether to run a PR-based review** — do not skip this, and do not auto-run a review. These are the reviews that need the PR to exist (pre-push `/impl-review` was already offered at Step 1). Use `ask the user explicitly`:

- Question: 「PR を作成/更新しました。コードレビューを実行しますか？」
- Options (offer the ones that apply):
  - 「`/code-review <PR#>` を実行」 — PR-based review (can post inline comments with `--comment`)
  - 「ultrareview を案内」 — cloud multi-agent review; **user-triggered and billed**, so the skill cannot launch it — only surface the command for the user to run
  - 「`/impl-review` を実行」 — offer this only if the user skipped the pre-push gate at Step 1 and now wants the local different-model adversarial pass (auth / IDOR / DI / SQL / shared-schema gaps that mocked tests miss)
  - 「レビューしない」

Scale the default recommendation to what changed, using the **Depth by change type** guidance in Step 1 (behavior-affecting code → recommend by default; docs / tooling-dominant → note the lower ROI). The user's choice always wins.

## Constraints

- ❌ Push to protected branches (`production` / `develop` / `staging` / `release/*`)
- ❌ `git push --force` / `--force-with-lease` (only with explicit user instruction)
- ❌ Auto-update an existing PR's title or body (only on explicit user request)
- ❌ Push while the working tree has uncommitted changes
- ❌ Create a PR without user confirmation
- ❌ Push to an existing PR branch without re-confirming with the exact wording required by `AGENTS.md`
- ✅ Use `.github/pull_request_template.md` as the body skeleton
- ✅ Japanese title and body
- ✅ HEREDOC for the body when calling `gh pr create` / `gh pr edit`
- ✅ Verify the originating issue by its exact URL before linking it

## Checklist

Before reporting completion, confirm:

- [ ] Current branch is not a protected branch
- [ ] For a push, completed the pre-push review decision in Step 1 and confirmed that the working tree was clean
- [ ] `sh .codex/scripts/gh-read.sh auth-status` passed
- [ ] PR template was read and reflected in the body
- [ ] Title and body are Japanese
- [ ] Title ≤ 70 characters
- [ ] Obtained the applicable approval for the push or link-only update in Step 5
- [ ] Verified each approved link by its exact issue URL, or reported it as pending with both URLs
- [ ] PR URL was reported to the user
- [ ] (必須) PR 作成/更新後に PR ベースのレビュー実行可否を確認した（深さは変更種別でスケール）
- [ ] No `--force` was used
