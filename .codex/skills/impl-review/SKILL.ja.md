> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# Impl Review

独立した finder と verifier による敵対的コードレビュー。finder → verifier の流れに、モック単体テストでは届かないランタイム（curl + o11y）検証を加える。既定では、verifier を通過した CONFIRMED / PLAUSIBLE の指摘を、ブランチの PR にインラインレビューコメントとして投稿する（`--no-comment` で抑止。PR が無ければローカルレポートのみ）。

## 使うとき

- commit / PR 前に、変更の独立したレビューが欲しいとき。
- 複数 layer に跨る変更で、モックテストは通るが DI / middleware / 実 DB 挙動が未検証のとき。
- バグ・認証/IDOR・レイヤ違反に絞った敵対的パスをかけたいとき。

以下には使わない:

- formatting / style — `make go-fix` / `make go-lint`
- 網羅的なレイヤ適合監査 — `arch-check`（本スキルの `architecture` lens は高シグナルな違反のみ）
- spec 検証 — `verify-spec`
- ソースコメント — 実装の無条件な最終工程として `settle-comments` が所管する。
- 修正の適用 — 本スキルはソースに対し read-only。指摘するだけで直すのはユーザー。

## 責務契約

| | |
| --- | --- |
| **所管** | 変更そのもの（`architecture` / `ddd-modeling` / `security` / `correctness` / `runtime-gap` / `type-design`） |
| **しないこと** | テスト観点（`test-review`）/ コメント観点（`settle-comments`）/ 他スキルの呼び出し |
| **開始条件** | レビュー可能な差分とその意図が存在するとき |
| **停止条件** | tier 1 の finding が人間の設計判断を要するとき |

## 中核アイデア — 独立した finder と verifier の文脈

[モデル割り当て規則](../impl-issue/references/model-routing.md)を委譲前に読む。計画とは別に実際の diff からレビュー難易度を判定する。低・通常の finder は実装担当と同じ Sol 系でもよいが、別のエージェント文脈を使う。高ではレンズごとに Astra・medium と Sol・medium の両 finder を動かし、指摘を重複排除する。各指摘は別文脈の Sol・medium verifier が検証する。モデル名と effort は実行時に解決し、実際の設定または不明を記録する。レビュー担当は読み取り専用である。

## 評価順 — 指摘は集めるだけでなく順位を付ける

レビュアーは食い違い、重なり、同じ事実を別の語彙で報告する。順位が無ければレポートは平坦な一覧に
なり、finder が「high」と呼んだだけのテストギャップが、誤った集約境界より上に出る。Step 2 の表の
階層がその順位である。

| 階層 | lens | 何を決めるか |
| --- | --- | --- |
| 1 | `architecture` / `ddd-modeling` | コードが何で**あるべきか** |
| 2 | `security` / `correctness` | それが**動くか** |
| 3 | `runtime-gap` / 型設計 | 実システムと型の上で**保つか** |

**上位の変更は下位へ伝播するが、下位が上位に働きかけることは原則としてない。** 集約境界を書き直せば、
それに対して書いたテストも前提ごと消える。帰結は 4 つあり、いずれも提案ではなく規則である。

1. **レポートは階層順に並べ、階層内で重大度順にする** — 重大度だけで並べない。
2. **上位の未決な指摘に依存する下位の指摘は `保留` として出す。** 報告はするが、何を待っているかを書き、
   着手可能なものとして提示しない。上位の決着後に見直すと、多くは消えている。
3. **同じ事実を 2 階層が報告したら、上位の枠組みを残し、下位はその裏付けとして畳む** — 指摘は 1 件。
   1 つの事実に 2 エントリは 2 つの問題に見え、変更のリスクを二重に数える。
4. **同一階層どうしの合致は確度を上げてよいが、下位からの合致は上位の重大度を引き上げない。** 階層 2 の
   2 つの lens が独立に同じ欠陥へ到達したなら、それは強い証拠なので明記する。

