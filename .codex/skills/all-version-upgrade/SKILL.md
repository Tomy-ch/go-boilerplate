---
name: all-version-upgrade
description: >-
  Inventory and upgrade this repository's directly declared stable versions across CLI tools, Go modules and runtime, Node packages and runtime, Python tools and runtime, Docker image tags and digests, and GitHub Actions. Use for a periodic whole-repository version refresh or a request to decide all upgradeable versions together (「全バージョンを一括更新」「依存関係とツールをまとめて監査」). Respect each existing cooldown, ask which fresh artifacts merit supply-chain triage, then obtain one exact consolidated adoption plan before handing approved work to the owning skills. Do not use for one named vulnerability (`dep-vuln-upgrade`), one runtime (`go-upgrade`), or a digest-only / SHA-only pin refresh (`images-pin` / `actions-pin`).
---

# All Version Upgrade

Use this as the integrator for a whole-repository version decision. The English file is canonical; `SKILL.ja.md` is a human reference translation. Produce every user-facing question, plan, and report in Japanese. Show choices as a numbered list with the recommendation first: `1. (推奨) ...`.

## Authority and scope

Read `AGENTS.md`, `docs/rules.md`, `docs/design/security.md`, ADR-0095, the relevant owner skills, and the current declarations before making a plan. Work in a feature worktree from the live numeric release base resolved with `make -s base-branch` (the output-only exception to `ai-<target>`). Follow the repo's CLI and `ai-<target>` conventions otherwise. The repository's actual gate and lockfile configuration, not this sheet's summary, sets each cooldown. Never install a host tool or change the cooldown policy on your own initiative.

This skill may edit version declarations and their generated lockfiles for the approved set: `mise.toml`, `mise.tool.toml`, `python/*.in` and generated `python/*.txt`, `go.mod` / `go.sum` / `vendor/`, each repository `package.json` / `pnpm-lock.yaml` / `pnpm-workspace.yaml` as needed for an exact approved exception, Dockerfile and Compose image references plus `docker/images-pin.toml`, and external Action tag comments plus `.github/actions-pin.toml`. The owner skills specify narrower responsibilities. Never hand-edit generated source, a Python hash lock, or a SHA/digest lock. Do not edit `AGENTS.md` or an existing migration. Do not alter application behavior, workflow inputs, or container configuration merely to make a version bump pass; raise that as a separate decision.

## 1. Inventory every direct pin

Record current exact versions and source locations before querying upstream. Cover:

| Surface | Direct declarations | Resolver / owner |
| --- | --- | --- |
| Tools and runtimes | `mise.toml` and `mise.tool.toml` `[tools]`, plus `python/*.in` | `tools-upgrade`; `go-upgrade` for Go runtime |
| Go modules | direct `require` entries in `go.mod` | Go module tooling and `go-cooldown` |
| Node packages | each repository `package.json` importer, with its own `pnpm-workspace.yaml` / lockfile | pnpm only |
| Docker | every managed Dockerfile `FROM`, Compose `image:`, and workflow `docker://` or service image; tag and digest separately | tag owner, then `images-pin` for digest |
| Actions | every external `uses:`; tag comment and lockfile SHA separately | `actions-pin` |

Discover locations from the current tree and the pinners' scanners, not from a fixed path list. Do not treat `vendor/`, `pnpm-lock.yaml` package/snapshot entries, or Python hash-lock transitive entries as independent approval candidates. They are the resolved result to audit later. Preserve intentionally pinned non-semver tags; classify an unparseable or unverified version as unresolved, not current.

For each direct pin, find the newest stable upstream candidate and publication time, plus the newest stable candidate that has cleared the applicable window. Exclude prereleases. Compare numeric versions rather than lexicographic strings. Do not downgrade. If metadata is absent or a registry query fails, mark unresolved and hold. For Actions, use the newer release and resolved-commit date; for multi-platform images, use the pinner's most conservative config-created date. Record exact SHA or digest only after resolving it. A mutable tag alone is insufficient for an early-adoption approval. Inventory known vulnerabilities across **all** repository Go, pnpm, Python, and image lockfiles now, including unchanged files, so the adoption plan sees the baseline rather than only the diff.

Read each actual cooldown source: pnpm workspace settings and dated bypass file, Go module gate and dated bypass file, tool backend gate, and the Actions/image pinners. ADR-0095 exempts the `go`, `node`, and `python` **language runtimes** from publication cooldown; their dependencies and image digests remain gated. Dependabot's delay controls when it opens PRs and is not the adoption window for this skill.

## 2. Classify and ask about fresh candidates

Report one Japanese inventory with current version, newest stable, newest eligible, publication date, eligible date, governing gate, source, and disposition (`eligible`, `fresh`, `current`, `unresolved`, or `held`). Include a reason for every hold. A newer fresh candidate does not hide an older eligible candidate. If a current pin is already vulnerable, include its advisory and fixed-version floor; use the `dep-vuln-upgrade` rules to prioritize the smallest safe fix rather than a blind latest bump.

Offer one numbered selection of **fresh candidates to triage**, deselected by default. Run `supply-chain-triage` only for those the user selects, with ecosystem, exact artifact, candidate, current baseline, window, publication date, and advisory where applicable. It is read-only and its 0-12 score is evidence, never permission to adopt. If the user selects none, keep all fresh candidates on hold. Do not silently use a global `days=0` or lower a workspace cooldown.

