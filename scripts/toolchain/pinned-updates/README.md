# Pinned dependency updates

The [Pinned Dependency Updates workflow](../../../.github/workflows/pinned-dependency-updates.yaml)
lists changed Action SHAs and Docker digests weekly. It looks for newer numeric tags in the current
major line with the same tag format and image suffix. A tag already in use can also point to a
different immutable reference. The report uses GitHub tags, the first page of recent Docker Hub
tags, and the first page of GHCR tags. It records the immutable value for review before any
cooldown check.

1. Download `pinned-update-candidates` from the workflow run or dispatch the workflow without input
   to refresh it. Review each proposed tag and SHA or digest, and keep the entries to apply.
2. On the active default release branch, dispatch the workflow with your selected JSON array as
   `plan`. With `publish` off, the workflow produces a verified patch. Turn `publish` on to open
   one pull request for the whole plan.
3. Review the pull request and its CI results before merging.

The workflow verifies both existing lockfiles, resolves the selected refs again against the exact
values in the plan, enforces the 14-day cooldown, and verifies the resulting source and both
lockfiles. If the release head moves during preparation, dispatch again from the new head. Version
changes for Go, Node and Python still start from `mise.toml` and use the
[`sync-versions` procedure](../../../.makefiles/README.md). Those runtime images can be rebuilt under
the current tag through this workflow.

The publish job uses a dedicated GitHub App installed on this repository only. Grant **Contents**,
**Pull requests**, and **Workflows** read/write. Create the `pinned-dependency-publish` environment
and allow deployments only from protected release branches. Set `PIN_UPDATE_APP_ID` and
`PIN_UPDATE_APP_PRIVATE_KEY` as secrets in that environment. The credentials are used only after the prepared
patch has passed the path and base checks. Use the read-only path first, then verify an app-created
PR runs its required checks. At cutover set `open-pull-requests-limit: 0` for the `docker` and
`github-actions` entries in [Dependabot](../../../.github/dependabot.yml) to stop duplicate regular
version PRs. The Go and npm entries and GitHub's security update settings are independent.
