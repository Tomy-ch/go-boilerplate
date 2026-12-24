# The merge queue (lead)

Details of `cluster-lead` §4 and §8. What makes a single PR mergeable is owned by `impl-issue` Step 8
and `submit-pr` Step 8; this covers running several at once.

## 1. Before a PR enters the queue

Do not queue on the strength of the report. Read again:

```sh
gh pr view <PR> --json state,isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,body,comments,reviews,files,closingIssuesReferences
git ls-remote origin "refs/heads/<base>"
```

- **The head SHA equals the reported one.** If not, the worker pushed afterwards: ask for a new report.
- **The base is the line this PR is meant for**, and the PR is open and not a draft. Note the live base tip;
  §3 compares against it. Being behind the tip is not a reason to return a PR — §2 covers that.
- **Checks: read the list just fetched.** Zero failed, cancelled or pending, and each check the diff
  should trigger actually ran. `ci-gate` judges only the workflows it observed and has no list of
  expected ones (`.github/workflows/README.md`), so a missing workflow does not turn it red. Start from the
  checks the report names, and compare them with the changed files and the `paths` of the workflows. After an
  individual workflow is rerun, CI Gate has to be rerun too.
- **Unresolved review threads are zero**, bots included. A tool can also leave a finding in a comment
  while its check is green.

  ```sh
  gh api graphql -F n=<PR> -f owner=<owner> -f repo=<repo> -f query='
    query($owner:String!,$repo:String!,$n:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$n){
      reviewThreads(first:100){pageInfo{hasNextPage} nodes{isResolved path}}}}}' \
    --jq '.data.repository.pullRequest.reviewThreads | {more: .pageInfo.hasNextPage, open: [.nodes[] | select(.isResolved|not) | .path]}'
  ```

- **Runtime verification is evidenced in the PR body**: what was requested, the status, and what the trace showed. If
  it could not run, an integration test over the same HTTP path stands in. A change with no HTTP path
  says so. Green CI is not a substitute.
- **Review records in the PR body**, for the change and for the tests, or the reason one was skipped. Commits added
  after the last review were reviewed as well if they changed behavior, a test's meaning or a
  documented fact — including the way a conflict was resolved.
- **Issue links** match the report's judgment of complete, partial or pending.

Return the PR to the worker on any miss, naming the item.

## 2. The stacked tree

Waiting for each PR to take in the previous one costs one CI run per PR in series. Stack them locally
instead, and look for what breaks only in combination.

1. Make a throwaway worktree from the live line, and never push from it.

   ```sh
   ROOT=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
   git fetch origin <base> <queued branch>...
   git worktree add --detach "$ROOT.worktrees/<throwaway>" "origin/<base>"
   ```

2. Merge the queued heads in order (`git merge --no-edit <SHA>`). On a conflict, take that PR out,
   recreate the tree without it, and return it to its worker.
3. Run the checks that match what the queue touches:

   | The queue contains | Check |
   | --- | --- |
   | Migrations | `make ai-check-migration-up-version ai-check-migration-down-version ai-check-migration-up-gap ai-check-migration-down-gap` |
   | DML, `openapi/`, interfaces with mocks, `mise.toml` | Rebuild the derived artifacts as `resolve-merge` Step 4 does; `git status --short` must stay empty |
   | Workflow or image pins | `make ai-pin-actions-check ai-pin-images-check`, and `make ai-egress-check` for workflows |
   | Markdown, skills, ADRs | `make ai-md-doc-ref-lint ai-md-skill-lint` |
   | Go in the same packages | `go build ./...` and `go vet` on those packages; leave the full suite to CI |

4. **Judge by exit code.** `check | tail && merge` reads `tail`'s status and merges on a failure.
5. Remove the throwaway worktree afterwards: `git worktree remove <path>`. It counts toward the host's load band.

## 3. Merging

1. Re-read `headRefOid` right before the merge and compare it with the SHA checked in §1. The wrapper
   cannot pin the head, so this comparison is the only guard. Re-read the base tip too: if it moved by
   anything other than this queue's own merges, go back to §2.
2. `sh .codex/scripts/gh-pr-merge.sh <PR>`. A direct `gh pr merge` is denied; do not look for another
   way around it.
3. If the PR became `CONFLICTING`, return it to its worker for the next round.
4. A PR that depends on another goes after it, as its body says.

After each merge:

- Read the state of the issues it should have closed. Close one that is still open only under the
  standing answer, and only when the report judged it complete. Reopen, with a comment, one that was
  closed although work remains.
- Tell the worker it merged; the worker writes the handover comment and stamps its own window
  (`cluster-worker` §3). Do not stamp `mergedAt` from the lead window: marks are filed per session, so
  it would land on the lead's window.
- Look up the signal ledger.

PRs opened by automation (`auto/*`, Dependabot) enter the queue only when the owner asks for it.

## 4. Release day

Versioning and the branch flow are owned by `docs/project/versioning.md`, the targets by
`.makefiles/README.md`. What the lead does around them:

- **Freeze the queue from the merge of the release note until the tag exists.** The tag is cut from
  `production`, and whatever merges in between ships without being in the note.
- The promotion PRs, the tag and the next line are the owner's. Prepare the commands as one step
  (`.claude/skills/cluster-lead/references/decisions-and-owner.md` §3). Promotion has gates of its own
  that block on inherited vulnerabilities, so have those looked at before the day.
- **Keep the queue frozen until the next line exists.** `make base-branch` then answers with the new
  line. List the open PRs, and ask the owner which ones move to it. For each one that moves, the
  worker changes the base, merges the new line in and waits for CI again.
- During a hotfix, `make base-branch` does not name the hotfix line. The base of every PR is the
  owner's call.

## 5. Waiting

- Keep one watcher per PR, as a background command, tied to a head SHA. Start a new one when the head
  moves.
- `gh pr checks --watch` ending is not a verdict. Read the list again.
- Before replacing a watcher that merges, confirm with `gh pr view --json state` that it has not
  merged already.
- Do not detach with `&` inside a background command; its completion is then never reported.
