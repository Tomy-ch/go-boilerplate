---
name: graphify-code
description: >-
  Find callers, impact, paths between symbols, and structurally related code or documents using this repository's pinned Graphify, then report graph freshness and verify the files it identifies. Use when text search cannot settle an absence or reachability claim, such as 「影響範囲を調べて」「どこから呼ばれてる？」「グラフで調べて」. Use rg for known strings and repo-truth for an end-to-end explanation. This skill needs a local or shared graph and does not install tools or run extraction.
argument-hint: '<symbol | question> [--graph=local|shared]'
---

# Graphify Code

A Japanese reference translation is available at `SKILL.ja.md`. Report findings and freshness in Japanese.

## 1. Check the installed version

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
"$GRAPHIFY" --version
sed -n 's/^graphifyy.*==//p' python/graphify.in
```

Compare the installed and declared versions. If the binary is missing, report that and stop. If the
version differs, report both versions. The query target checks the lock in `python/graphify.txt`
and refuses a mismatch. Use direct structural lookup only with its version caveat.
`make graphify-install` installs the pinned build when the user expressly requests installation.

## 2. Select a graph and check freshness

Use `graphify-out/graph.json` for local structure or `graphify-out/shared/graph.json` for the shared
release graph or document semantics. Use the same path for every command. If the shared graph is
missing or stale, `make ai-graphify-fetch` fetches the artifact for the associated PR base or
upstream. If there is no associated ref, pass the known base as `GRAPHIFY_BRANCH`. Fetching once
is sufficient because a graph on the base cannot contain the feature branch's changes.

Repeat the setup in each shell call. Use the local path for `GRAPH` when you select the local graph.

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
GRAPH=graphify-out/shared/graph.json
export GRAPHIFY_NO_AUTO_REFRESH=1
built=$(jq -r '.built_at_commit // empty' "$GRAPH")
if [ -z "$built" ] || ! git cat-file -e "$built^{commit}" 2>/dev/null; then echo 不明
elif [ "$built" = "$(git rev-parse HEAD)" ]; then echo 一致
elif git merge-base --is-ancestor "$built" HEAD; then echo 古い
elif git merge-base --is-ancestor HEAD "$built"; then echo 先行
else echo 分岐; fi
```

Report the graph path, `built_at_commit`, HEAD, and the resulting status. The affected wrapper
also reports the five statuses. For `古い`, inspect the relevant changes since the recorded commit.
For `先行`, `分岐`, or `不明`, qualify the result and verify the missing scope directly.
Uncommitted edits are outside this check. For a shared document result, also check
`semanticCommit` in `graphify-out/shared/provenance.json`.

## 3. Query the selected graph

| Question | Command |
| --- | --- |
| Callers or impact by symbol | `node .claude/scripts/graph-affected.ts <symbol> --depth 2 --graph "$GRAPH"` |
| Callers or impact by node ID | `"$GRAPHIFY" affected <id> --depth 2 --graph "$GRAPH"` |
| Related code or documents | `sh .codex/scripts/make-ai.sh graphify-query Q='<terms>' GRAPH="$GRAPH"` |
| Path between nodes | `"$GRAPHIFY" path "<A>" "<B>" --graph "$GRAPH"` |
| Details about one node | `"$GRAPHIFY" explain "<node>" --graph "$GRAPH"` |

The Codex wrapper runs the output-producing `make graphify-query` target with the selected graph.
Use two to four specific search terms and check that the start nodes match the question.
Narrow a truncated query instead of increasing its budget. If a name is ambiguous, resolve the
node IDs and use direct `affected`, `path`, or `explain`. Query the interface and the concrete
implementation for method callers. Retry a missing directed path with `--undirected` before
drawing a conclusion.

Keep `GRAPHIFY_NO_AUTO_REFRESH=1` set before direct invocations. Use only structural commands here.
Extraction, labeling, and other model-calling commands require a separate user request.

## 4. Verify from sources

Open the files at the returned locations and cite those sources in the answer. Guessed or
ambiguous edges are leads. Confirm claims such as 「使われていない」 or 「ここだけ」 with `rg`
and by checking the relevant interfaces, implementations, or registration sites. When a graph
is missing or stale, report the search coverage and the part you could not verify.