## 3. Obtain one consolidated adoption decision

Build one reviewable plan under ignored `tmp/version-upgrade/`: base branch and HEAD, observation time, exact current and target versions, file locations, release evidence, gate and expiry, exact SHA/digest for every selected Action/image, triage result, risk/compatibility notes, expected generated files, and verification steps. Separate:

1. Compatible same-major, cooldown-eligible changes: recommend as one selectable group, with an itemized list.
2. Major upgrades, runtime-line changes, and stateful image tag changes: select each individually, even if aged.
3. Fresh changes: list only triaged artifacts, each separately deselected by default, with its exact proposed exception and score. An untriaged fresh artifact cannot enter the plan.

Ask for explicit approval of the selected exact plan once. A numeric answer must map to visible numbered choices; never infer a selection from a prior question's number. No response means no write. If an approved candidate, tag head, resolved SHA/digest, publication evidence, relevant declaration, or base changes before use, stop that item, refresh the inventory, and obtain a new decision. Approval does not transfer to another candidate or an unlisted transitive dependency. Do not use a security advisory as implicit early-adoption permission.

## 4. Apply the approved plan

Pass the plan's exact items to each owner skill in **integrated-plan mode**. The owner may skip its duplicate target/window/set confirmation only after checking the same user's explicit plan approval, current declaration, exact target, and its own scope. Standalone calls retain every original question. If an owner cannot accept the plan without broader changes, return to the user with a revised plan.

Use `go-upgrade` for the Go runtime, `tools-upgrade` for other mise/Python tool pins and Node/Python runtimes, and the existing maintenance procedures for approved Go module and pnpm direct-package updates. Run `make ai-sync-versions` after runtime edits, `make ai-tidy-lib` after Go module edits, `make ai-py-lock` after Python pin edits, and pnpm's repository-pinned resolver for each changed importer. Review all indirect changes; never hand-edit a generated lock. The Go runtime's optional module-update question is answered by the consolidated plan, including an explicit `skip` when appropriate.

For Docker tags, update only selected direct tags, respecting runtime propagation and the owning Compose declaration. Then call `images-pin` once to resolve and apply digests. For Actions, call `actions-pin` to update selected tag comments, then resolve and apply SHAs. Pass the exact selected target keys through `PIN_IMAGES_ONLY='image:tag,...'` and `PIN_ACTIONS_ONLY='owner/repo@tag,...'` to both resolve and apply; the pinners retain existing locks and leave source references untouched for every unselected live key. Pass every selected target identity through `PIN_IMAGES_EXPECT='image:tag=sha256:...'` or `PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>'`. Keep each pinner's normal minimum age. Supply only approved fresh exact overrides as `PIN_IMAGES_ALLOW_FRESH='image:tag=sha256:...'` or `PIN_ACTIONS_ALLOW_FRESH='owner/repo@tag=<40-hex>'` to the corresponding `make ai-pin-*-resolve`; comma-separate multiple entries. The resolvers reject a changed, unknown, or still-quarantined selected candidate before writing. Run the global pin checks after selective apply; if an unselected reference was already out of sync with its lock, stop and report it rather than changing that reference without approval. Do not pass `MIN_AGE_DAYS=0` for a mixed batch. When `go-upgrade` or `tools-upgrade` changed a runtime tag, their integrated mode hands the image re-pin step back to this single `images-pin` call; do not run their standalone unscoped image re-pin commands.

Where pnpm or Go direct versions are approved early, use only the existing exact-version, dated bypass mechanism specified in `docs/design/security.md`, and only for those approved versions. Re-run the actual cooldown gate. Never add a wildcard or package-wide exclusion. If a lock resolver would introduce a fresh, unapproved indirect version, stop and show the exact finding rather than treating direct approval as transferable.

## 5. Audit and verify the resulting graph

After regeneration, scan **all** repository lockfiles again, including untouched ones, for known vulnerabilities and cooldown violations. Inspect the entire resolved graph of each rewritten lockfile, including unchanged indirect entries. Use `dep-vuln-upgrade`'s lockfile and residual-finding procedure for advisory-named findings. Compare baseline and final inventories so an inherited finding is not mistaken for an introduced one. A remaining HIGH-or-above finding, an unexpected transitive upgrade, a new direct dependency, or a gate failure is a finding to resolve or present; it is not silently waived. Reconcile any lockfile churn with the approved direct set and report the indirect count and notable changes.

Run the relevant deterministic checks and report their exact results: cooldown gates (`make ai-go-cooldown-gate BASE=origin/<approved-base>` for changed Go modules and `make ai-tool-cooldown-gate BASE=origin/<approved-base>` for changed tool pins), `pin-actions-check`, `pin-images-check`, version synchronization drift, lockfile frozen install/build validation, and relevant script/Markdown checks. Follow the checkout's CI-first policy for expensive tests and lint. Do not call a check passed if it did not run. Never stage, commit, push, or open a PR as part of this skill; use `commit` and `submit-pr` if separately requested.

Finish with one Japanese table of adopted, held, unresolved, and residual-vulnerability items, each with the exact version and reason. State the current lockfile and CI status, and name the next action for held fresh artifacts at their eligibility date.
