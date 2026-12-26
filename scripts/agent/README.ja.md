# scripts/agent

AI を使う開発を支える道具。

Go の道具ではなく、シェルスクリプトや設定ファイルを相手にするテストは、このフォルダの直下に置く。

|スクリプト|説明|実行元|
|---|---|---|
|`load-band/`|`git worktree` の数からホストの負荷帯（`full` / `low` / `ci-first`）と 1 窓あたりの CPU share を解決し、レシピが `eval` できる `KEY=VALUE`（`env`）または人間向けの要約（`status`）として出力する。解決は make のパース時ではなくレシピ内で行うため、重い処理を伴わないターゲットはこのコストを払わない。置き換え前のシェルは窓数を `git worktree list \| grep -c . \|\| echo 1` で数えており、git が答えられないときに `0` と `1` の両方を出力していた。結果、比較が `integer expression expected` で失敗し、帯は黙って `full` へ縮退していた。|`make load-status` / `gate-fix` / Go の lint とテストのターゲット|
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
|`closed-loop/send/`|この clone の閉じた窓について、決定論的な観測値に、手元の Claude CLI が読解した要約と分類を添えて送る。要約が無い窓は理由を `summary_state` に記録する。`--no-summary` はモデルを呼ばない。送出先は常に、この checkout の `origin` が指すリポジトリである。`upstream` の remote、`gh` の既定のリポジトリ、`GH_REPO` では変わらない。`origin` のホストが SSH の別名なら拒む。`--dry-run` はモデルを呼ばず書き込みもせずに、送出先と観測値をプレビューする。明示的な `send.sh --preview-summary <window-id> <session-id>` は確認済みの Claude または Codex のセッション1件の抜粋を外部モデルに送り、結果を手元に表示する。|`make closed-loop-send` / SessionStart hook|
|`closed-loop/weekly/`|期間内に作られた Feedback Issue を集め、付いている分類ラベルでまとめ、頻度 / 影響 / 人の介入 / 再発でクラスタごとにスコアを付けて、レトロが着手順を持てるようにする。各 Issue の `Suggested Improvement` をクラスタの下に並べるので、議題を作るのに Issue を 1 件ずつ開かなくてよい。再発を最も重く見るのは、窓をまたいで再び現れる問題が個人の失敗ではなく基盤の問題だからである。分類が複数ある Issue は、それぞれの分類で数える。GitHub の PR の時刻から求めたマージ待ちが実装時間を超えた窓も名指しする。速く作っても短くならない待ちだからである。加えて、Feedback Issue か統合 Issue の完了を改善が着地した合図として、最新の着地から 14 日の間に同じ分類が戻ってきたかと、その後に戻ってきたかを分けて報告する。ほかの理由で閉じた Issue は別に数え、閉じた理由の無い Issue があれば報告を失敗させる。報告するのは再発であって判定ではない。保持 / 簡素化 / 撤回はレトロで決める。読むのも、`--consolidate` で書くのも、`origin` が指すリポジトリだけである。|`make closed-loop-weekly FROM=<date> TO=<date>` / 週次ワークフロー|
