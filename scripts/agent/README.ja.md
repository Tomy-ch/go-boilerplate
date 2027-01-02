# scripts/agent

AI を使う開発を支える道具。

Go の道具ではなく、シェルスクリプトや設定ファイルを相手にするテストは、このフォルダの直下に置く。

|スクリプト|説明|実行元|
|---|---|---|
|`load-band/`|`git worktree` の数からホストの負荷帯（`full` / `low` / `ci-first`）と 1 窓あたりの CPU share を解決し、レシピが `eval` できる `KEY=VALUE`（`env`）または人間向けの要約（`status`）として出力する。解決は make のパース時ではなくレシピ内で行うため、重い処理を伴わないターゲットはこのコストを払わない。置き換え前のシェルは窓数を `git worktree list \| grep -c . \|\| echo 1` で数えており、git が答えられないときに `0` と `1` の両方を出力していた。結果、比較が `integer expression expected` で失敗し、帯は黙って `full` へ縮退していた。|`make load-status` / `gate-fix` / Go の lint とテストのターゲット|
|`plan-stage-usage/`|`impl-issue` の計画段階の記録を検査し、段階ごとに実行、起動の試行、モデル、effort を数える。`jq` のプログラムで、記録の形式は [`plan-stage-usage.md`](plan-stage-usage/plan-stage-usage.md) にある|手で実行|
|`rtk-diagnose.sh`|手元の `rtk` の設定とフックを診断する|手で実行（[`.claude/README.ja.md`](../../.claude/README.ja.md)）|

## 知識グラフ（`graphify-*`）

|スクリプト|説明|実行元|
|---|---|---|
|`graphify-share/`|worktree が使う公開済み Graphify の取得元ブランチを解決する。互換性のある最新の成功したグラフまたは再生成用の seed を取得し、グラフを Actions の出所情報と、グラフを作った Graphify の版とともにまとめる。ダウンロードは、飛ばした run と HEAD に対する鮮度を表示する。利用側は、ダウンロードしたものをローカルで生成したファイルと分けて保存する。固定版の Graphify でグラフに問う。|`make graphify-source-branch` / `make graphify-fetch` / `make graphify-query` / Graphify Sync と Extract|
|`graphify-export/`|`graphify-out/graph.json` の node-link グラフを、決定的な `nodes.json` / `edges.json` / `metadata.json` の 3 点へ変換する。ノードとエッジは安定したキーで並べ、各文書にスキーマのバージョンを付け、上流の形式が持つ属性は落とさずに残す。利用側は上流の形ではなくこの 3 点を読むので、上流の形式が変わっても直す場所は 1 か所で済む。|`make graphify-export`|
|`graphify-pending/`|各文書の現在のハッシュをマニフェストの `semantic_hash` と比べ、未処理の意味抽出を報告する。共有ワークフローは、成果物の出所情報に記録された意味抽出の基準から変更行数を測る。基準が不明なときは、変更行数を不明と報告する。除外は `.graphifyignore` に従う。|Graphify Sync と Extract / `make graphify-pending`|
|`graphify-check/`|Git に追跡された Graphify の出力を拒否する。成果物モードでは、JSON、公開するファイルの一覧、セマンティックキャッシュの名前空間、マシン固有のパスを検査する。任意の spec 検査は、抽出プロンプトをピンと比べる。|Graphify Check と Graphify の公開ワークフロー|
|`graphify-coverage/`|抽出する各サブエージェントが Read の呼び出しで受け取った行を対象の文書と比べ、1 つのサブエージェントが全行を受け取っていない文書があれば失敗する。入力は `claude-code-action` が書く実行の記録。記録には文書の本文とモデルの出力が含まれるため、出力はパス、行番号、件数、費用に限る。|`graphify-extract.yaml` / `graphify-smoke.yaml`|

## AI フィードバックループ（`closed-loop/`）

