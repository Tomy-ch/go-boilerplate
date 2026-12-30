---
name: submit-pr
description: >-
  Push the current feature branch to `origin` and create or update its GitHub pull request, filling the body from `.github/pull_request_template.md` in Japanese and asking before any push. Its first action is to offer a pre-push `/impl-review`; choosing to review cancels submit-pr, since the fixes it produces must be committed first. Use it whenever the branch is ready to go up — 「PR 作って」「プルリクにして」. Do NOT use it to commit the working tree first (`commit`) or to merge the PR.
---

# Submit PR

This skill pushes the current branch to `origin` and ensures a GitHub pull request exists for it. It handles two cases automatically:

- **Create**: no PR exists for the current branch → push (with `-u` if no upstream) and open a new PR.
- **Update**: an open PR already exists → confirm with the user, then push (the PR's diff auto-updates).

The PR body is filled from `.github/pull_request_template.md`. The skill never auto-pushes, never overwrites an existing PR's title/body, and never force-pushes.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

## Preconditions

- `gh` CLI is installed and authenticated (`gh auth status` succeeds).
- Current branch is not a protected branch (`production` / `develop` / `staging` / `release/*`).
- Working tree is clean. If there are uncommitted changes, the skill aborts and suggests running `/commit` first.

## Step 0. Pre-flight Checks

Run in parallel:

```sh
git rev-parse --abbrev-ref HEAD                          # current branch
git status --porcelain                                   # working-tree state
git rev-parse --verify '@{u}' 2>/dev/null                # upstream existence
git log '@{u}'..HEAD --oneline 2>/dev/null               # unpushed commits (if upstream)
gh auth status
```

Bail out if any of the following:

- Branch matches `^(production|develop|staging|release/.+)$` → tell the user to switch to a feature branch.
- `git status --porcelain` is non-empty → tell the user to run `/commit` (or stash) first.
- `gh auth status` fails → tell the user to run `gh auth login`.

The four valid working states going into Step 2:

| Upstream | Unpushed commits | Meaning |
| --- | --- | --- |
| none | n/a | First push case |
| set | > 0 | Subsequent push case |
| set | 0 | Nothing to push; PR may still need to be created |
| set | 0 + PR open | Link-only update when requested (Step 2) |

### Step 1. Pre-push Local Review Gate (confirm)

For an existing PR with no unpushed commits and a link-only request, skip this gate and go to Step 2: there is no commit to review. The PR's metadata can still change on GitHub, so the approval and link verification in Steps 5 and 7 still apply.

Immediately after the pre-flight bail-outs pass — **before composing anything or pushing** — ask which pre-push reviews to run. Review before the change leaves the machine is the point: it inspects the local diff on a different model than the implementer and catches gaps (auth / IDOR, DI / SQL, shared-schema propagation) that mocked tests miss.

**Name both explicitly.** The Review Phase Protocol in `AGENTS.md` gives one subject to each skill — `/impl-review` the change, `/test-review` the tests — and neither offers to run the other. So this question is the only place both are visible at once, and listing just one would silently drop the other from every flow that goes through here. Do NOT auto-run either of them.

**`/settle-comments` is deliberately not on this list.** It is not a review whose return gets estimated; it runs unconditionally as the last step of implementing. Offering it here would read as though there is a path that skips it. If it has not run, the change is unfinished rather than unreviewed — say so and send the user back to it instead of adding a checkbox.

Per the same protocol, **estimate each one's return before asking** — which layers the change touched, whether the tests moved at all, what an earlier skill in this session already covered — and say which you expect to pay off and which you expect to return nothing. Handing over unpriced checkboxes is the failure this protocol names.

`AskUserQuestion`:

- Question: 「push 前にどのレビューを実行しますか？（それぞれの見込みを添えて提示すること）」
- Options (multi-select; each carries this run's estimate and its reason):
  - 「`/impl-review`（変更そのもの — 実装者とは別モデルの独立・敵対レビュー）」
  - 「`/test-review`（テスト — 分岐 × 意味の網羅とシンボル網羅）」
  - 「実行済み / 不要（このまま進める）」 — continue to Step 2.
  - 「キャンセル」 — abort.

Selecting any review cancels submit-pr and guides the user to run them, in the order listed.

**On any review choice, cancel submit-pr and guide the user to review — do NOT chain a review skill inline and do NOT try to resume this run.** Print:

> submit-pr をキャンセルします。選択したレビュー（<選ばれたスキル名を列挙>）を実行し、指摘を修正してから `/commit` で確定し、改めて `/submit-pr` を実行してください。（clean tree でないと push できないため、レビュー修正の commit を先に済ませる必要があります。次回はこの Step 1 で「実行済み」を選べばそのまま進みます。）

Why a clean cancel rather than a pause-and-resume: a local review commonly produces fixes, which must be committed *before* submit-pr can run at all (the clean-tree precondition in Step 0, and the push in Step 6). Since the working tree will change anyway, there is nothing to "resume" — the next `/submit-pr` is a fresh, cheap run that flows straight through once the fixes are committed. Guiding (not inline-chaining) keeps submit-pr free of a review + fix + commit loop it should not own.

**Depth by change type** — scale the recommendation to what the diff touches (this same scaling also drives the post-PR review at Step 9):

- **Behavior-affecting code** (`internal/**`, `pkg/**` `.go`, SQL, OpenAPI) → recommend the review by default.
- **Docs / tooling-dominant changes** (`docs/**`, `*.md`, `.claude/**`, `AGENTS.md`, CI config — no production behavior change) → note the lower ROI so the user can decline quickly; still ask.

Judge the dominant nature of the diff (changed paths / commit prefixes) for the default recommendation, but the user's choice always wins.

## Step 2. Detect Existing PR and Base Branch

```sh
gh pr view --json number,state,baseRefName,headRefName,url,title,body 2>/dev/null
make -s base-branch
```

Branch on the result:

- **PR exists and state is `OPEN`** → "update" path. Base branch is fixed (`baseRefName` from the result). The PR's own base is what the pull request is already merging into; nothing may re-resolve it.
- **PR exists but state is `MERGED` / `CLOSED`** → ask the user via `AskUserQuestion`:
  - Question: 「このブランチには `<state>` 状態の PR #N があります。新規 PR を作成しますか？」
  - Options: 「新規 PR を作成する」 / 「キャンセル」
- **No PR exists** → "create" path. The base is the branch `make base-branch` resolves: the latest release line, read from `origin`'s live state. Do not use `gh repo view --json defaultBranchRef` — the GitHub default branch lags behind the active release line, and a PR opened against it targets a generation-old base.

If `make base-branch` fails, stop and report it rather than guessing a base; opening a pull request against the wrong branch is not something the user can undo by editing the PR.

For the "create" path, confirm the resolved base via `AskUserQuestion` — a backport or a deliberate hotfix target is the case the resolver cannot know about:

- Question: 「ベースブランチをこれで作成しますか？」
- Options: 「`<resolved-base>` を使う」 / 「別のブランチを指定する」

Special early-exit cases:

- "update" path with 0 unpushed commits → skip the push (Step 6). If the invocation covers an issue link, continue to Step 4's [Resolve the originating issues](#resolve-the-originating-issues) and the link-only approval in Step 5. Otherwise print the existing PR URL, report that the branch is current, and stop.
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
- If a same-repository originating issue was confirmed in [Resolve the originating issues](#resolve-the-originating-issues), include `#N` in the title naturally; an issue in another repository never puts its number in the title. A number in the branch name (`feature/1234-...`) is only a candidate to look up, never the confirmation.
- For the "update" path: keep the existing PR title unchanged unless the user explicitly asks to change it.

### Body

Fill each template section in Japanese:

- **概要**: 1–3 sentences summarizing the PR's intent. Use commit messages as the primary source.
- **変更内容**: Bullet list grouped by area (API / DB / 内部ロジック / テスト / ドキュメント など). Reference changed files and commit titles. Group meaningfully — do not paste a raw file list.
- **動作確認方法**: Concrete verification steps. Adapt to what actually changed: `make serve` + curl for API changes, `make db-local-migrate-up` for migrations, `make go-test` for logic, etc.

### Resolve the originating issues

Read each originating issue by its exact URL. A number in the branch name only suggests a candidate to look up; it never decides which issue the PR resolves, and it never adds a closing keyword on its own. Determine completion from the issue's acceptance conditions and the evidence for the current PR head. When `impl-issue` delegates this step, accept the issue URL, acceptance conditions and evidence it hands over instead of re-deriving them.

To propose a link for a complete issue, compare the actual PR base (Step 2) with the repository's current default branch:

```sh
gh repo view --json defaultBranchRef --jq .defaultBranchRef.name
```

The default branch is read here only to decide the link method and its closing behavior — never to choose the base, which Step 2 owns.

- **Same-repository issue, PR base equals the default branch** → propose `Closes #N` in the body as a proposal for the user to approve, and disclose that merging will close the issue automatically.
- **Base differs from the default branch** → a closing keyword would not fire, so propose the manual GitHub **Development** sidebar link instead, and treat the issue's state as a separate decision after merge.
- **Issue in another repository** → follow the per-case cross-repository rule in `AGENTS.md` (`redirect.github.com` by default, a plain link only on a fresh human decision each time).

For acceptance conditions that are incomplete or unverified, use a plain reference (e.g. `#N` / `関連: #N`) as appropriate and keep the link pending. If CI or runtime checks are still pending, the PR can be created or updated with the plain reference, and the approved link becomes a conditional action applied in Step 7 once the checks pass.

## Step 5. Confirm with the User

If this path pushes commits, the pre-push review decision was already made at **Step 1** (Phase 0) — carry it over and do not re-ask it here. A link-only update skipped that gate and has no review decision to carry.

Display the resolved title, base branch, push command (if a push applies), and full body. For each originating issue include its exact URL, its completion status, the proposed link and method, and any automatic closure on merge. If the link depends on pending acceptance checks, state that condition so the approval covers it. Approving the body is approving the link exactly as shown; a closing keyword is never added without it.

### Link-only path

For an existing PR with no unpushed commits where only an issue link was requested, show the exact PR URL, each exact issue URL, and the planned body edit or Development action. Then `AskUserQuestion`:

- Question: 「以下の Issue 紐付けを PR に適用しますか？」
- Options: 「適用する」 / 「キャンセル」

On approval, skip Step 6 and go to Step 7 (Update the PR → Verify the Development link).

### Create path

`AskUserQuestion`:

- Question: 「以下の内容で PR を作成しますか？」
- Options:
  - 「この内容で作成する」
  - 「draft で作成する」
  - 「title / body を修正したい」
  - 「キャンセル」

If the user chooses "修正したい", collect free-text feedback, regenerate the relevant section, and re-confirm.

### Update path

If the update also changes the body (for example to add an approved closing keyword), show that edit and its link effect alongside the push; the push approval below does not by itself approve a body change.

Display the unpushed commit list and diff summary. Then ask with the wording required by `CLAUDE.md`:

- Question: 「変更はローカルにコミット済みです。これらの変更をプルリクエストにプッシュしますか？」
- Options: 「push する」 / 「キャンセル」

When a body edit was shown, ask for it separately after the push answer:

- Question: 「あわせて、以下の本文変更と Issue 紐付けを適用しますか？」
- Options: 「適用する」 / 「適用しない（紐付けは保留）」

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

Before pushing, record the local branch and HEAD, the destination approved in Step 5, and that the
worktree is clean. Read and record the destination's current branch SHA or confirmed absence. For
the usual single push destination on `origin`, run this against the exact feature ref:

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
  deferred to CI. Resolve any reported hook failure through the hook's existing procedure (see
  [the pre-push hook section](#the-pre-push-hook-checks-only-what-cannot-be-undone)).
- If the remote is still absent or still at its pre-push SHA, and the local state and authorized
  destination are unchanged, retry the same ordinary push approved in Step 5 once after resolving a
  transient transport error. Keep the first push's explicit refspec if the upstream was never set.
  After another failure, re-read the remote before reporting where work can resume.
- If the remote moved to another SHA, the local state changed, the destination is uncertain, or a
  permission or check failure needs intervention, report the observed state and use the existing
  procedure for that cause. Preserve the local commit. Do not repeat completed work or overwrite
  remote changes.

Report to the user in Japanese what failed, what was observed locally and remotely, and whether the
push was retried or the PR step resumed.

### The pre-push hook checks only what cannot be undone

`pre-push` runs the secret scan, and the action-pin and egress checks when the push touches workflows. Lint, tests and every other check run in CI (`repo-ops` §10).

Do **not** run `make go-lint` / `make go-test` by hand before pushing to "make sure" — with several windows open that is minutes of saturated host to rediscover what CI runs identically. Never push with `--no-verify`: a red hook means something would become irreversible, so fix it first.

Treat the PR as unverified until its checks land — do not describe it as passing local verification it never ran.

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

Step 6's push (when there was one) already updated the PR's diff. Do NOT touch the PR's title or body by default.

Only if the user explicitly approved the text change in Step 5 — including a closing keyword approved as part of a link — run:

```sh
gh pr edit <number> [--title "<new-title>"] [--body "$(cat <<'EOF'
<new-body>
EOF
)"]
```

### Verify the Development link

Runs on both the create and update paths, for each complete issue with an approved link. Check the existing link first:

```sh
gh pr view <pr> --json closingIssuesReferences --jq '.closingIssuesReferences[].url'
```

If the exact issue URL is absent, apply the approved method: the closing keyword through `gh pr edit` on a default-base PR, or — for an approved manual link — ask the user to set it through the approved GitHub **Development** sidebar, then run the same command again to verify. This workflow adds no API write route or permission for the link. If the sidebar operation is unavailable, report both URLs and leave the link pending. A plain body reference is context only and never counts as the link. When the link cannot be applied or verified, report both the PR URL and the issue URL and leave the link pending.

For a link deferred on pending checks, re-enter this step once the final acceptance checks pass — before reporting and before any merge. Recheck the PR head, base and the repository's default branch before applying it; if the scope or the automatic-closure effect has changed since approval, ask for renewed approval rather than applying the old one.

## Step 8. Report

Print the PR URL, each verified or pending Development link (with the issue URL), and a brief summary in Japanese. Wait for CI, using [Check CI before waiting](#check-ci-before-waiting): lint and tests run nowhere else. If CI supplies the last acceptance evidence, return to [Verify the Development link](#verify-the-development-link) before reporting. Include the CI result or the reason it remains unverified. If checks fail, report the failure, keep the link pending, and do not describe the PR as verified.

### Check CI before waiting

Read the open PR directly before starting a CI watch:

```sh
gh pr view <pr> --json state,headRefOid,baseRefName,baseRefOid,mergeable,mergeStateStatus,statusCheckRollup
```

Record the PR head SHA and base branch with the result. Resolve the live base tip with `git ls-remote origin "refs/heads/<base-branch>"` in this repository, since the PR's `baseRefOid` can lag behind it. Apply these checks in order:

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
CI: <gh pr checks の最終結果 / 未確認（理由）>
Issue 紐付け: <issue URL — 確認済み（Closes / Development） / 保留（理由）>
```

For the update path (a link-only update reports 追加コミット数: 0):

```text
PR を更新しました: <url>
追加コミット数: N
CI: <gh pr checks の最終結果 / 未確認（理由）>
Issue 紐付け: <issue URL — 確認済み（Closes / Development） / 保留（理由）>
```

### Resume after a transient CI failure

1. Open the run linked by the current PR check. Match the run's head SHA to the PR head, or verify the tested merge commit against the current head and base. If a run's PR association is present, confirm it also matches. For checks that test a merged tree, verify that the tested base is still current before retrying. Record the head, base branch and live base tip, run ID, attempt, and minimal evidence from the failed step. If the PR or base moved, verify the new checks. If this failure already has a later attempt, follow that attempt.
2. Start a retry only for attempt 1, with a verified head and base, when the log isolates a transient external failure before the relevant check produced a verdict, such as a registry returning HTTP 502 during setup. Verify that every failed job included in the retry has that explanation and that rerunning it and its dependent jobs is safe. Test or lint findings, unclear causes, and workflows that could repeat a deployment or publication stay on the normal failure path.
3. Use `gh run rerun <run-id> --failed --repo <owner/repo>` with existing authorization. This retains the original run's commit and ref and includes dependent jobs. If the request returns an ambiguous error, re-read the run's attempt and status after allowing for scheduling. Follow a new attempt when one appears. If submission remains uncertain, report it as unverified and keep the retry pending.
4. Follow the new attempt to completion and re-read the PR checks for the same head and base. Record the original failure and retry result. A repeated failure or unverified result stays pending for diagnosis, and the Development link stays pending with it. See [GitHub's rerun behavior](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs).

## Step 9. Post-PR Review (confirm)

After the PR URL is reported, **always ask the user whether to run a PR-based review** — do not skip this, and do not auto-run a review. These are the reviews that need the PR to exist (pre-push `/impl-review` was already offered at Step 1). Use `AskUserQuestion`:

- Question: 「PR を作成/更新しました。コードレビューを実行しますか？」
- Options (offer the ones that apply):
  - 「`/code-review <PR#>` を実行」 — PR-based review (can post inline comments with `--comment`)
  - 「ultrareview を案内」 — cloud multi-agent review; **user-triggered and billed**, so the skill cannot launch it — only surface the command for the user to run
  - 「`/impl-review` / `/test-review` を実行」 — offer these only if the user skipped the pre-push gate at Step 1; list both the way Step 1 does, each with its estimate, since they are peers and neither will surface the other
  - 「レビューしない」

Scale the default recommendation to what changed, using the **Depth by change type** guidance in Step 1 (behavior-affecting code → recommend by default; docs / tooling-dominant → note the lower ROI). The user's choice always wins.

## Constraints

- ❌ Push to protected branches (`production` / `develop` / `staging` / `release/*`)
- ❌ `git push --force` / `--force-with-lease` (only with explicit user instruction)
- ❌ Auto-update an existing PR's title or body (only on explicit user approval, including an approved link)
- ❌ Add a closing keyword from the branch name alone, or without the user's approval of the link and its closing effect
- ❌ Push while the working tree has uncommitted changes
- ❌ Create a PR without user confirmation
- ❌ Push to an existing PR branch without re-confirming with the exact wording required by `CLAUDE.md`
- ✅ Use `.github/pull_request_template.md` as the body skeleton
- ✅ Japanese title and body
- ✅ HEREDOC for the body when calling `gh pr create` / `gh pr edit`
- ✅ Treat a branch-name issue number as a candidate; confirm the issue by its exact URL and acceptance conditions before surfacing it in the body, and put its number in the title only for a confirmed same-repository issue

## Checklist

Before reporting completion, confirm:

- [ ] Current branch is not a protected branch
- [ ] (push する場合・必須) Phase 0 (Step 1) で push 前 `/impl-review` の実行可否を確認した（レビューを選んだら submit-pr はキャンセルし、review→fix→commit→再実行へ案内）
- [ ] (push する場合) Working tree was clean before the push
- [ ] `gh auth status` passed
- [ ] PR template was read and reflected in the body
- [ ] Title and body are Japanese
- [ ] Title ≤ 70 characters
- [ ] (push する場合) User confirmation was obtained before the push (mandatory for update path per `CLAUDE.md`)
- [ ] Approval was obtained in Step 5 for the push, the PR creation, or the link-only update that applied
- [ ] PR URL was reported to the user
- [ ] Each approved issue link was verified with `closingIssuesReferences`, or reported as pending with both PR and issue URLs
- [ ] (必須) PR 作成/更新後に PR ベースのレビュー実行可否を確認した（深さは変更種別でスケール）
- [ ] No `--force` was used
