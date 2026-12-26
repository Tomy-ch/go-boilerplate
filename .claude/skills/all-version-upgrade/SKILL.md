---
name: all-version-upgrade
description: Inventory and upgrade every directly declared stable version in this repository in one decision — `mise.toml` / `mise.tool.toml` tools and runtimes, `python/*.in` tools, direct Go modules, each pnpm importer's direct packages, Docker image tags and digests, and GitHub Actions — respecting each ecosystem's real cooldown, offering optional `/supply-chain-triage` of fresh candidates, and taking one consolidated approval before handing the approved exact items to the owning skills. Use it for a periodic whole-repository version refresh or when all upgradeable versions should be decided together (「全バージョンを一括更新」「依存関係とツールをまとめて監査」「全部最新にして」). Do NOT use it for one advisory-named vulnerability (`dep-vuln-upgrade`), the Go language version alone (`go-upgrade`), mise / Python tools alone (`tools-upgrade`), or a digest-only / SHA-only pin refresh (`images-pin` / `actions-pin`). It never commits or pushes.
---

# All Version Upgrade

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory
(not loaded as a skill; for human reference only).

This skill is the integrator for a whole-repository version decision. It decides; the owner skills
write. Every user-facing question, plan, and report is in Japanese. Every question goes through
`AskUserQuestion`, with options labelled as a numbered list and the recommendation first
(`1. (推奨) ...`).

## Authority and scope

Before planning, read `AGENTS.md`, `docs/rules.md`, `docs/design/security.md`,
`docs/adr/0095-malicious-package-detection-via-cooldown.md`, the `SKILL.md` of every owner skill
named below, and the current declarations. Work in a feature worktree cut from the live numeric release base
`make -s base-branch` resolves (or the existing PR's `baseRefName`). `base-branch` is one of the
output-only exceptions to the `ai-<target>` rule, so call it bare; invoke every other make target as
`ai-<target>`, and use `rg` / `fd`. The repository's own gate and lockfile configuration — not this sheet's summary
— sets each cooldown. Never install a host tool, and never change cooldown policy on your own
initiative.

Writable for the approved set only: `mise.toml` and `mise.tool.toml`; `python/*.in` and the generated `python/*.txt`;
`go.mod` / `go.sum` / `vendor/`; each repository `package.json` / `pnpm-lock.yaml` /
`pnpm-workspace.yaml` (the last only for an approved exact exception); Dockerfile and Compose image
references plus `docker/images-pin.toml`; external Action tag comments plus `.github/actions-pin.toml`;
and the dated bypass files the security design names. The owner skills are narrower and win where they
are. Never hand-edit generated source, a Python hash lock, or a SHA / digest lock. Do not edit
`AGENTS.md` or an existing migration. Do not alter application behavior, workflow inputs, or container
configuration merely to make a bump pass — surface that as a separate decision.

## 1. Inventory every direct pin

Record the current exact version and source location of every direct declaration before querying
upstream:

| Surface | Direct declarations | Resolver / owner |
| --- | --- | --- |
| Tools and runtimes | `mise.toml` and `mise.tool.toml` `[tools]`, plus `python/*.in` — record the declaring file with each entry | `/tools-upgrade`; `/go-upgrade` for the Go runtime |
| Go modules | direct `require` entries in `go.mod` | Go module tooling, `make ai-go-cooldown-gate BASE=origin/<approved-base>` |
| Node packages | every repository `package.json` importer, with its own `pnpm-workspace.yaml` / lockfile | pnpm only |
| Docker | every managed Dockerfile `FROM`, Compose `image:`, workflow `docker://` / service image — tag and digest recorded separately | the tag's owner, then `/images-pin` for the digest |
| Actions | every external `uses:` — tag comment and lockfile SHA recorded separately | `/actions-pin` |

Discover locations from the current tree and the pinners' own scanners (`scripts/toolchain/pin-images`,
`scripts/toolchain/pin-actions`), not from a fixed path list. `vendor/`, `pnpm-lock.yaml` package / snapshot
entries, and transitive entries of a Python hash lock are not approval candidates; they are the
resolved result audited in step 5. Keep intentionally pinned non-semver tags as they are. An
unparseable or unverified version is `unresolved`, never `current`.

For each direct pin find (a) the newest stable upstream candidate and its publication time, and (b)
the newest stable candidate that has already cleared the applicable window. Exclude prereleases,
compare versions numerically, never downgrade. Missing metadata or a failed registry query means
`unresolved` and hold. For Actions use the release date and the resolved commit's date; for
multi-platform images use the pinner's most conservative config-created date. Record the exact SHA or
digest once resolved — a mutable tag alone is never enough for an early-adoption approval.

