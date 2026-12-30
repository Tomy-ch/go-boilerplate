> この文書は [SKILL.md](SKILL.md) を正本とする日本語訳です。単独では編集しません。

# Graphify Code

所見とグラフの鮮度は日本語で報告します。

## 1. 導入済みの版を確認する

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
"$GRAPHIFY" --version
sed -n 's/^graphifyy.*==//p' python/graphify.in
```

導入済みの版と宣言された版を比較します。バイナリがなければその旨を報告して止めます。版が違う場合は両方の版を報告します。問い合わせ用ターゲットは `python/graphify.txt` の固定版を確認し、不一致なら停止します。構造探索を直接行う場合は、版の違いを明示します。固定版を導入する `make graphify-install` は、利用者が明示的に導入を依頼したときに実行します。

## 2. グラフを選び、鮮度を確認する

ローカルの構造には `graphify-out/graph.json`、共有のリリースグラフや文書の意味情報には `graphify-out/shared/graph.json` を使います。すべてのコマンドに同じパスを渡します。共有グラフがない場合や古い場合、`make ai-graphify-fetch` は関連 PR のベースか上流ブランチの成果物を取得します。対応する参照がなければ、確認済みのベースを `GRAPHIFY_BRANCH` に渡します。取得は一度で十分です。ベースのグラフに作業ブランチの変更は入りません。

シェルを呼び出すたびに変数を設定します。ローカルのグラフを選んだ場合は `GRAPH` にそのパスを指定します。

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

グラフのパス、`built_at_commit`、HEAD、比較結果を報告します。影響範囲のラッパーも同じ5つの状態を報告します。`古い` 場合は、生成元コミット以降の関連差分を読みます。`先行`、`分岐`、`不明` の場合は結果の限界を明示し、確認できない範囲を直接調べます。未コミットの変更は比較対象に含まれません。共有グラフの文書ノードを使う場合は、`graphify-out/shared/provenance.json` の `semanticCommit` も確認します。

## 3. 選んだグラフに問い合わせる

| 問い | コマンド |
| --- | --- |
| シンボルの呼び出し元や変更の影響 | `node .claude/scripts/graph-affected.ts <symbol> --depth 2 --graph "$GRAPH"` |
| ノード ID から呼び出し元や影響を調べる | `"$GRAPHIFY" affected <id> --depth 2 --graph "$GRAPH"` |
| 関連するコードや文書 | `sh .codex/scripts/make-ai.sh graphify-query Q='<terms>' GRAPH="$GRAPH"` |
| ノード間の経路 | `"$GRAPHIFY" path "<A>" "<B>" --graph "$GRAPH"` |
| ノードの詳細 | `"$GRAPHIFY" explain "<node>" --graph "$GRAPH"` |

Codex のラッパーは、選択したグラフを使って結果を表示する `make graphify-query` を実行します。具体的な検索語を2〜4語選び、起点ノードが問いに合うことを確かめます。出力が途中で切れた場合は語を絞ります。名前が曖昧ならノード ID を求め、`affected`、`path`、`explain` を直接使います。メソッドの呼び出し元は interface と具体実装の両方を調べます。有向経路が見つからない場合は `--undirected` を付けて再確認します。

直接呼び出す前に `GRAPHIFY_NO_AUTO_REFRESH=1` を設定します。このスキルでは構造を調べる操作だけを行います。抽出、ラベル付けなどのモデル呼び出しは別途利用者の依頼が必要です。

## 4. ソースで確認する

結果が示すファイルを開き、そのソースを回答の根拠として引用します。推定や曖昧な関係は手がかりとして扱います。「使われていない」「ここだけ」という主張は `rg` と、該当する interface、実装、登録箇所の確認で裏付けます。グラフがない場合や古い場合は、調べた範囲と未確認の範囲を報告します。
