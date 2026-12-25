> このファイルは `SKILL.md`（正本 / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。
> 直接編集せず、`SKILL.md` を直してから同期してください。

# Graphify Code

構造についての問いを、開くべき場所の短い一覧に変え、その一覧の元になったグラフをどこまで信頼できるかを述べる。

日本語の参考訳は同じディレクトリの `SKILL.ja.md` にある（人が読むためのもので、スキルとしては読み込まれない）。

## 契約

| | |
| --- | --- |
| **持つもの** | グラフの選択、版と鮮度の確認、命令の使い分け、結果の読み方の限界 |
| **しないこと** | グラフの結果を根拠として引用する / 道具を入れる・入れ直す / モデルを呼ぶ命令を実行する |
| **始まるとき** | テキスト検索では決まらない、構造についての問いがあるとき |
| **終わるとき** | 開くべきファイルと鮮度を示したとき。中身の解釈は呼び出し元が持つ |

グラフを標準の道具にしている理由と、グラフから除いているもの: `.claude/README.md`。共有グラフの公開のしかたと、
どのブランチのものか: `.makefiles/README.md`。このスキルはどちらも書き写さない。

## Step 1 — 版を確かめる

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
"$GRAPHIFY" --version
sed -n 's/^graphifyy.*==//p' python/graphify.in
```

2 つの版を比べる。道具はマシンごとに入り、固定版が動いても誰も更新しない。そのため版の違いはよく起こり、
何も知らせてくれない。

- **同じ** — 続ける。
- **違う** — 両方の版を報告し、固定版を入れる命令として `make graphify-install` を示し、Step 4 のほかの命令で続ける。入れるのはユーザーが頼んだときだけ。`make graphify-query` は実行を拒む。古い版を直接呼んでも代わりには
  ならない。同じグラフで 0.9.40 と 0.9.130 を比べたところ、`affected` が返すノードは同じだったが、`query` の
  結果は半分ほどしか重ならなかった。
- **無い** — そう報告し、入れるための命令として `make graphify-install` を示して止まる。
  実行するのはユーザーが頼んだときだけ: `AGENTS.md` の *Installing Things*。

## Step 2 — グラフを選ぶ

| グラフ | パス | 選ぶとき |
| --- | --- | --- |
| 手元 | `graphify-out/graph.json` | 存在し、問いの対象の変更を含んでいるとき |
| 共有 | `graphify-out/shared/graph.json` | 手元のグラフが無いとき、または文書の意味が要るとき。ここで抽出を実行していない限り、抽出した意味を持つのは共有のほうだけ |

次の変数を設定する。`GRAPH` には選んだパスを入れる。最後の 1 つは、ホームにある版の古い `graphify` スキルを
CLI が書き換えるのを止める。**使うシェル呼び出しのたびに、先頭でこの 3 行を
繰り返す。** 変数は次の呼び出しへ引き継がれない。`GRAPH` が空だと、問題の無いグラフでも Step 3 は 不明 と答える。

```bash
GRAPHIFY="${XDG_CACHE_HOME:-$HOME/.cache}/go-boilerplate/graphify/bin/graphify"
GRAPH=graphify-out/shared/graph.json
export GRAPHIFY_NO_AUTO_REFRESH=1
```

共有グラフは、無いとき、または Step 3 が 一致 以外を示したときに 1 回だけ、`make ai-graphify-fetch` で取得する。
1 回で足りる。自分の commit があるブランチでは、何度取得しても 古い のままである。この命令は、開いている
プルリクエストか、現在のブランチの upstream をたどる。`--no-track` で切った新しいブランチにはどちらも無いので、
命令は止まる。そのときはブランチを自分で指定する:

```bash
make ai-graphify-fetch GRAPHIFY_BRANCH="$(make -s base-branch)"
```

指定するのは、この作業を切り出したブランチである。最新のリリース線とは限らない。`ai-` の形は成功すると何も
出さないので、取得したブランチは `jq -r .branch graphify-out/shared/provenance.json` で読む。

**すべての命令にグラフを渡す。** `make graphify-query` には `GRAPH="$GRAPH"`、ほかには `--graph "$GRAPH"` で
渡す。渡さないと、CLI は手元のパスを読み、make の target とラッパーは共有のほうへ切り替わる。1 つの調査の中で、2 つの命令が別々のグラフから答えることになる。

## Step 3 — 鮮度を述べる

```bash
built=$(jq -r '.built_at_commit // empty' "$GRAPH")
if [ -z "$built" ] || ! git cat-file -e "$built^{commit}" 2>/dev/null; then echo 不明
elif [ "$built" = "$(git rev-parse HEAD)" ]; then echo 一致
elif git merge-base --is-ancestor "$built" HEAD; then echo 古い
elif git merge-base --is-ancestor HEAD "$built"; then echo 先行
else echo 分岐; fi
```

| 値 | 意味 | すること |
| --- | --- | --- |
| 一致 | HEAD から作られた | そのまま使う |
| 古い | HEAD の祖先から作られた | `git diff --stat "$built" HEAD` に出るものはコードを読む |
| 先行 | HEAD がグラフの祖先である | 手元に無い変更を含む。ベースを取り込むか、手元で作り直す |
| 分岐 | どちらも相手を含まない | 両側が違う。手元で作り直す |
| 不明 | グラフに commit が書かれていない、またはその commit がこの clone に無い | `$built` に値があれば `git fetch origin` を実行して、もう一度確かめる。空なら、別のグラフを使うか手元で作り直す |

この値からは分からないことが 2 つある:

- **未 commit の作業は、比較に決して入らない。** 小さな差分なら、作り直すより `rg` のほうが安い。そうでなければ
  `make ai-graphify-update` を実行する。これはコンテナを起動する。
- **文書は別に古くなる。** 共有グラフでは、`graphify-out/shared/provenance.json` の `semanticCommit` が、文書を
  抽出した commit である。たいてい `built_at_commit` より古い。文書のノードから答えに着いたときに確かめる。
  `null` は、文書の抽出を確認できていないことを表す。

## Step 4 — 問う

| 問い | 命令 |
| --- | --- |
| 誰が呼んでいるか、変えると何が壊れるか | `node .claude/scripts/graph-affected.ts <symbol> --depth 2 --graph "$GRAPH"` |
| 同じことを、ノードの id で | `"$GRAPHIFY" affected <id> --depth 2 --graph "$GRAPH"` |
| この概念の近くに何があるか | `make graphify-query Q='<terms>' GRAPH="$GRAPH"` |
| 2 つのノードがどう繋がるか | `"$GRAPHIFY" path "<A>" "<B>" --graph "$GRAPH"` |
| 1 つのノードが何か | `"$GRAPHIFY" explain "<node>" --graph "$GRAPH"` |

- **実装だけでなく、interface についても問う。** ここの呼び出し元はたいてい interface を持っていて、グラフは
  呼び出しを interface のメソッドに付ける。実装だけを問うと、`affected` が返すのはテストだけか、何も無いかで、
  「使われていない」と読めてしまう。id を見つけて、それぞれに問う。どちらかはパスで分かる。interface は
  `internal/domain/` か `internal/usecase/` に、実装は `internal/infrastructure/` にある。

  ```bash
  jq -r '.nodes[] | select((.label // "") | test("^\\.?<Method>\\(")) | [.id, .source_file] | @tsv' "$GRAPH"
  ```

- **名前が複数に当たったら、id の形に移る。** ラッパーは候補の id を並べるが、照合するのは label だけなので、
  その id をラッパーに渡しても何も見つからない。
- **`make graphify-query` は `ai-` を付けずに呼ぶ。** 出力そのものが答えで、付けると見えなくなる。何にも一致
  しない問いは 0 以外で終わるが、道具が壊れたわけではない。
- **`query` には文でなく語を渡す。** 名前が語に一致したノードから始まるためである。文にすると、ありふれた語が
  無関係な見出しに当たる。まず出力の `Start:` を読む。そのノードが問いと関係なければ、先を読まない。具体的な語
  2〜4 個で 1 回だけ言い換える。それも外れたら、`rg` で識別子を 1 つ見つけ、それを `affected` に問う。
- **切り詰めの警告を読む。** この規模のリポジトリでは、範囲の広い結果は budget で切られる。
  `make graphify-query` に budget を増やす指定は無いので、語を絞る。
- **`path` はエッジの向きに従う。** 何も見つからないときは、`--undirected` を付けてやり直してから、
  2 つが繋がっていないと言う。
- **一致があいまいだと警告した `path` を信用しない。** 候補の 1 つを勝手に選んでいる。id でやり直す。
- **`god-nodes` は使わない。** 理由は `.claude/README.md` にある。
- **モデルを呼ぶものは実行しない**: `extract`、`label`、`add`、`--no-label` の無い `cluster-only`、`--wiki`、
  `--mode deep`。内容をマシンの外へ送るので、ユーザー自身の依頼が要る。上の表に無い命令は、先に `--help` を読む。

## Step 5 — 指された先を読む

**グラフはファイルに着くための道であり、根拠ではない。** 答えが依るファイルはすべて開き、そのファイルを引用する。
`rg` やグラフの出力で見ただけの行は、開いていないものとして扱う。`INFERRED` や `AMBIGUOUS` の付いた関係は推測なので、
ファイルにはまったく書かれていないかもしれない。この印を出すのは `query`、`path`、`explain` で、`affected` は出さない。
`affected` の出力からは、どの関係が推測かは分からない。

**エッジが無いことは、存在しないことの証明ではない。** 「使われていない」「ここだけ」と書く前に、そのシンボルを
`rg` で確かめる。生成コードと結線も範囲に含める。主張のそれぞれの半分が、どちらに依っているかを述べる。

## 出力

日本語で、次の形で答える。行を省くのは、その行に省いてよいと書いてあるときだけにする。

```text
グラフ: <手元 | 共有（公開元のブランチ）> / 鮮度: <一致 | 古い | 先行 | 分岐 | 不明>（生成元 <短い SHA>、HEAD <短い SHA>）
文書の抽出元: <短い SHA | 確認できない>（グラフの文書のノードから場所を見つけたときだけ）
版: <手元> / 宣言 <版>（違うときだけ）
見つけた場所: <問いごとに分けて、path と関係。開いて確かめたものと、まだのものを分ける>
rg での照合: <範囲と結果。「無い」「だけ」と言うときは必須>
届いていない範囲: <未 commit の変更、古い部分、引けなかった問い。無ければ「無し」>
```

別のスキルから呼ばれたときは、同じ事実をそのスキルへ返し、答えはそのスキルに書かせる。

## チェックリスト

- [ ] 版を比べた。違いや欠けは報告し、何も入れていない。
- [ ] `GRAPHIFY`、`GRAPH`、`GRAPHIFY_NO_AUTO_REFRESH` をシェル呼び出しのたびに設定した。グラフを 1 つ選び、無いとき、または 一致 でないとき（1 回だけ）取得し、すべての命令に渡した。
- [ ] 鮮度を 5 つの値のどれかで述べた。
- [ ] シンボルがメソッドなら、interface と実装の両方に問うた。
- [ ] 引用したファイルはすべて開いた。「無い」という主張はすべて `rg` で確かめた。
- [ ] モデルを呼ぶ命令を実行していない。