Also take a **vulnerability baseline** now: scan known vulnerabilities across **all** repository Go,
pnpm, Python, and image lockfiles, including files this run will not touch, so the adoption plan sees
the inherited state rather than only the diff, and one consolidated decision can cover every fix.

Read each actual cooldown source: the pnpm workspace settings and `.github/pnpm-cooldown-bypass.toml`,
the Go module gate and its dated bypass, the tool backend gate (`make ai-tool-cooldown-gate BASE=origin/<approved-base>`) and
`.github/tool-cooldown-bypass.toml`, and the minimum ages in `.makefiles/docker/pin.mk` /
`.makefiles/github/pin.mk`. ADR-0095 exempts the `go`, `node`, and `python` **language runtimes** from
publication cooldown; their dependencies and image digests stay gated. Dependabot's delay only governs
when it opens PRs and is not this skill's adoption window.

## 2. Classify, then ask which fresh candidates to triage

Show one Japanese inventory table: current, newest stable, newest eligible, publication date,
eligible date, governing gate, source, and disposition (`eligible` / `fresh` / `current` /
`unresolved` / `held`), with a reason for every hold. A newer fresh candidate never hides an older
eligible one. If a current pin is already vulnerable, show the advisory and the fixed-version floor,
and prioritize the smallest safe fix by `/dep-vuln-upgrade`'s rules rather than a blind latest.

Then one `AskUserQuestion` (`multiSelect: true`, every option deselected by default): which **fresh
candidates to triage**. Invoke `/supply-chain-triage` only for the selected ones, passing ecosystem,
exact artifact, candidate, current baseline, window, publication date, and advisory where relevant.
Triage is read-only, and its 0-12 score is evidence, never permission to adopt. If nothing is
selected, every fresh candidate stays held. Never fall back to a global `days=0` or lower a workspace
cooldown.

## 3. One consolidated adoption decision

Write the plan to `tmp/version-upgrade/plan-<timestamp>.md` (gitignored): base branch and HEAD,
observation time, exact current and target versions, file locations, release evidence, gate and its
expiry, the exact SHA / digest of every selected Action / image (not only the fresh overrides),
triage results, risk and compatibility notes, expected generated files, and verification steps. Group it as:

1. Compatible same-major, cooldown-eligible changes — one selectable group, itemized.
2. Major upgrades, runtime-line changes, and stateful image tag changes — each selectable on its own,
   even when aged.
3. Fresh changes — only triaged artifacts, each separately and deselected by default, with its exact
   proposed exception and score. An untriaged fresh artifact cannot enter the plan.

When the Go runtime is in the plan, the plan also carries the module-update choice `/go-upgrade` would
otherwise ask (`latest minor` / `patch only` / `skip`).

Ask for approval of the exact plan **once**, in a single `AskUserQuestion` whose options map to the
numbered groups and items shown. Never infer a selection from an earlier question's number. No answer
means no write. If an approved candidate, tag head, resolved SHA / digest, publication evidence,
relevant declaration, or the base changes before it is used, stop that item, refresh the inventory,
and ask again. Approval never transfers to another candidate or to an unlisted transitive dependency,
and a security advisory is never implicit early-adoption permission.

## 4. Apply the approved plan through the owners

Hand each owner skill only its exact approved items:

- Go runtime → `/go-upgrade`; other `mise.toml` / `mise.tool.toml` / Python tool pins and the Node /
  Python runtimes → `/tools-upgrade`, each mise item named by declaring file + key — when a key is
  declared in both mise files, the approval names which declaration(s) it covers; Docker digests →
  `/images-pin`; Action SHAs → `/actions-pin`.
- Go modules and pnpm direct packages follow the existing maintenance procedures directly here, since
  no owner skill covers a routine refresh of them.

Invoke each owner in its *Integrated-plan mode*, passing the plan file path, the base / HEAD, and
the exact items. The owner may skip its duplicate target / window / set confirmation only after it
re-checks the approval, the current declaration, the exact target, and its own scope. **Standalone
invocations of an owner keep every original question**; the mode is the only exception.

As a safety fallback only — not the expected path — read the owner's `SKILL.md` before the handoff,
and if it no longer declares an *Integrated-plan mode*, invoke it normally and let it ask its own
questions; tell the user in Japanese that those questions repeat the approved plan, and offer the
plan's answer as the recommended option. Never answer an owner's question on the user's behalf.

If an owner cannot accept the plan without broader changes, return to the user with a revised plan.

