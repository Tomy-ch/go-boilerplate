---
name: impl-review
description: >-
  Local adversarial code review of the current change, with difficulty-based independent finders and separate finding verifiers, plus a runtime (curl + o11y) stage that mocked tests cannot cover. Lenses: correctness, security, architecture, runtime-gap, DDD modeling, and type design. Scope (changed files / branch-vs-base diff / specific paths) is confirmed at the start; source remains read-only, and surviving findings are posted to the branch's PR as inline review comments (`--no-comment` to skip). Use before commit / PR or when asked to review the implementation. Test quality belongs to the separately invoked `test-review`. Do not use it for source comments, which `settle-comments` owns as the unconditional final implementation step.
---

# Impl Review

Independent, adversarial code review, built on the finder → verifier pattern, plus a
runtime curl + o11y stage that mocked unit tests structurally cannot reach.

A Japanese reference translation of this skill lives at `SKILL.ja.md` in this directory (for human reference only; not loaded as a skill).

## When to Use

- Before committing / opening a PR, to get an independent review of the change.
- After a multi-layer change where mocked tests pass but DI / middleware / real-DB behavior is unverified.
- Whenever you want an adversarial pass focused on bugs, auth/IDOR, and layer violations.

Do NOT use this skill for:

- Style / formatting — `make go-fix` / `make go-lint`.
- Exhaustive layer-compliance auditing — `arch-check` (this skill's `architecture` lens flags only high-signal violations).
- Spec validation — `verify-spec`.
- Source comments — `settle-comments` owns that subject as the unconditional final implementation step.
- Applying fixes — this skill is read-only on source; it reports, the user fixes.

## Contract

| | |
| --- | --- |
| **Owns** | The change itself (`architecture` / `ddd-modeling` / `security` / `correctness` / `runtime-gap` / `type-design`) |
| **Does not** | Test viewpoint (`test-review`) / comment viewpoint (`settle-comments`) / invoke other skills |
| **Starts when** | A reviewable diff and its intent exist |
| **Stops when** | A tier 1 finding requires a human design decision |

## Core Idea — independent finder and verifier contexts

Read [model routing](../impl-issue/references/model-routing.md) before dispatch. Classify
review difficulty from the actual diff, independently of planning difficulty. Low and
normal finders may use the implementer's Sol family, but must have separate agent
contexts. High runs Astra-medium and Sol-medium finders for each applicable lens and
deduplicates their findings. Every finding is then checked in a separate Sol-medium
verifier context. Resolve current model identifiers and effort controls at dispatch;
record actual or unknown effort. Reviewer subagents are read-only.

## Precedence — findings are ranked, not just collected

Reviewers disagree, overlap, and report the same fact in two vocabularies. Without a ranking the
report is a flat list in which a test gap outranks a wrong aggregate boundary because its finder
called it "high". The tiers in the Step 2 table are that ranking:

| Tier | Lenses | What it decides |
| --- | --- | --- |
| 1 | `architecture`, `ddd-modeling` | what the code should *be* |
| 2 | `security`, `correctness` | whether what it is, works |
| 3 | `runtime-gap`, type design | whether it holds up in the real system and in its types |

**A change at a higher tier propagates downward; a lower tier does not, as a rule, act on a higher
one.** Rewriting an aggregate boundary invalidates the tests written against it. Four consequences follow, and
each of them is a rule, not a suggestion:

1. **Order the report by tier, then by severity within a tier** — never by severity alone.
2. **Mark a lower-tier finding 保留 while a higher-tier finding it depends on is unresolved.** Report
   it, say what it is waiting on, and do not present it as actionable. Re-check it after the
   higher-tier decision lands; it often disappears.
3. **When two tiers report the same fact, keep the higher tier's framing and fold the lower one in as
   corroboration** — one finding, not two. Two entries for one fact reads as two problems and
   double-counts the change's apparent risk.
4. **Agreement among lenses at the same tier raises confidence; agreement from a lower tier does
   not raise a higher finding's severity.** Two tier-2 lenses independently reaching the same defect
   is strong evidence — say so.

**The exception is criticality, and it is yours to notice, not to resolve.** A lower-tier finding
can be the more urgent one — an urgent security finding does not wait for an
architecture debate. When a lower-tier finding looks critical enough to outrank the tier above it,
**do not silently reorder: present both and ask the user.** The ranking exists so that ordinary
disagreements resolve without a human; a finding that breaks the ranking is exactly the case a human
should see.

## Step 0 — Confirm Scope

Call `ask the user explicitly` immediately. Default-detect scope by checking branch vs base; if there are unmerged commits, default to "changed files", otherwise "whole working tree / specific paths".

Resolve the base so the review covers the same diff the pull request shows: an existing PR's
`baseRefName` wins; with no PR, use `make base-branch` to resolve the latest release line (this
repository's base is always a `release/*` branch) from `origin`'s live state. Do not fall back to
`gh repo view --json defaultBranchRef`: the GitHub default branch can name an earlier release line,
silently widening the diff to a generation of changes nobody asked to review. Stop and report the
failure in Japanese if the base cannot be resolved.

```text
質問: どの範囲をレビューしますか？
選択肢:
  - 変更ファイルのみ（ベースブランチとの diff）  ← 未マージのコミットがある場合の既定
  - 作業ツリーの未コミット変更（git status の差分）
  - 特定のパス/ファイルを指定
  - キャンセル
```

### Review difficulty

Resolve the difficulty from the actual diff using the shared routing table. State the
signal and resulting finder/verifier profiles alongside the scope question. A caller
may pass the difficulty, signal, and resolved profiles; in that case do not ask again.
If the user specifies a different difficulty, record the override. Do not infer review
difficulty from finding severity after the review.

### Flags

- `--no-comment` — suppress the PR-posting step; produce the local report only. **Default is opt-out**: when an open PR exists for the current branch, surviving findings are posted as inline review comments unless this flag is given.

## Step 1 — Gather Context

Stamp the review boundary first — it is the one moment nothing else observes, and the loop reads
it to separate time spent reviewing from time spent implementing:

```sh
.agents/closed-loop/marks.sh reviewStartedAt 2>/dev/null || true
```

- Resolve the base ref and produce the review target: `git diff <base>...HEAD` (or `git diff` for uncommitted), plus the changed-file list (`git diff --name-only ...`).
- Detect which layers/areas are touched (`internal/controller/**`, `usecase`, `domain`, `infrastructure`, `pkg`, `openapi/**`, `database/**`).
- Note whether any **endpoint** is touched (controller handler or `openapi/**`) — this decides whether Step 4 runs.
- Note whether any **shared** OpenAPI component is edited (a `components/*` referenced by more than one operation) — this widens Step 4 to every consumer.

## Step 2 — Fan-out Finders (independent contexts)

Spawn all applicable finders in separate contexts. At high difficulty dispatch both
resolved finder profiles per lens. Respect the current concurrency limit by batching
calls where necessary; concurrency does not change the required finder count. Set the
actual model and effort through the delegation controls, and record them in the report.

- The four **code lenses** run `adversarial-reviewer` — one per lens, `agentType: "adversarial-reviewer"`, `label` like `find:security`.
- The **DDD modeling dimension** runs the dedicated `ddd-modeling-reviewer` — `agentType: "ddd-modeling-reviewer"`, `label: "find:ddd"` — when the diff touches `internal/domain/**` or `internal/usecase/**`. It asks whether the change models the domain well by this repository's own written interpretation (aggregate boundary vs transaction boundary, where a rule belongs, cross-aggregate reference discipline, ubiquitous language, Factory / Repository semantics). It is a **tier 1** lens: its findings decide what the code should be, so they are settled before the lower tiers act. Do NOT point it at Evans directly — that is `ddd-origin-auditor`'s subject, and its subject is the repo's documents rather than code.
- The **type-design dimension** runs the dedicated `type-design-reviewer` — `agentType: "type-design-reviewer"`, `label: "find:type-design"` — ONLY when the diff touches domain types (`internal/domain/**/*.go`). It scores each type on the four-axis rubric (Encapsulation / Invariant Expression / Invariant Usefulness / Invariant Enforcement); its findings are suggestion-level (not auto-fixed).

| Finder | Tier | Agent | Run when |
| --- | --- | --- | --- |
| `architecture` | 1 | adversarial-reviewer | always |
| `ddd-modeling` | 1 | **ddd-modeling-reviewer** | when the diff touches `internal/domain/**` or `internal/usecase/**` |
| `correctness` | 2 | adversarial-reviewer | always |
| `security` | 2 | adversarial-reviewer | always (especially when a handler / auth / DTO / `openapi/**` is touched) |
| `runtime-gap` | 3 | adversarial-reviewer | when a controller / DI / `openapi/**` / `database/**` is touched |
| type design | 3 | **type-design-reviewer** | when the diff touches domain types (`internal/domain/**/*.go`) |

Each `adversarial-reviewer` prompt MUST include: the lens name + its definition, the base ref + changed-file list + the diff, and pointers to `AGENTS.md` / the relevant `README.md` / OpenAPI spec / migrations.

## Step 3 — Adversarial Verify

Collect all findings and **dedup** by (file, line, claim) — including duplicates across
high-difficulty finder families. When two lenses report the same fact, apply Precedence
rule 4: keep the higher tier's framing, fold the lower one in as corroboration, and
carry ONE finding forward. For each surviving finding, spawn one `review-verifier`
subagent in a separate context with the resolved Sol-medium profile, handing it the
single finding + the base ref. Use `agentType: "review-verifier"`, `label` like
`verify:<file>`. The verifier re-derives the claim regardless of model overlap.

- Keep **CONFIRMED** and **PLAUSIBLE** findings. Drop **REFUTED** (but keep a count for the report).
- For a critical/high finding where a single verdict feels shaky, spawn 2–3 verifiers and go by majority — diversity beats one opinion on the findings that matter.

## Step 4 — Runtime Verification (curl + o11y) — endpoints only

Run this **only if Step 1 found a touched endpoint**, and run it from the **orchestrator (main session)**, not a subagent — it needs interactive bash, real DB/state, log reading, and possibly user confirmation. Follow `scaffold-endpoint` Phase 7:

Use the [worktree runtime commands](../../README.md#conventions) for startup, GET and HEAD checks,
trace retrieval, app diagnostics, and shutdown. Use the endpoint-specific request for mutations.

1. `make go-test` (mocked) does NOT build the real Fx graph, run auth/OpenAPI middleware, or touch the DB — so this stage exists to catch what Step 2's `runtime-gap` lens only *predicts*.
2. Pick/seed a target row in a known state. For credential/state-sensitive checks, create a row whose plaintext/state you control.
3. `curl` the touched endpoint(s) (local auth: `Authorization: Bearer debug:<subject>`) and assert: happy path; key error paths (404 / 400 / 422); and — **if the operation declares `security:`** — no-token ⇒ 401 (prove it is actually protected). For IDOR-shaped findings, curl as a *different* subject and assert it cannot reach another subject's resource.
4. **Shared-schema impact:** if a shared `components/*` was edited (Step 1), curl **every** consumer endpoint, not just the changed one — `grep` the spec for `$ref`s and exercise each.
5. Read the o11y logs once for a single request: confirm the trace spans controller → usecase → infra and the emitted SQL is what you expect. Later re-checks can rely on o11y instead of re-curling.
6. **Destructive guard:** if a curl mutates data and the only restore path is `make db-init` (or similar), confirm with the user before running it (per `AGENTS.md`). Clean up rows you created.

Fold any runtime-confirmed defect into the report as CONFIRMED with the curl/o11y evidence.

## Step 5 — Synthesize Report (Japanese)

Produce one Japanese report:

```text
## ローカルレビュー結果

スコープ: <base>...HEAD（<N> files） / lens: <実際に走らせた lens のみを列挙>
難易度: <低/通常/高>（根拠: <diff から確認した条件>）
finder: <実際のモデルと effort、high の両系統の実施状況>
verifier: <実際のモデルと effort>
ランタイム検証: 実施（curl/o11y）/ 対象外（エンドポイント変更なし）

### CONFIRMED（要対応）
- [重大度] タイトル — path:行
  - 問題 / 根拠 / 修正案
  - 検証: verifier 判定（+ 該当すれば curl/o11y 結果）

### PLAUSIBLE（要確認・判断保留）
- ...

### 補足
- REFUTED: <n> 件（finder が挙げたが verifier が否定）
- ランタイム検証でカバーした経路 / スキップした経路
```

Order the findings by tier, then severity within each tier. Present CONFIRMED before PLAUSIBLE, mark findings waiting for a higher-tier decision as `保留`, and state the runtime coverage.

## Step 6 — Post Findings as Inline PR Comments (default; opt out with `--no-comment`)

By default, post the surviving **CONFIRMED + PLAUSIBLE** findings to the branch's PR as **inline review comments**, one per finding anchored to its `path:line`. **Never post REFUTED.** The Step 5 local report is always produced.

Skip this step entirely when:

- invoked with `--no-comment`, OR
- no open PR exists for the current branch (`gh pr view` returns nothing) — keep the local report only and optionally offer to open a PR.

Posting to GitHub is an outward-facing action, so confirm **once** before posting — show the count and the target PR (`ask the user explicitly`: 「<N> 件の指摘を PR #<番号> にインラインコメントとして投稿しますか？」/「投稿する」「投稿しない（ローカルレポートのみ）」).

### Procedure

1. Resolve PR number, repo, and the commit the comments anchor to:

   ```sh
   gh pr view --json number,url -q '.number'        # PR number
   gh repo view --json nameWithOwner -q '.nameWithOwner'
   git rev-parse HEAD                                # anchor SHA
   git rev-parse @{u}                                # pushed head — warn if it differs from HEAD
   ```

   The anchor commit MUST be the commit pushed to the PR. If local `HEAD` ≠ `@{u}`, warn the user to push first (the API rejects comments whose `commit_id` is not on the PR).

2. Decide which findings can be inline. A GitHub inline comment must target a line present in the PR diff. Parse the diff hunks (`gh pr diff <PR> --patch` or `git diff <base>...HEAD`):
   - `(path, line)` inside an added/context hunk → inline comment, `side: "RIGHT"`.
   - `(path, line)` on a removed line → inline comment, `side: "LEFT"`.
   - Off-diff (the reviewer referenced unchanged context) → **cannot** be inline; fold it into the review summary `body`.

3. Build one review and post all comments atomically (a single review, not N standalone comments):

   ```sh
   gh api --method POST repos/<owner>/<repo>/pulls/<PR>/reviews --input payload.json
   ```

   Example review payload:

   ```json
   {
     "commit_id": "<SHA>",
     "event": "COMMENT",
     "body": "impl-review (finder: <models and effort>; verifier: <model and effort>) - CONFIRMED <n> / PLAUSIBLE <m>\n\ndiff 外で行アンカー不可の指摘:\n- <path>: <要約>",
     "comments": [
       {
         "path": "<file>",
         "line": <n>,
         "side": "RIGHT",
         "body": "🔎 [CONFIRMED · high] <問題の要約>\n\n根拠: <...>\n修正案: <...>\n検証: <verifier 判定>"
       }
     ]
   }
   ```

   Use `event: "COMMENT"` — this is an advisory review, never `REQUEST_CHANGES` / `APPROVE`. Prefix every comment body with `🔎 impl-review` (or the `🔎 [verdict · severity]` tag) so the posts are distinguishable from human review.

4. Robustness: if the API rejects the batch (422 — a line is not in the diff), move the offending comment(s) to the summary `body` and retry. Report afterward what was posted inline vs. summarized — never silently drop a finding.

## Do / Do NOT

- ✅ Classify review difficulty from the diff and record the actual finder/verifier models and effort.
- ✅ Rank findings by tier (Precedence): order the report by tier, hold lower-tier findings that wait on a higher one, fold duplicate facts into the higher tier's framing, and ask the user when a lower-tier finding looks critical enough to outrank the tier above it.
- ✅ Run all applicable finders concurrently.
- ✅ Independently verify every finding before reporting; drop REFUTED.
- ✅ Run the runtime stage for touched endpoints; widen to all consumers on a shared-schema edit.
- ✅ Confirm with the user before any destructive curl whose only restore path is `make db-init`.
- ✅ By default, post the code lenses' CONFIRMED + PLAUSIBLE findings to the branch's PR as inline review comments (Step 6); suppress with `--no-comment` or when no open PR exists.
- ✅ Confirm once before posting to the PR, anchor each comment to its `path:line`, and include off-diff findings in the review summary.
- ❌ Post REFUTED findings, or use `REQUEST_CHANGES` / `APPROVE` — the posted review is advisory `COMMENT` only.
- ❌ Auto-fix findings — this skill is read-only on source.
- ❌ Order the report by severity alone, report one fact as two findings from two tiers, let a lower-tier lens raise a higher finding's severity, or silently reorder the tiers when a lower finding looks critical — present both and ask.
- ❌ Treat a same-model self-review in the implementer's context as an independent finder.
- ❌ Report speculative style nits as findings, or pad the list to look thorough.

## Checklist

- [ ] Scope confirmed via `ask the user explicitly`; base ref resolved.
- [ ] Review difficulty and signal recorded; finder and verifier profiles resolved at dispatch.
- [ ] Applicable finders ran in separate contexts, with both finder families at high difficulty.
- [ ] Duplicate facts folded into the higher tier; report ordered by tier then severity; lower-tier findings waiting on a higher one marked `保留`.
- [ ] Every finding independently verified; REFUTED dropped (count kept).
- [ ] Runtime curl + o11y done for touched endpoints (shared-schema → all consumers); destructive curls confirmed.
- [ ] Japanese report states the runtime coverage.
- [ ] Unless `--no-comment` / no PR: confirmed once, then posted the code lenses' CONFIRMED + PLAUSIBLE as inline PR comments (off-diff → summary body); REFUTED excluded; `event: COMMENT`.
