> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# Cluster Bootstrap

複数のセッションを 1 つのクラスタとして動かすときの入口。クラスタを立ち上げ、各窓に次に読むスキルを渡し、最後に畳む。日々の回し方はここに無い。統括は `/cluster-lead`、worker は `/cluster-worker` が持つ。`AGENTS.md`・ADR・他のスキルが持つ規則は、指すだけで再掲しない。

利用者に見せるものと、窓どうしのメッセージは、すべて日本語で書く。

## Contract

| | |
| --- | --- |
| **Owns** | worker の数と名前、worktree、最初の指示、所有者の常設の答え、窓どうしの連絡の仕方、統括の台帳の開設、畳む手順 |
| **Never** | 最初の回より後の割り当て（`/cluster-lead`）/ 実装（`/cluster-worker`）/ 所有者の主 checkout での branch の切り替え |
| **Starts when** | クラスタの立ち上げ・増員・減員・終了を頼まれたとき |
| **Stops when** | 畳むときに答えていない窓がある。全窓が答えるまで何も外さない |

## 誰が何を持つか

| 担当 | 持つもの |
| --- | --- |
| 所有者（人） | 方針・アーキテクチャ・ドメインの決定、`permissions.deny` にあるもの全部（タグ、リリース線と hotfix 線、branch の削除、リポジトリ設定）、Development サイドバーの手動リンク、常設の答え（§2） |
| 統括 | 割り当て、所有者が委ねた範囲の計画の承認、所有者へ上げるかの一次判断、merge の列、台帳、ノウハウの回収 |
| worker | 実装、テスト、レビューの手配、commit、自分の feature branch と PR、実行時検証、CI の追いかけ、base の取り込み |

## どの窓が、いつ、何を読むか

| 窓 | 最初 | その後 |
| --- | --- | --- |
| 統括 | このスキル | 立ち上げが済んだら `/cluster-lead`。`/compact` のたびに読み直す |
| worker | 作業の前に `/cluster-worker` | `/cluster-worker` が示す流れの中で、各段を持つスキル（`/impl-issue`・`/commit`・`/submit-pr` など）。`/compact` のたびに `/cluster-worker` を読み直す |

スキルを読まずに動き出した窓は、単独の窓の既定（所有者に訊く、merge まで進む）に戻る。クラスタではどちらも誤りになる。

## 1. 立ち上げ

### 1.1 数と名前

- **本当に並行で進められる作業の流れを数える。** 同じファイルや仕組みを触る作業は 1 つの窓に束ねる（`cluster-lead` §2）。多すぎる窓は待機し、少なすぎると直列になる。
- **DB スロットが上限になる。** DB を触る worker は 1 つずつ持つ。プールの大きさは `docs/maintenance/db-worktree-pool.md`、使用中の数は `make ai-slot-status`（ログを読む）で分かる。
- **負荷の帯も動く。** 帯は動いている窓ではなく、ホスト上の worktree の数で決まる（`repo-ops` §19）。手元で gate を回すと約束する前に `make load-status` を読む。
- 統括の注意力（merge の列と合図）も上限になる。
- 名前は「統括」と「worker1」「worker2」…。worktree には窓の名前を付ける。
- **最初の割り当てはここで決める。** 最初の指示に要るためで、決め方は `cluster-lead` §2。既存の PR や issue が対象なら、先に一覧を所有者に見せ、自動で作られた PR（`auto/*`、Dependabot）を含むかを訊く。

### 1.2 worktree

統括も自分の worktree で動く。主 checkout は所有者の作業場所である。この窓が worktree にいなければ、先に統括の worktree を作り、所有者にそこで統括の窓を `/cluster-bootstrap` から始めてもらい、残りの立ち上げはその窓で行う。ここで集めた答えは、この窓に取り残されるためである。worker の worktree は、活きたリリース線の先頭に detached で置く。branch は、割り当てを受けた worker が切る（`cluster-worker` §2）。

```sh
ROOT=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git fetch origin "$BASE"
git worktree add --detach "$ROOT.worktrees/<name>" "origin/$BASE"
```

- **hotfix の間は、base を所有者に訊く。** リゾルバは hotfix の線を返さない（`AGENTS.md` の *Git Rules for AI Agents*）。
- **既存の PR の続きには、新しい detached の worktree を渡さない。** `git worktree list` でその branch を探す。git は同じ branch の二重の checkout を拒み、計画と run record はその branch を持つ worktree の `tmp/` にある。持っている worktree があれば、それを worker の worktree にする。それが主 checkout か、別のセッションが使用中の worktree なら、branch を空けてもらうよう所有者に頼む。どこにも無ければ、`git fetch origin <branch>` の後に `git worktree add "$ROOT.worktrees/<name>" <branch>` で作る。
- ここでは DB スロットを取らない。worker が、DB を使う最初のコマンドの直前に取る（`impl-issue` Step 2）。

### 1.3 台帳を開く

統括は、自分の worktree の `tmp/cluster/ledger.md` を 1 つ持ち、時刻つきで追記する。実行ごとの状態は、ignore された `tmp/` に置く（ADR-0009 (long-running-agent-state)）。

