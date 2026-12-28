# scripts/repo

Settings of the hosted repository.

|Script|Description|
|---|---|
|`repo-setup/`|The git / gh half of initialising this boilerplate as your own repository: `preflight` refuses to proceed when a `v0.0.0` tag is present, `ci-gate.yaml` still passes without reading the results, a merge or rebase is in progress, git has no committer identity, a local `develop` / `staging` / `production` points at a commit other than `HEAD` or cannot be created, another worktree is using `production` or the release branch you are on, a remote other than `origin` exists, or `gh` would act on a repository other than `origin`. `bootstrap` reads the push destinations of `origin`, then runs the same checks again, and stops before it changes anything when a check fails, or when a destination cannot be read or would reject `v0.0.0` or one of the three branches. It then recreates the tags, prepares `develop` / `staging` / `production` and moves the default branch, and `prune-release-notes` deletes every release note but `v0.0.0.md`. Labels, rulesets and workflow enablement stay in `setup-repository.mk`, which owns the overall chain. Here too the steps are Go because deleting tags in bulk and moving the default branch cannot be rehearsed without breaking a real repository.|