**例外はクリティカルさであり、気づくのは担当だが裁定は担当ではない。** 下位の指摘のほうが緊急なことは
ある — 緊急性の高いセキュリティ上の問題は、アーキテクチャの議論を待たない。下位の指摘が上の階層を
outrank しそうなときは、**黙って並べ替えず、両方を提示してユーザーに問う。** 順位は普通の食い違いを
人間なしで解くために在るのであって、順位を破る指摘こそ人間が見るべき場面である。

## Step 0 — スコープ確認

即座に `ask the user explicitly`。未マージのコミットがあれば「変更ファイルのみ」を既定、なければ作業ツリー / 指定パスを既定。

ベースは次の手順で解決する。レビュー対象は PR が見せている diff と一致していなければならないので、PR が
既にあるならその `baseRefName` が正。PR が無い場合は `make base-branch` が `origin` の実状態から最新の
リリースライン（本リポジトリのベースは常に `release/*`）を解決する。fallback に
`gh repo view --json defaultBranchRef` を使ってはならない。GitHub のデフォルトブランチは前のリリース
ラインを指したまま答え続け、diff が誰も依頼していない 1 世代分の変更まで黙って広がる。

```sh
BASE=$(gh pr view --json baseRefName -q '.baseRefName' 2>/dev/null || make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git diff --name-only "origin/${BASE}...HEAD"
```

```text
質問: どの範囲をレビューしますか？
選択肢:
  - 変更ファイルのみ（ベースブランチとの diff）  ← 未マージのコミットがある場合の既定
  - 作業ツリーの未コミット変更（git status の差分）
  - 特定のパス/ファイルを指定
  - キャンセル
```

### レビュー難易度

共通の割り当て表に従い、実際の diff から難易度を決める。スコープの質問とともに根拠と finder / verifier の組を示す。呼び手から難易度・根拠・解決済みの組を受けた場合は聞き直さない。ユーザーが別の難易度を指定した場合は上書きを記録する。レビュー後に指摘の重大度から難易度を遡って決めない。

### フラグ

- `--no-comment` — PR 投稿を抑止し、ローカルレポートのみにする。**既定はオプトアウト**: ブランチに open な PR があれば、このフラグが無い限り残った指摘をインラインコメントとして投稿する。

## Step 1 — コンテキスト収集

最初にレビュー境界を打刻する。ここは他の何もが観測していない瞬間であり、ループはこれを読んで
レビューに費やした時間と実装に費やした時間を分ける。

```sh
.agents/closed-loop/marks.sh reviewStartedAt 2>/dev/null || true
```

- ベース ref を解決しレビュー対象を作る: `git diff <base>...HEAD`（未コミットなら `git diff`）+ 変更ファイル一覧（`git diff --name-only ...`）。
- どの layer/領域が触られたか検出（`internal/controller/**`, `usecase`, `domain`, `infrastructure`, `pkg`, `openapi/**`, `database/**`）。
- **エンドポイント** が触られたか（controller handler か `openapi/**`）— Step 4 を回すかの判定。
- **共有** OpenAPI コンポーネント（複数 operation から参照される `components/*`）が編集されたか — Step 4 を全 consumer に広げる判定。

## Step 2 — Finder の fan-out（独立した文脈）

適用対象の finder を別文脈で起動する。高難度では各レンズに解決した両方の組を割り当てる。同時実行数の上限があれば分割して実行し、必要な finder 数は減らさない。モデルと effort を委譲機構で指定し、実際の設定をレポートに残す。