| 節 | 中身 |
| --- | --- |
| 担当 | 窓、worktree、branch、issue と PR、状態 |
| 常設の答え | 所有者が答えた §2 の行の原文 |
| 合図 | 窓、待っている出来事、その後に始めること |
| 決定 | 決めたことと、その出どころ |
| 未決 | 所有者の答えを待つ問いと、それが止めているもの |
| 所有者の段 | 所有者に渡した手作業と、その結果 |

### 1.4 常設の答えを訊く

§2 で **常設の答え** とした行を、`AskUserQuestion` で所有者に訊く。ほかの行は訊かない。1 回に 4 問までなので、主題ごとに束ねる（計画・レビュー・merge・close / branch と commit / PR / レビューの範囲・コメント・base の取り込み・解放）。各問には、どの行を含むかを正確に並べる。選択肢は、表の候補、「毎回聞く」、表に代案があればその代案とする。**行と、選ばれた選択肢の全文**を、所有者が足した言葉とともに記録する。「推奨」だけでは、別の窓に貼ったときに意味が通らない。答えの無い行は常設の答えではない。その問いは、出るたびに所有者へ上げる。

### 1.5 窓を起動し、最初の指示を渡す

**所有者が、各窓をその worktree の直下で起動し、`/rename` で名前を付け、指示を貼る。** これは形だけの手順ではない。別のセッションからのメッセージに利用者の権限は無いので、統括が伝えただけの常設の答えは何も許可しない。所有者が貼れば、所有者自身の指示になる。統括は worker ごとに次の 1 ブロックを用意し、その上に worktree のパスを書く。

```text
/cluster-worker
宛先: worker<N>
担当: <issue の URL か作業> / worktree: <パス> / ベース: <線>
前の作業の記録: <計画と run record のパスと、承認済みかどうか。新規なら「無し」>
進め方: <impl-issue の review / issue / flow / plan の各モード | 既存 PR の仕上げ（review / issue / flow のモード） | トリアージだけ>
所有者の常設の答え: <§2 のうち所有者が答えた行を原文で。無ければ「無し」>
この窓だけの指示: <無ければ「無し」>
報告先: 統括
```

その後の割り当ては、統括からのメッセージで送ってよい。**常設の答えの変更と追加は送れない。** 所有者が関係する窓ごとに貼り、統括は台帳を直す。

### 1.6 窓どうしの連絡

- Claude Code のセッション間のメッセージを使う。先に生きているセッションの一覧で名前を確かめ、返事は受けたメッセージの `from` に宛てる。
- 1 行目で要件が分かるように書く。worker から統括へは「#<PR か issue>（worker<N>）: <要件>」。
- 届かないときは、所有者にその窓へ貼ってもらう。
- **セッションの名前や ID を、PR・issue・commit・文書に書かない。** 例外は、ハーネス自身が求める帰属の行だけ。

立ち上げが済んだら `/cluster-lead` を読む。

## 2. 所有者の常設の答え

いくつかのスキルと `AGENTS.md` は、決まった場面で利用者に訊く。worker の窓で訊くと、問いは 1 つずつ別々に所有者へ届き、答えが出るまで窓が止まる。クラスタでは所有者が一度だけ答え、その答えを最初の指示に載せる。**規則は変わらない。変わるのは、いつ答えるかだけである。**

- **常設の答え**: 1.4 で所有者に訊く。表の候補が、推奨として出す内容である。
- **統括**: worker が統括に訊き、統括の答えで進む。
- **所有者**: 常設の答えが当てはまりそうに見えても、必ず統括を通して所有者へ上げる。

