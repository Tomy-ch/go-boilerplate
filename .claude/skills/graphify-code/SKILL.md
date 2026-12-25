---
name: graphify-code
description: >-
  Ask this repository's knowledge graph a structural question and get back file locations to open — who calls a symbol, what breaks if it changes, how two pieces connect, which document or code sits near a concept you cannot name — with the graph's freshness checked and stated first. Use it whenever text search cannot settle the question: planning a change whose blast radius is unknown, backing an 「〜だけが使っている」 claim, or looking for a precedent or a governing document that shares no words with your question — 「影響範囲を調べて」「どこから呼ばれてる？」「この 2 つはどう繋がってる？」「グラフで調べて」「グラフは新しい？」. Needs the pinned Graphify build and a local or shared graph; says what is missing when either is absent. Read-only: it never installs, extracts, or calls a model. Do NOT use it to answer a question about how the repository works end to end (`repo-truth`, which calls on this), to find a string or symbol whose name you already know (`rg`), or to build the graph or extract documents (upstream's `graphify` skill and `.makefiles/README.md`).
argument-hint: '<symbol | question> [--graph=local|shared]'
---

# Graphify Code

Turn a structural question into a short list of places to open, and say how far the graph behind that
list can be trusted.

A Japanese reference translation lives at `SKILL.ja.md` in this directory (for human reference only;
not loaded as a skill).

## Contract

| | |
| --- | --- |
| **Owns** | グラフの選択、版と鮮度の確認、命令の使い分け、結果の読み方の限界 |
| **Never** | グラフの結果を根拠として引用する / 道具を入れる・入れ直す / モデルを呼ぶ命令を実行する |
| **Starts when** | テキスト検索では決まらない、構造についての問いがあるとき |
| **Stops when** | 開くべきファイルと鮮度を示したとき。中身の解釈は呼び出し元が持つ |

Why the graph is standard equipment, and what it excludes: `.claude/README.md`. How the shared graph
is published and which branch it comes from: `.makefiles/README.md`. This skill does not restate
either.

## Step 1 — Check the build

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
"$GRAPHIFY" --version
sed -n 's/^graphifyy.*==//p' python/graphify.in
```

Compare the two versions. The build is installed per machine and nothing updates it when the pin
moves, so a mismatch is common and silent.

- **Same** — continue.
- **Different** — report both versions, name `make graphify-install` as the command that installs the
  pinned one, and continue with the other commands in Step 4. Run it only when the user asks.
  `make graphify-query` refuses to run, and calling the old build directly is not a substitute:
  compared on one graph, 0.9.40 and 0.9.130 returned the same nodes from `affected`, but only about
  half of the results of `query` overlapped.
- **Missing** — report it, name `make graphify-install` as the command that installs it, and stop.
  Run it only when the user asks: `AGENTS.md`, *Installing Things*.

## Step 2 — Choose the graph

| Graph | Path | Choose it when |
| --- | --- | --- |
| Local | `graphify-out/graph.json` | it exists and covers the change you are asking about |
| Shared | `graphify-out/shared/graph.json` | there is no local graph, or you need the documents' meaning: only the shared one carries the extracted semantics unless you ran an extraction here |

Set the variables, with `GRAPH` as the path you chose. The last one stops the CLI from rewriting an
outdated `graphify` skill in the home directory. **Repeat these three lines at the top of every
shell call that uses them**: variables do not survive from one call to the next, and an empty `GRAPH`
makes Step 3 answer 不明 for a graph that is fine.

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
GRAPH=graphify-out/shared/graph.json
export GRAPHIFY_NO_AUTO_REFRESH=1
```

Fetch the shared graph with `make ai-graphify-fetch` when it is missing, or once when Step 3 reports
anything but 一致. Once is enough: on a branch with its own commits it stays 古い however often you
fetch. The command follows the open pull request or the upstream of the current branch. A new branch
cut with `--no-track` has neither, so the command stops; name the branch yourself:

```bash
make ai-graphify-fetch GRAPHIFY_BRANCH="$(make -s base-branch)"
```

Use the branch this work was cut from, which is not always the latest release line. The `ai-` form
prints nothing on success, so read the branch that was fetched with
`jq -r .branch graphify-out/shared/provenance.json`.

**Pass the graph to every command**, as `GRAPH="$GRAPH"` to `make graphify-query` and as
`--graph "$GRAPH"` to the others. Without it the CLI reads the local path, while the make target and
the wrapper fall back to the shared one, so two commands in one investigation can answer from different
graphs.

## Step 3 — State the freshness

```bash
built=$(jq -r '.built_at_commit // empty' "$GRAPH")
if [ -z "$built" ] || ! git cat-file -e "$built^{commit}" 2>/dev/null; then echo 不明
elif [ "$built" = "$(git rev-parse HEAD)" ]; then echo 一致
elif git merge-base --is-ancestor "$built" HEAD; then echo 古い
elif git merge-base --is-ancestor HEAD "$built"; then echo 先行
else echo 分岐; fi
```

| Value | Meaning | What to do |
| --- | --- | --- |
| 一致 | built from HEAD | use it |
| 古い | built from an ancestor of HEAD | read the code for anything `git diff --stat "$built" HEAD` touches |
| 先行 | HEAD is an ancestor of the graph | it holds changes you do not have; take the base in, or rebuild locally |
| 分岐 | neither contains the other | both sides differ; rebuild locally |
| 不明 | the graph names no commit, or this clone does not have it | if `$built` is set, run `git fetch origin` and check again; if it is empty, use another graph or rebuild locally |

Two things this value does not tell you:

- **Uncommitted work is never in the comparison.** For a small diff `rg` is cheaper than rebuilding;
  otherwise run `make ai-graphify-update`, which starts a container.
- **Documents age separately.** In a shared graph, `semanticCommit` in
  `graphify-out/shared/provenance.json` is the commit whose documents were extracted, and it is
  usually older than `built_at_commit`. Check it when a document node led you to the answer. `null`
  means that no document extraction is confirmed.

## Step 4 — Ask

| Question | Command |
| --- | --- |
| Who calls this, what breaks if it changes | `node .claude/scripts/graph-affected.ts <symbol> --depth 2 --graph "$GRAPH"` |
| The same, for a node id | `"$GRAPHIFY" affected <id> --depth 2 --graph "$GRAPH"` |
| What sits near this concept | `make graphify-query Q='<terms>' GRAPH="$GRAPH"` |
| How two nodes connect | `"$GRAPHIFY" path "<A>" "<B>" --graph "$GRAPH"` |
| What one node is | `"$GRAPHIFY" explain "<node>" --graph "$GRAPH"` |

- **Ask about the interface as well as the implementation.** A caller here usually holds an
  interface, and the graph attaches the call to the interface's method. Asked about the
  implementation alone, `affected` returns its tests or nothing at all, which reads as "unused".
  Find the ids, then ask each. The path tells them apart: the interface sits in `internal/domain/` or
  `internal/usecase/`, the implementation in `internal/infrastructure/`.

  ```bash
  jq -r '.nodes[] | select((.label // "") | test("^\\.?<Method>\\(")) | [.id, .source_file] | @tsv' "$GRAPH"
  ```

- **When a name is ambiguous, move to the id form.** The wrapper lists the candidate ids but matches
  labels only, so passing one back to it finds nothing.
- **Call `make graphify-query` without the `ai-` prefix.** Its output is the answer, and the prefix
  hides it. A question that matches nothing exits non-zero, which is not a broken tool.
- **Give `query` terms, not a sentence.** It starts from the nodes whose names match your words. A
  sentence contributes common words that match unrelated headings. Read `Start:` in the output first: if
  those nodes are not about your question, do not read on. Rephrase once with two to four specific
  words. If it misses again, find one identifier with `rg` and ask `affected` about that.
- **Read the truncation warning.** The budget cuts any broad result on a repository this
  size. `make graphify-query` has no option to raise it, so narrow the terms instead.
- **`path` follows the direction of the edges.** When it finds nothing, repeat it with `--undirected`
  before you say the two are not connected.
- **Distrust a `path` that warns about an ambiguous match.** It picked one candidate for you. Repeat
  it with ids.
- **Skip `god-nodes`.** `.claude/README.md` says why.
- **Do not run what calls a model**: `extract`, `label`, `add`, `cluster-only` without `--no-label`,
  `--wiki`, `--mode deep`. They send content off the machine and need the user's own request. For a
  command that is not in the table above, read `--help` first.

## Step 5 — Read what it points at

**The graph is how you reached a file, never the evidence.** Open each file your answer rests on and
cite that file. A line seen only in the output of `rg` or the graph counts as not opened. A relation
marked `INFERRED` or `AMBIGUOUS` was guessed, so the file may not say it at all. `query`, `path` and
`explain` print that mark; `affected` does not, so its output gives no hint of which relations were
guessed.

**A missing edge is not proof of absence.** Before writing 「使われていない」 or 「ここだけ」, confirm it
with `rg` over the symbol, generated code and wiring included. Say which of the two each half of the
claim rests on.

## Output

Answer in Japanese, in this shape. Skip a line only when it says so.

```text
グラフ: <手元 | 共有（公開元のブランチ）> / 鮮度: <一致 | 古い | 先行 | 分岐 | 不明>（生成元 <短い SHA>、HEAD <短い SHA>）
文書の抽出元: <短い SHA | 確認できない>（グラフの文書のノードから場所を見つけたときだけ）
版: <手元> / 宣言 <版>（違うときだけ）
見つけた場所: <問いごとに分けて、path と関係。開いて確かめたものと、まだのものを分ける>
rg での照合: <範囲と結果。「無い」「だけ」と言うときは必須>
届いていない範囲: <未 commit の変更、古い部分、引けなかった問い。無ければ「無し」>
```

When another skill called this one, return the same facts to it and let it write the answer.

## Checklist

- [ ] Versions compared; a mismatch or a missing build reported, nothing installed.
- [ ] `GRAPHIFY`, `GRAPH` and `GRAPHIFY_NO_AUTO_REFRESH` set in every shell call. One graph chosen, fetched if missing or (once) if not 一致, and passed to every command.
- [ ] Freshness stated as one of the five values.
- [ ] Interface and implementation both asked when the symbol is a method.
- [ ] Every cited file opened; every claim of absence checked with `rg`.
- [ ] No command that calls a model was run.