- 4 つの **コード lens** は `adversarial-reviewer` を使う。lens ごとに1体、`agentType: "adversarial-reviewer"`、`label` は `find:security` のように。
- **DDD モデリング次元**は専用の `ddd-modeling-reviewer` を使う（`agentType: "ddd-modeling-reviewer"`, `label: "find:ddd"`）。diff が `internal/domain/**` または `internal/usecase/**` に触れた時。この変更がドメインをうまくモデル化できているかを、このリポジトリ自身が書き残した解釈で問う。**階層 1** の lens であり、その指摘は「コードが何であるべきか」を決めるため、下位の階層が動く前に決着させる。Evans の原典を直接の基準にしないこと — それは `ddd-origin-auditor` の担当で、対象も文書でありコードではない。
- **型設計次元**は専用の `type-design-reviewer` を使う（`agentType: "type-design-reviewer"`, `label: "find:type-design"`）。diff が domain 型（`internal/domain/**/*.go`）に触れた時のみ。4 軸ルーブリック（Encapsulation / Invariant Expression / Invariant Usefulness / Invariant Enforcement）で各型を採点し、指摘は suggestion 級（自動修正しない）。

| Finder | 階層 | エージェント | 起動条件 |
| --- | --- | --- | --- |
| `architecture` | 1 | adversarial-reviewer | 常時 |
| `ddd-modeling` | 1 | **ddd-modeling-reviewer** | diff が `internal/domain/**` または `internal/usecase/**` に触れた時 |
| `correctness` | 2 | adversarial-reviewer | 常時 |
| `security` | 2 | adversarial-reviewer | 常時（handler / auth / DTO / `openapi/**` が触られた時は特に） |
| `runtime-gap` | 3 | adversarial-reviewer | controller / DI / `openapi/**` / `database/**` が触られた時 |
| 型設計 | 3 | **type-design-reviewer** | diff が domain 型（`internal/domain/**/*.go`）に触れた時 |

各 `adversarial-reviewer` プロンプトに必ず含める: lens 名 + その定義、ベース ref + 変更ファイル一覧 + diff、`AGENTS.md` / 該当 `README.md` / OpenAPI spec / migrations へのポインタ。

## Step 3 — 敵対的 verify

全 finding を (file, line, claim) で **dedup** する。高難度の両 finder 間の重複も含める。異なる lens が同じ事実を報告したら評価順の規則 4 に従い、上位の枠組みを残して下位を裏付けとして畳む。残った finding ごとに別文脈の Sol・medium `review-verifier` subagent を起動し、単一 finding とベース ref を渡す。`agentType: "review-verifier"`、`label` は `verify:<file>`。同じモデル系が重なっても verifier は独立して再導出する。

- **CONFIRMED** と **PLAUSIBLE** を残す。**REFUTED** は落とす（件数はレポート用に保持）。
- critical/high で単一判定が頼りないときは verifier を 2〜3 体立て多数決。重要な finding ほど単一意見より多様性。

## Step 4 — ランタイム検証（curl + o11y）— エンドポイント時のみ

**Step 1 でエンドポイントが触られた場合のみ** 実行し、subagent ではなく **オーケストレーター（メインセッション）** が行う（対話的 bash・実 DB/状態・ログ読み・ユーザー確認が要るため）。`scaffold-endpoint` Phase 7 に倣う:

起動、GET と HEAD の確認、トレース取得、アプリの状態・ログ確認、停止には
[worktree の動作確認コマンド](../../README.md#conventions)を使う。更新系は対象エンドポイントに合わせたリクエストで確認する。

1. `make go-test`（モック）は実 Fx グラフを組まず、auth/OpenAPI middleware も DB も通らない。だから本ステージは Step 2 の `runtime-gap` lens が *予測* したものを実地で拾う場。
2. 既知状態の対象行を用意/seed。認証/状態依存の検査は平文/状態を自分で握る行を作る。
3. 対象エンドポイントを `curl`（ローカル認証: `Authorization: Bearer debug:<subject>`）し検証: 正常系 / 主要異常系（404 / 400 / 422）/ — **operation が `security:` 宣言を持つなら** トークン無し ⇒ 401（実際に保護されているか証明）。IDOR 形の finding は *別の* subject で curl し他 subject のリソースに到達できないことを検証。
4. **共有スキーマ波及:** 共有 `components/*` を編集した場合（Step 1）、変更分だけでなく **全 consumer** を curl。spec を `$ref` で grep し各々を叩く。
5. o11y ログを1リクエスト分だけ読む: trace が controller → usecase → infra を貫き、発行 SQL が期待どおりか確認。以降の再確認は再 curl せず o11y で足りる。
6. **破壊ガード:** データを変える curl で復旧手段が `make db-init`（等）しかない場合、実行前にユーザー確認（`AGENTS.md` 準拠）。検証で作った行は片付ける。

ランタイムで確証した不具合は CONFIRMED として curl/o11y 証拠付きでレポートに統合。

## Step 5 — レポート合成（日本語）

1つの日本語レポートを出す:

```text
## ローカルレビュー結果

スコープ: <base>...HEAD（<N> files） / lens: <実際に走らせた lens のみを列挙>
難易度: <低/通常/高>（根拠: <diff から確認した条件>）
finder: <実際のモデルと effort、高難度の両系統の実施状況>
verifier: <実際のモデルと effort>
ランタイム検証: 実施（curl/o11y）/ 対象外（エンドポイント変更なし）

### CONFIRMED（要対応）
- [重大度] タイトル — path:行
  - 問題 / 根拠 / 修正案
  - 検証: verifier 判定（+ 該当すれば curl/o11y 結果）

### PLAUSIBLE（要確認・判断保留）
- ...

### 補足
- REFUTED: <n> 件（finder が挙げたが verifier が否定）
- ランタイム検証でカバーした経路 / スキップした経路
```

階層順、同じ階層内は重大度順に並べ、CONFIRMED を PLAUSIBLE より先に示す。上位判断を待つ指摘は保留とし、ランタイムで確認した範囲を明記する。

## Step 6 — 指摘を PR にインラインコメント投稿（既定。`--no-comment` でオプトアウト）

既定では、残った **CONFIRMED + PLAUSIBLE** の指摘を、ブランチの PR に **インラインレビューコメント**として投稿する。指摘ごとに `path:行` にアンカーする。**REFUTED は投稿しない。** Step 5 のローカルレポートは常に出す。

以下のときは本ステップを丸ごとスキップ:

- `--no-comment` 指定時、または
- ブランチに open な PR が無い（`gh pr view` が空）— ローカルレポートのみとし、必要なら PR 作成を提案。

GitHub への投稿は外向きアクションなので、投稿前に **一度だけ** 確認する — 件数と対象 PR を提示（`ask the user explicitly`: 「<N> 件の指摘を PR #<番号> にインラインコメントとして投稿しますか？」/「投稿する」「投稿しない（ローカルレポートのみ）」）。

### 手順

1. PR 番号・リポジトリ・コメントをアンカーする commit を解決:

   ```sh
   gh pr view --json number,url -q '.number'
   gh repo view --json nameWithOwner -q '.nameWithOwner'
   git rev-parse HEAD                                # アンカー SHA
   git rev-parse @{u}                                # push 済み head — HEAD と異なれば警告
   ```

   アンカー commit は PR に push 済みの commit でなければならない。ローカル `HEAD` ≠ `@{u}` なら先に push するよう警告（`commit_id` が PR に無いコメントは API が拒否する）。

2. どの指摘をインラインにできるか判定。GitHub のインラインコメントは PR diff に含まれる行にしか付けられない。diff の hunk を解析（`gh pr diff <PR> --patch` か `git diff <base>...HEAD`）:
   - `(path, line)` が追加/文脈の hunk 内 → インライン、`side: "RIGHT"`。
   - `(path, line)` が削除行 → インライン、`side: "LEFT"`。
   - diff 外（reviewer が未変更の文脈を参照）→ インライン不可。レビュー要約 `body` にまとめる。

3. 1つのレビューに全コメントをまとめて atomic に投稿（N 個の単発コメントにしない）:

   ```sh
   gh api --method POST repos/<owner>/<repo>/pulls/<PR>/reviews --input payload.json
   ```

   `payload.json`: <!-- skill-lint-ignore -->

   ```json
   {
     "commit_id": "<SHA>",
     "event": "COMMENT",
     "body": "impl-review (finder: <models and effort>; verifier: <model and effort>) - CONFIRMED <n> / PLAUSIBLE <m>\n\ndiff 外で行アンカー不可の指摘:\n- <path>: <要約>",
     "comments": [
       {
         "path": "<file>",
         "line": <n>,
         "side": "RIGHT",
         "body": "🔎 [CONFIRMED · high] <問題の要約>\n\n根拠: <...>\n修正案: <...>\n検証: <verifier 判定>"
       }
     ]
   }
   ```

   `event: "COMMENT"` を使う — これは助言的レビューであり `REQUEST_CHANGES` / `APPROVE` にしない。各コメント本文の先頭に `🔎 impl-review`（または `🔎 [判定 · 重大度]` タグ）を付け、人間のレビューと区別できるようにする。

4. 堅牢性: API がバッチを拒否（422 — 行が diff に無い）したら、該当コメントを要約 `body` へ移して再投稿。最後にインライン投稿分と要約分を報告 — 指摘を黙って落とさない。

## やる / やらない

- ✅ 実際の diff からレビュー難易度を決め、finder / verifier の実際のモデルと effort を記録する。
- ✅ 指摘を階層で順位づける（評価順）: レポートを階層順に並べ、上位待ちの下位指摘は保留にし、同じ事実は上位の枠組みへ畳み、下位がクリティカルで上位を outrank しそうなときはユーザーに問う。
- ✅ finder は別文脈で実行し、高難度では lens ごとに両系統を動かす。
- ✅ レポート前に全 finding を独立 verify、REFUTED は落とす。
- ✅ 触られたエンドポイントはランタイム検証、共有スキーマ編集なら全 consumer に拡大。
- ✅ 復旧手段が `make db-init` しかない破壊系 curl は事前にユーザー確認。
- ✅ 既定で CONFIRMED + PLAUSIBLE をブランチの PR にインラインコメント投稿（Step 6）。`--no-comment` か PR 無しのとき抑止。
- ✅ PR 投稿前に一度だけ確認し、各コメントを `path:行` にアンカーする。diff 外の指摘はレビュー要約にまとめる。
- ❌ REFUTED を投稿する / `REQUEST_CHANGES`・`APPROVE` を使う — 投稿レビューは助言的 `COMMENT` のみ。
- ❌ finding を自動修正する — 本スキルはソースに対し read-only。
- ❌ Step 6 で機能的ディレクティブ（`//go:generate` など）や export 宣言の doc コメントを削除する（doc コメントは書き直す）、生成ファイル / Markdown / deny リスト対象に触れる、自動コミットする。
- ❌ 重大度だけでレポートを並べる / 1 つの事実を 2 階層から 2 件として出す / 下位の合致で上位の重大度を上げる / 下位がクリティカルに見えるときに黙って階層を並べ替える。
- ❌ 実装者自身の文脈で行った同一モデルの自己レビューを独立した finder とみなす。
- ❌ 思いつきの style nit を finding として出す / 網羅に見せるための水増し。

## チェックリスト

- [ ] `ask the user explicitly` でスコープ確認、ベース ref 解決。
- [ ] レビュー難易度と根拠を記録し、finder / verifier の組を実行時に解決した。
- [ ] 同じ事実を上位の階層へ畳んだ。レポートは階層順→重大度順。上位待ちの下位指摘は `保留` と明記。
- [ ] 全 finding を独立 verify、REFUTED は除外（件数は保持）。
- [ ] 触られたエンドポイントの curl + o11y 実施（共有スキーマ → 全 consumer）、破壊系は確認済み。
- [ ] `--no-comment` / PR 無し以外: 一度確認のうえ CONFIRMED + PLAUSIBLE をインライン PR コメント投稿（diff 外 → 要約 body）、REFUTED は除外、`event: COMMENT`。
