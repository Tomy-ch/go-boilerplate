# Repository Settings

This directory holds the GitHub branch rulesets and label set as JSON so repositories derived
from this boilerplate can apply the same settings. It also holds `checks.json`, which is never sent
to GitHub.

## The rulesets and labels declare intent, they do not reflect state

`branch-protection.json` and `labels.json` are the input to a one-directional apply, not a mirror of what GitHub currently enforces.

- `make apply-branch-protection` creates or updates each ruleset in `branch-protection.json`
  by name. `make create-default-labels` sends `labels.json`. Both run once during
  `make setup-repo` in a derived repository.
- Nothing runs them again, and nothing compares them against the live state afterwards. A rule removed through the web UI, or a JSON change that was never followed by an apply, leaves declaration and reality out of step with no signal.

So these two files answer "what this repository intends to enforce", never "what this repository enforces". For the latter, ask GitHub:

```sh
gh api /repos/{owner}/{repo}/rulesets
gh api /repos/{owner}/{repo}/rulesets/{ruleset_id}
```

Both are readable with the repository's ordinary read access — on a public repository, without authenticating at all — so inspecting the live state never needs an administrative token.

## branch-protection.json

The JSON array contains one independent ruleset per branch type, named after the type. Several
declare the same rules today; they stay separate so that one branch type can be adjusted, or a new
one added, without affecting the others. GitHub applies PR requirements to the base branch.

| Ruleset | Targets | Protection |
| --- | --- | --- |
| `feature` | `feature/**/*` | Blocks force-push. Ordinary pushes and branch cleanup are allowed. |
| `fix` | `fix/**/*` | Blocks force-push. Ordinary pushes and branch cleanup are allowed. |
| `release` | `release/**/*` | Review requirements and `ci-gate`. |
| `hotfix` | `hotfix/**/*` | Review requirements and `ci-gate`. |
| `develop` | `develop` | Review requirements and `ci-gate`, which also checks both promotion scans. |
| `staging` | `staging` | Review requirements and `ci-gate`, which also checks both promotion scans. |
| `production` | `production` | Review requirements and `ci-gate`, which also checks both promotion scans. |

Every ruleset except `feature` and `fix` declares the following rules.

| Rule | What it declares |
| --- | --- |
| `deletion` | A targeted branch cannot be deleted. |
| `non_fast_forward` | Force-push to a targeted branch is rejected. |
| `pull_request` | Changes reach a targeted branch only through a pull request: one approving review, approvals dismissed on push, re-approval required after the last push, every review thread resolved, code-owner review, and merge restricted to merge commit or squash (rebase merge excluded). |
| `copilot_code_review` | Copilot reviews each pull request automatically, on every push and on drafts as well. |
| `code_quality` | GitHub's code quality rule blocks at `errors` severity. |
| `required_status_checks` | The `ci-gate` job must report success before merging. |

### Applying `pull_request` to a single-maintainer repository

GitHub does not let an author approve their own pull request. With `required_approving_review_count: 1` and an empty `bypass_actors`, a repository whose only participant is its owner has nobody who can satisfy the rule, so every pull request targeting a protected branch becomes permanently unmergeable. Before applying this ruleset to such a repository, either list the maintainer in `bypass_actors`, or drop both parameters that ask for an approval — `required_approving_review_count: 0` and `require_last_push_approval: false`. Thread resolution and the merge-method restriction hold on their own.

### `code_quality` needs its backing feature to be reporting first

GitHub's own guidance is to confirm that the Code Quality workflow is running and reporting results back to pull requests **before** a ruleset declares a Code Quality threshold, because otherwise the rule can block every pull request from merging. Enabling the feature is a repository-level action outside this directory, so check it before applying rather than assuming the rule is inert where the feature is off.

### Moving an existing repository to CI Gate

The apply target leaves rulesets with other names in place, including the old
`branch-protection`, `work-branches`, `release-branches`, and `environment-branches` rulesets.
GitHub combines overlapping rulesets, so an active legacy `branch-protection` ruleset would still
require the old check names, and any other legacy ruleset would keep its rules in force after the
matching new ruleset is relaxed.

1. Verify that the migration PR reports `ci-gate` on its current commit with the intended
   base branch and that the GitHub Code Quality integration reports results if required.
2. Read each legacy ruleset from GitHub, and copy every setting you still want, such as relaxed
   review requirements or `bypass_actors`, into the matching entries of `branch-protection.json`.
   The apply target creates the new rulesets from the file alone.
3. Apply the new rulesets, then compare each one on GitHub with its entry in the file: targets,
   enforcement, rules, and bypass actors. Do not judge by the effective protections yet, because
   an active legacy ruleset hides a new one that is missing.
4. Disable every legacy ruleset when the replacement gate is reporting and the new
   rulesets match the file, then inspect the effective protections for each branch type. Refresh
   any open PRs that still use the old workflows.

The [workflow reference](../workflows/README.md#required-checks-report-on-every-pull-request)
describes which checks the gate accepts and how it handles skips.

## checks.json

The declaration of when each pull request check starts. `ci-gate` reads it to decide which checks
to wait for, and `make pr-checks-apply` generates the triggers of the workflows from it. Unlike the
other two files, it is checked against what it describes: `make pr-checks-check` compares it with
the workflows.
[Pull Request Triggers](../workflows/README.md#pull-request-triggers) describes the keys.

## labels.json

The label set — `name`, `description`, `color` — created by `make create-default-labels`. `make setup-repo` runs `make delete-all-labels` first, so this file is the entire intended label set rather than an addition to the labels GitHub creates by default.