| 場所 | 問い | クラスタでの扱い |
| --- | --- | --- |
| `impl-issue` Step 0 | 4 つのモードと、大量に起票する前の件数の確認 | 統括（モードは最初の指示で） |
| `impl-issue` Step 2 | どの作業の再開かが曖昧 | 統括 |
| `impl-issue` Step 2 | 指示が別のリリース線を名指している、hotfix が開いている | 所有者 |
| `impl-issue` Step 3 | 計画の承認 | 常設の答え: 全ファイルが *AI Modification Scope* の既定のディレクトリに収まり、設計に関する未決の指摘が無い計画は、統括が承認する。それ以外は所有者 |
| `impl-issue` Step 4 | Halt のトリップワイヤ | 所有者 |
| `impl-issue` Step 7、`submit-pr` Step 1 | どのレビューを走らせるか | 常設の答え: push の前に `/impl-review` と `/test-review` の両方。（代案: worker の見積もりを見て、統括がスキルごとに選ぶ） |
| `impl-issue` Step 7 | 設計を変える直し | 所有者 |
| `impl-issue` の *Seams* | PR の継ぎ目で圧縮するか | 訊かない。run record を書いて続ける（`cluster-worker` §8） |
| `impl-issue` Step 8 | 実行時検証ができない。merge を待つか、integration test を足すか | 統括 |
| `impl-issue` Step 8 | merge そのもの | 常設の答え: worker は「merge 可」で止まり、統括が `cluster-lead` §4 を通して merge する |
| `impl-issue` Step 9 | merge の後も開いている issue の close | 常設の答え: 報告の判定が完了なら、統括が閉じる |
| `impl-issue` Step 2 | DB スロットと worktree の解放 | 常設の答え: 畳むとき（§4）に、PR が merge 済みで記録を写し終えていれば行う |
| `commit` Step 1 | この branch の PR が merge 済み | 常設の答え: 活きたリリース線から新しい branch を切る |
| `commit` Step 4 | 分け方 | 常設の答え: worker の分け方で commit する |
| `commit` Step 5、Step 6 | commit の巻き戻し、hook が追跡ファイルを書き換えた | 統括 |
| `submit-pr` Step 2 | 新しい PR の base | 常設の答え: 活きたリリース線。hotfix の間を除く |
| `submit-pr` Step 2 | この branch の PR が merge 済みか close 済み | 統括 |
| `submit-pr` Step 5 | 題、本文、PR の作成、その PR への追加の push | 常設の答え: worker が自分の feature branch で行う |
| `submit-pr` Step 5 | draft にするか、draft の解除 | 常設の答え: draft にせず開く。draft なら「merge 可」の前に解除する |
| `submit-pr` Step 5 | issue の紐付けと、それによる自動 close | 常設の答え: 受入条件の証拠がすべて揃った issue だけ紐付ける。それ以外は参照だけ |
| `submit-pr` Step 7 | 承認の後に、範囲か自動 close の効果が変わった | 統括 |
| `submit-pr` Step 7 | Development サイドバーの手動リンク | 所有者（API の経路が無い） |
| `submit-pr` Step 9 | PR の後のレビュー | 常設の答え: 走らせない。レビューは push の前に済んでいる |
| `impl-review` Step 0 | 範囲と reviewer のモデル | 常設の答え: PR の base との差分。モデルはスキルの自動選択 |
| `impl-review` | 下位の指摘が、上位の指摘より急ぎに見える | 統括。両方を見せる |
| `impl-review` Step 4 | 破壊的な実行時の確認 | 所有者 |
| `impl-review` Step 6 | 指摘の PR への投稿 | 常設の答え: `--no-comment`。記録は PR 本文に書く |
| `test-review` First Step | 範囲 | 常設の答え: PR の base との差分 |
| `settle-comments` Step 0 | 範囲と適用の形 | 常設の答え: PR の base との差分で変わったファイルに `--apply`。報告だけになった移設は統括へ |
| `resolve-merge` Step 6 | 全部解けた merge の commit と push | 常設の答え: worker 自身の feature branch なら行う |
| `AGENTS.md` の *Conflicting Authority* | 2 つの権威が食い違う、規則を越えた前例がある | 毎回、所有者 |
| `AGENTS.md` の *Git Rules for AI Agents* | amend の後の push、rebase・squash・force push、他リポジトリへの素のリンク | 毎回、所有者 |
| `AGENTS.md` の *Installing Things* | install 全般 | 所有者 |

- 常設の答えは、それが与えられたクラスタの中でだけ効く。**クラスタの外の単独の窓は、元のスキルのとおりに訊く。**
- 表に無い問いは統括へ出し、所有者へ上げるかは統括が決める（`cluster-lead` §3）。

## 3. 増員と減員

- **増員**: 足す窓について 1.2 と 1.5 を繰り返し、台帳に行を足す。
- **減員**: 途中の作業を別の窓へ渡すか、PR の状態を台帳に書いてから、その窓について §4 を行う。

## 4. 畳む

worktree を外すと、ignore された `tmp/`（計画、run record、レビューの出力）も消え、戻す手段は無い。自分の PR がずっと前に merge された worktree にも、別の作業の記録が残っていることがある。

1. **生きている全窓に訊く。** 作業中でも待機中でも、外す worktree の一覧を見せ、残すものがあるかを訊く。**全窓が答えるまで、何も外さない。**
2. 同じ回でノウハウも集める（`cluster-lead` §9）。窓が閉じると失われる。
3. 各 worker に片付けを指示する（`cluster-worker` §9）。**worker が自分の worktree を外す。** `make ai-slot-release` は、外す worktree の中で走らせる必要があるためである。よそから引き継いだ作業の元の worktree には窓が無いので、所有者に一覧で渡す。
4. 解放の常設の答えが無ければ、手順 3 の前で止め、代わりに一覧を所有者へ渡す。
5. 台帳の行を、時刻を書いて閉じる。branch の削除と窓を閉じるのは所有者である。branch の削除はエージェントに禁止されている。

統括の worktree は最後にする。台帳の未決を所有者に渡してからにする。

## Definition of Done

- 各 worker に worktree と、所有者が貼った指示があり、各窓が次のスキルを知っている。
- 台帳に各節があり、常設の答えが原文で入っている。
- 外した worktree ごとに、全窓の答え、記録の写し、worker の報告が揃っている。