|スクリプト|説明|実行元|
|---|---|---|
|`closed-loop/`|Git の共通ディレクトリの `gbp-closed-loop/marks/` に、この clone の窓が残した打刻を読み、窓ごとのフェーズ区間・重複した打刻・数字を使う前に見るべき状態（開始の打刻が無い / 閉じられていない / 打刻が順序どおりでない）を報告する。`--transcripts` / `--codex` を渡せば、期間内のセッション記録を決定論的な数——発話数・ツール呼び出し・失敗・中断・スキル呼出——へ畳み、一度も呼ばれなかったスキルも挙げる（回数だけでは撤去の根拠にならない、という但し書き付きで）。窓とは何か、なぜ順序をタイムスタンプではなく宣言から取るのかは [ADR-0010 (development-window-as-feedback-unit)](../../docs/adr/0010-development-window-as-feedback-unit.md)。|`make closed-loop-report`|
|`closed-loop/send/`|この clone の閉じた窓について、決定論的な観測値に、手元の Claude CLI が読解した要約と分類を添えて送る。要約が無い窓は理由を `summary_state` に記録する。`--no-summary` はモデルを呼ばない。送出先は常に、この checkout の `origin` が指すリポジトリである。`upstream` の remote、`gh` の既定のリポジトリ、`GH_REPO` では変わらない。URL はこのリポジトリ自身の Git の設定に書かれたとおりに読むので、利用者の設定の `url.<base>.insteadOf` でも変わらない。`origin` が SSH の別名か `insteadOf` の短縮形なら拒む。`--dry-run` はモデルを呼ばず書き込みもせずに、送出先と観測値をプレビューする。明示的な `send.sh --preview-summary <window-id> <session-id>` は確認済みの Claude または Codex のセッション1件の抜粋を外部モデルに送り、結果を手元に表示する。フックからは何も表示しない。送出の道具をビルドできなかったことも含め、結果は git の共通ディレクトリの `gbp-closed-loop/send.log` に追記し、おおよそ新しい 200 行だけを残す。|`make closed-loop-send` / SessionStart hook|
|`closed-loop/weekly/`|期間内に作られた Feedback Issue を集め、付いている分類ラベルでまとめ、頻度 / 影響 / 人の介入 / 再発でクラスタごとにスコアを付けて、レトロが着手順を持てるようにする。各 Issue の `Suggested Improvement` をクラスタの下に並べるので、議題を作るのに Issue を 1 件ずつ開かなくてよい。再発を最も重く見るのは、窓をまたいで再び現れる問題が個人の失敗ではなく基盤の問題だからである。分類が複数ある Issue は、それぞれの分類で数える。GitHub の PR の時刻から求めたマージ待ちが実装時間を超えた窓も名指しする。速く作っても短くならない待ちだからである。加えて、Feedback Issue か統合 Issue の完了を改善が着地した合図として、最新の着地から 14 日の間に同じ分類が戻ってきたかと、その後に戻ってきたかを分けて報告する。ほかの理由で閉じた Issue は別に数え、閉じた理由の無い Issue があれば報告を失敗させる。報告するのは再発であって判定ではない。保持 / 簡素化 / 撤回はレトロで決める。読むのも、`--consolidate` で書くのも、`origin` が指すリポジトリだけである。|`make closed-loop-weekly FROM=<date> TO=<date>` / 週次ワークフロー|

### フィードバックの手動統合

リポジトリのルートで `go run ./scripts/agent/closed-loop weekly --consolidate` を実行する。
`feedback-integration` の Issue を作り、統合先へのリンクを投稿し、元の Issue を重複として閉じるのは
このモードである。統合 Issue には、元の Issue が持つ分類を 1 つ以上付ける。分類の無い観測は開いた
まま残し、一覧に出す。`feedback/*` のラベルを付けてから、同じコマンドをもう一度実行する。モデルが、
根拠の Issue に無い分類の関心を提案したときは、何も書き込まずに止まる。答えの `##` の見出しに
`sources:` の行が無いとき、渡した Issue の番号が 1 つも無いとき、`sources:` か `kinds:` の行が 2 つ以上あるときも、同じように止まる。エラーは見出しの順番を
示すので、もう一度実行して新しい答えを得る。提案された題か説明を公開
できないときも止まる。エラーは、答えの中での関心の順番と元の Issue、理由（秘密に見える、空、公開
できる形に直すと空になる）を示し、文そのものは出さない。秘密の検査は形で見分けるので、
秘密の無い文も拒むことがある。もう一度実行すると、新しい答えを得る。同じ
所で止まるなら、その元の Issue の節を直す。保存済みの計画も、再開するときに同じ
ように検査する。`pending` のままの統合先に公開できないものが 1 つでもあれば、GitHub にも計画にも書き込ま
ないので、`consolidation-v1.json` の `concern` を直す。途中で止まった計画は、同じ
コマンドをもう一度実行すると再開する。分類を記録する前に保存された計画は、`pending` のままの統合先
ごとに止まる。`consolidation-v1.json` のその統合先の `concern.kinds` に、`feedback/` を除いた分類を
足してから、もう一度実行する。通常の週次の報告は読み取りだけである。

`go run ./scripts/agent/closed-loop weekly --consolidation-status` は、GitHub に書き込まずに、保存
済みの進み具合を表示する。計画とロックは Git の共通ディレクトリの `gbp-closed-loop/` にあり、同じ
clone の worktree で共有する。計画が終わるまで、統合はその clone から実行する。

中断したコマンドがロックを残したときは、状態の表示にそのパスと PID が出る。記録されたプロセスと、
それが動かした GitHub のコマンドが止まっていることを確かめてから、ロックのファイルを消して再開する。
計画のファイルは残す。終わった書き込みを見分けるのに使う。

GitHub への書き込みの結果が分からないときは、手で再実行する前に、表示された統合先か元の Issue を
確かめる。結果の分からない作成とコメントは、操作の印と計画の内容に合うものが 1 つだけなら、再開の
ときに照合できる。印は状態の表示に出て、統合先の件名、本文、元の Issue は計画に残る。結果の分から
ない閉じる操作は、元の Issue が閉じていて参照コメントがあれば照合できる。まだ開いているなら、参照
コメントの統合先のリンクを確かめ、正しければ元の Issue を重複として閉じ、コマンドをもう一度実行して
完了を記録する。印の無い古い統合 Issue は、手で照合する候補として報告する。