Regenerate through the repository's resolvers: `make ai-sync-versions` after runtime edits, `make
ai-tidy-lib` after Go module edits, `make ai-py-lock` after Python pin edits, and the
repository-pinned pnpm for each changed importer. Never hand-edit a generated lock.

Docker: update only the approved direct tags, respecting runtime propagation and the Compose
declaration's owner, then let `/images-pin` resolve and apply digests in **one** selected call.
Actions: let `/actions-pin` update the approved tag comments, then resolve and apply SHAs. Without a
selection the pinners refresh every aged pin, so always pass the exact approved keys —
`PIN_IMAGES_ONLY='image:tag,...'` and `PIN_ACTIONS_ONLY='owner/repo@tag,...'` — to **both** the
resolve and the apply target. Every unselected live reference keeps its old lock value and its source
reference untouched, and orphan entries for a replaced tag are pruned. Pass the exact identity of
**every** selected artifact from the plan as `PIN_IMAGES_EXPECT='image:tag=sha256:<digest>,...'` /
`PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>,...'`. A selected non-exception item still keeps the
pinner's normal minimum age. `*_ALLOW_FRESH` stays a separate, smaller set: only the approved fresh
exact overrides, per artifact, each also present in the selection and the expectation map,
comma-separated for several:

```bash
make ai-pin-images-resolve PIN_IMAGES_ONLY='image:tag' PIN_IMAGES_EXPECT='image:tag=sha256:<digest>' PIN_IMAGES_ALLOW_FRESH='image:tag=sha256:<digest>'
make ai-pin-images-apply PIN_IMAGES_ONLY='image:tag'
make ai-pin-actions-resolve PIN_ACTIONS_ONLY='owner/repo@tag' PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>' PIN_ACTIONS_ALLOW_FRESH='owner/repo@tag=<40-hex>'
make ai-pin-actions-apply PIN_ACTIONS_ONLY='owner/repo@tag'
```

Omit `*_ALLOW_FRESH` when no fresh override is approved. The resolvers refuse before writing on a
selected candidate that changed from its expected identity, is unknown, or is still in quarantine, a
selected key no live reference uses, an unselected reference with no old lock value, or an override
outside the selection — stop that item and return to the user. Never pass `MIN_AGE_DAYS=0` for a
mixed batch.

After the selective apply, run the global `ai-pin-images-check` / `ai-pin-actions-check`. They cover
every reference, so they can report an unselected reference that was already out of sync with its
lock before this run; stop and report that as prior drift, and never rewrite an unselected reference
without a separate approval.

When `/go-upgrade` or `/tools-upgrade` changes a runtime image tag in *Integrated-plan mode*, the
image re-pin returns to this skill: fold those keys into the single selected `/images-pin` call above,
with their expected digests and any approved fresh exceptions. Never run an owner's standalone,
unscoped `pin-images-resolve` / `pin-images-apply` sequence inside an integrated run.

For an approved early pnpm or Go direct version, use only the exact-version, dated bypass mechanism in
`docs/design/security.md`, for that version only, and re-run the real gate. Never add a wildcard or a
package-wide exclusion. If a resolver would pull in a fresh, unapproved indirect version, stop and show
the exact finding — direct approval does not transfer to it.

## 5. Audit and verify the resulting graph

After regeneration, scan **all** repository lockfiles again — untouched ones included — for known
vulnerabilities and cooldown violations. For every rewritten lockfile, audit its **entire resolved
graph**, unchanged indirect entries included, using `/dep-vuln-upgrade` in lockfile mode for the
residual findings. Compare the final scan against the step 1 baseline so an inherited finding is not
reported as introduced, nor an introduced one as inherited. A remaining HIGH-or-above finding, an unexpected transitive
upgrade, a new direct dependency, or a gate failure is resolved or presented, never silently waived.
Reconcile lockfile churn against the approved direct set and report the indirect count and notable
changes.

Run the relevant deterministic checks and report exactly what they said: the cooldown gates
(`make ai-go-cooldown-gate BASE=origin/<approved-base>` whenever Go modules changed — the target has
no default `BASE` and refuses to run without one; `make ai-tool-cooldown-gate
BASE=origin/<approved-base>` likewise when `mise.toml` / `mise.tool.toml` / `python/*.in` changed — and
`ai-pnpm-cooldown-check`), `ai-pin-actions-check`,
`ai-pin-images-check`, version-sync drift, frozen-lockfile install / build, and the relevant script and
Markdown checks. Follow the checkout's CI-first policy for expensive lint and tests. A check that did
not run is reported as not run, never as passed.

Never stage, commit, push, or open a PR; `/commit` and `/submit-pr` do that when separately requested.

Finish with one Japanese table of adopted, held, unresolved, and residual-vulnerability items, each
with its exact version and reason; state the lockfile and CI status; and name the next action for each
held fresh artifact at its eligibility date.
