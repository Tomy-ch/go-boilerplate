> **このファイルは `SKILL.md` の日本語訳です。**
> 直接編集しないでください。内容の変更が必要な場合は canonical な `SKILL.md`（英語版）を更新し、その後この日本語訳を同期してください。
> Claude Code のスキルとしては `SKILL.md` のみが読み込まれます。このファイルはスキル本体ではなく、レビューや学習用の翻訳ドキュメントです。

# Submit PR

このスキルは、現在のブランチを `origin` に push し、対応する GitHub プルリクエストが存在することを保証する。次の 2 ケースを自動で判別して処理する。

- **Create**: 現在のブランチに対する PR が存在しない場合 → `-u` 付き push（upstream 未設定時）と新規 PR 作成を行う。
- **Update**: 既存の open PR が存在する場合 → ユーザーに確認してから push する（PR 上の diff は自動で更新される）。

PR の本文は `.github/pull_request_template.md` をひな型にして埋める。自動 push は行わず、既存 PR のタイトル / 本文を勝手に上書きせず、force push もしない。

選択肢のある確認では毎回、ユーザーに返すメッセージに番号付きリストを示す。推奨する選択肢を `1. (推奨) ...` として先頭に置き、残りも順に番号を振る。選択 UI が表示されなくても、番号だけの返答で選べるようにする。

## 前提

- `gh` CLI がインストールされ、認証済みであること（`sh .codex/scripts/gh-read.sh auth-status` が成功する）。
- 現在のブランチが保護ブランチ（`production` / `develop` / `staging` / `release/*`）ではないこと。
- working tree がクリーンであること。未コミット変更がある場合はスキルを中断し、先に `/commit` を実行するよう促す。

## Step 0. 事前チェック

並列で実行:

```sh
git rev-parse --abbrev-ref HEAD                          # 現在のブランチ
git status --porcelain                                   # working tree の状態
git rev-parse --verify '@{u}' 2>/dev/null                # upstream の有無
git log '@{u}'..HEAD --oneline 2>/dev/null               # 未 push コミット（upstream がある場合）
sh .codex/scripts/gh-read.sh auth-status
```

以下のいずれかに該当する場合は中断する。

- ブランチが `^(production|develop|staging|release/.+)$` にマッチする → feature ブランチに切り替えるようユーザーに伝える。
- `git status --porcelain` が非空 → 先に `/commit`（または stash）を実行するようユーザーに伝える。
- `sh .codex/scripts/gh-read.sh auth-status` が失敗 → `gh auth login` の実行をユーザーに依頼する。

Step 2 に進むときの状態は以下の 4 パターン。

| upstream | 未 push コミット | 意味 |
| --- | --- | --- |
| なし | n/a | 初回 push |
| あり | > 0 | 追加 push |
| あり | 0 | push 不要だが PR が未作成の可能性 |
| あり | 0 + PR open | 依頼があれば紐付けだけを更新（Step 2） |

### Step 1. push 前ローカルレビュー ゲート（確認）

既存 PR に未 push コミットがなく、紐付けだけを依頼された場合は、このゲートを省いて Step 2 に進む。

事前チェックの bail-out を通過した直後、**何も compose せず push もする前に**、push 前の `/impl-review` を実行するか確認する。 これがローカルレビューの唯一の決定点。 ローカルレビューは実装者と別モデルでローカル差分を検査し、モックテストでは出ない不具合（認証 / IDOR・DI / SQL・共有スキーマ波及）を拾う。変更がローカルを離れる前に行うべきもの。 自動実行はしない。

`settle-comments` をレビュー選択肢として提示しない。これは実装の最終工程として無条件に実行される。未実行なら変更は「未レビュー」ではなく「未完成」なので、このワークフローを中止して `settle-comments` へ戻す。省略可能に見えるチェックボックスは追加しない。

`ask the user explicitly`:

- 質問: 「push 前に `/impl-review`（実装者とは別モデルの独立・敵対レビュー）を実行しますか？」
- 選択肢:
  - 「`/impl-review` を実行する（submit-pr はキャンセル）」 — 下記のキャンセル＆案内参照。
  - 「実行済み / 不要（このまま進める）」 — Step 2 へ進む。
  - 「キャンセル」 — 中止。

**レビューを選んだら submit-pr をキャンセルし、レビューへ案内する — `/impl-review` を inline chain せず、この run を再開しようともしない。** 次を表示する:

> submit-pr をキャンセルします。`/impl-review` を実行し、指摘を修正してから `/commit` で確定し、改めて `/submit-pr` を実行してください。（clean tree でないと push できないため、レビュー修正の commit を先に済ませる必要があります。次回はこの Step 1 で「実行済み」を選べばそのまま進みます。）

再開ではなくクリーンにキャンセルする理由: ローカルレビューはしばしば修正を生み、その修正は submit-pr が動く前に commit しておく必要がある（Step 0 の clean-tree 前提、Step 6 の push）。 どのみち working tree は変わるので「再開」するものは無く、修正を commit すれば次の `/submit-pr` はフレッシュで安価な run として素通りする。 inline chain せず案内に留めることで、submit-pr が抱えるべきでない review + fix + commit ループを持ち込まない。

**変更種別による深さ** — diff が触る範囲に応じて推奨をスケールする（このスケールは Step 9 の PR 後レビューにも効く）:

- **振る舞いに影響するコード**（`internal/**`・`pkg/**` の `.go`・SQL・OpenAPI）→ 既定でレビューを推奨。
- **ドキュメント / ツール主体の変更**（`docs/**`・`*.md`・`.codex/**`・`AGENTS.md`・CI 設定 — 本番挙動の変更なし）→ ROI が低い旨を伝え、素早く見送れるようにする（それでも尋ねる）。

diff の主たる性質（変更パス / commit prefix）で既定の推奨を判断するが、ユーザーの選択が常に優先。

## Step 2. 既存 PR とベースブランチの検出

```sh
gh pr view --json number,state,baseRefName,headRefName,url,title,body 2>/dev/null
make -s base-branch
```

結果に応じて分岐する。

- **PR が存在し state が `OPEN`** → "update" 経路。ベースブランチは固定（結果の `baseRefName`）。PR の base は既にその PR がマージ先にしているブランチであり、何かが再解決してよいものではない。
- **PR が存在するが state が `MERGED` / `CLOSED`** → `ask the user explicitly` でユーザーに確認:
  - 質問: 「このブランチには `<state>` 状態の PR #N があります。新規 PR を作成しますか？」
  - 選択肢: 「新規 PR を作成する」 / 「キャンセル」
- **PR が存在しない** → "create" 経路。ベースは `make base-branch` が解決するブランチ、すなわち `origin` の実状態から読んだ最新のリリースライン。`gh repo view --json defaultBranchRef` は使わない。GitHub のデフォルトブランチは現行のリリースラインより遅れており、そこへ向けて PR を作ると 1 世代前のベースを対象にしてしまう。

`make base-branch` が失敗した場合は、ベースを推測せず報告して止める。間違ったブランチへ PR を作ってしまうと、PR を編集して取り消せる種類の失敗ではない。

"create" 経路では、解決したベースを `ask the user explicitly` で確認する。backport や意図的な hotfix 対象は、解決器が知りようのないケースだからである:

- 質問: 「ベースブランチをこれで作成しますか？」
- 選択肢: 「`<resolved-base>` を使う」 / 「別のブランチを指定する」

早期終了の特殊ケース:

- "update" 経路で未 push コミットが 0 件なら push を省く。Issue の紐付けを行う依頼なら承認と紐付けに進む。それ以外は既存 PR の URL を示し、ブランチが最新であると報告する。
- "create" 経路で未 push コミットが 0 件だがリモートブランチは存在 → Step 3 へ進む（リモートに既にある内容で PR を作成する）。

## Step 3. コンテキスト収集とテンプレート読み込み

タイトル・本文を組み立てるための入力を収集する。`<base>` は Step 2 で確定したベースブランチ。

```sh
git log <base>..HEAD --pretty=format:'%h %s'                # コミットタイトル
git log <base>..HEAD --pretty=format:'%h%n%s%n%b%n---'      # コミットタイトル + 本文
git diff <base>...HEAD --shortstat                          # diff サマリ
git diff <base>...HEAD --name-only                          # 変更ファイル
```

`.github/pull_request_template.md` を読み、`#` / `##` ヘッダでセクションを識別する。現行テンプレートは以下のセクションを持つ。

- `# 概要`
- `## 変更内容`
- `## 動作確認方法`

HTML コメントのプレースホルダーは取り除く。テンプレートが存在しない場合は、同じ 3 セクション構成をインラインのフォールバックとして使う。

## Step 4. タイトルと本文の生成

### タイトル

- 最も大きい変更から導出する。単一コミットの PR ならそのコミットタイトルを使う（冗長な場合のみ先頭の `<Prefix>:` を外す）。複数コミットなら全体の意図を日本語で要約する。
- 70 文字以内。
- 同じリポジトリの起点 Issue を確認できた場合は、その番号を自然な形でタイトルに含める。
- "update" 経路では、ユーザーから明示的な指示がない限り既存タイトルを変更しない。

### 本文

テンプレートの各セクションを日本語で埋める。

- **概要**: PR の意図を 1〜3 文で要約。主にコミットメッセージから抽出する。
- **変更内容**: 領域別の箇条書き（API / DB / 内部ロジック / テスト / ドキュメント など）。変更ファイルとコミットタイトルを参照する。生のファイル一覧の貼り付けは避け、意味のある粒度でまとめる。
- **動作確認方法**: 具体的な確認手順。実際の変更内容に合わせて適応する（API 変更なら `make serve` + curl、マイグレーションなら `make db-local-migrate-up`、ロジックなら `make go-test` など）。

### 起点 Issue の確認

起点 Issue はそれぞれ正確な URL で開く。ブランチ名の番号は照合の候補として使う。完了の判定は
Issue の完了条件と PR の HEAD に対する確認結果に基づける。`impl-issue` から渡された場合は、
その Issue URL、完了条件、確認結果を使う。

条件を満たした Issue の紐付けを提案する場合は、実際の PR のベースと、リポジトリの現在の既定
ブランチ（`gh repo view --json defaultBranchRef --jq .defaultBranchRef.name`）を比較する。
既定ブランチは紐付け方法とクローズの挙動を判断するために確認する。同じリポジトリで既定ブランチが
ベースなら、本文の `Closes #N` とマージ時の自動クローズを提案する。ベースが異なる場合は
**Development** の手動リンクを使い、マージ後の Issue の状態を別途確認する。他リポジトリへの
紐付けには `AGENTS.md` の個別承認の規則を適用する。

完了条件が未達か未確認の場合は、必要に応じて通常の参照を使い、紐付けは保留する。CI や実行時の検査が
残っている場合は、通常の参照で PR を作成し、検証後に承認済みの条件付きリンクを設定できる。

## Step 5. ユーザー確認

push する場合は Step 1 で確認した事前レビューの判断を引き継ぐ。

確定したタイトル、ベースブランチ、該当する場合の push コマンド、本文全文を表示する。それぞれの
正確な Issue URL、完了状況、紐付け方法、マージ時の自動クローズがあればその効果を含める。
未完了の検査に依存する場合は、紐付けの承認に条件を含める。紐付けとクローズの効果は明示的な承認を得る。
push の承認は push に適用する。紐付けだけを更新する場合は、PR と
Issue の正確な URL、編集する本文か Development の操作を示す。

### Create 経路

`ask the user explicitly`:

- 質問: 「以下の内容で PR を作成しますか？」
- 選択肢:
  - 「この内容で作成する」
  - 「draft で作成する」
  - 「title / body を修正したい」
  - 「キャンセル」

「修正したい」が選ばれた場合、自由記述のフィードバックを収集し、該当セクションを再生成して再確認する。

### Update 経路

紐付けだけを更新する場合は、リンクと本文変更があればその内容を確認し、Step 6 を省く。

未 push コミット一覧と diff サマリを表示してから、`AGENTS.md` で指定された文面で確認する。

- 質問: 「変更はローカルにコミット済みです。これらの変更をプルリクエストにプッシュしますか？」
- 選択肢: 「push する」 / 「キャンセル」

## Step 6. push

```sh
# 初回 push (upstream 未設定)
git push -u origin <branch>

# 2 回目以降
git push
```

`origin/release/*` から切ったブランチ（`commit` のマージ済み PR 復旧フロー）は upstream が**保護**ベースを指すため、素の `git push` は保護ブランチを対象にしてしまう。初回は必ず明示 refspec `git push -u origin <branch>` で upstream をフィーチャーブランチへ張り直す。それ以降のみ素の `git push` が安全。

ユーザーから明示指示がない限り `--force` / `--force-with-lease` は使わない。

### push 失敗後の再開

push の前に、ローカルのブランチと HEAD、承認された push 先、作業ツリーがクリーンであることを
記録する。push 先のブランチの現在の SHA、またはブランチがないことも確認して記録する。通常どおり
`origin` に push 先が一つある場合は、対象のフィーチャーブランチの ref を指定する。

```sh
git ls-remote --exit-code --branches origin "refs/heads/<branch>"
```

fetch 先と push 先が異なる場合は、承認された push 先で確認する。接続できた上でこの ref の取得が
終了コード 2 なら、ブランチがないと判断する。それ以外の取得エラーは結果不明として扱う。

push が失敗したら、終了コードと関連するエラーを記録する。機密値は伏せる。ローカルのブランチ、
HEAD、作業ツリーを再確認し、同じリモート ref を読み直してから再開地点を決める。

- リモートが push 予定の HEAD を指し、ローカルの状態が変わっていなければ、既存 PR の有無を確認する。
  push に必要なチェックが通過済みか CI に委譲済みなら、Step 7 から続ける。フックの失敗が報告されて
  いれば、既存のフックの対応手順に従う。
- リモートが引き続き未作成、または push 前と同じ SHA で、ローカルの状態と承認された push 先に
  変化がなければ、一時的な通信障害を解消した後に同じ通常の push を一度だけ再試行する。upstream が
  未設定なら初回の明示 refspec を使う。再試行も失敗したら、再開地点を報告する前にリモートを読み直す。
- リモートが別の SHA に進んだ、ローカルの状態が変わった、push 先が不明、または権限やチェックの
  失敗に対応が必要な場合は、観測した状態を報告し、原因に応じた既存の手順に従う。ローカルのコミットを
  保持する。完了済みの作業のやり直しや、リモートの変更の上書きは行わない。

失敗した操作、ローカルとリモートで確認した状態、push を再試行したか PR の作成・更新から再開したかを報告する。

### pre-push フックは自分で規模を決める — 先回りしない

`pre-push` は重い Go ゲートを `make gate-go-push` 経由で走らせ、`.makefiles/load.mk` が開いている worktree の数から「全開・絞る・CI へ委譲」のどれかを決める（`repo-ops` §19、現在の帯は `make load-status`）。その判断はフックに任せる。

push 前に「念のため」`make go-lint` / `make go-test` を手で回さないこと。窓が複数開いている状態では、CI が同一に再実行する内容を再発見するために飽和したホストを数分間占有するだけであり、その飽和自体が無関係なゲートを落とす。`ci-first` の帯では **push そのものが検証ステップである**。自分の変更と無関係な理由でフックが落ちた場合の `--no-verify` の扱いは `repo-ops` §11 が持つ。

帯がゲートを CI へ委譲した場合は Step 8 のレポートにその旨を書き、チェックが揃うまで PR は未検証として扱う。実行していないローカル検証を通ったかのように書かないこと。

## Step 7. PR の作成 / 更新

PR が存在した時点で打刻する。GitHub も作成時刻を持つが、両者は別の問いに答えており、そちらへの
結合は 3 分の 2 程度しか成立しない。

```sh
.agents/closed-loop/marks.sh prOpenedAt 2>/dev/null || true
```

### PR を作成する

```sh
gh pr create \
  --base "<base-branch>" \
  --title "<title>" \
  --body "$(cat <<'EOF'
<body>
EOF
)" [--draft]
```

### PR を更新する

Step 6 の push で既に PR の diff は更新されている。デフォルトでは PR のタイトル・本文には触れない。

紐付けの承認に含まれるクローズキーワードなど、本文の変更が明示的に承認された場合だけ実行する。

```sh
gh pr edit <number> [--title "<new-title>"] [--body "$(cat <<'EOF'
<new-body>
EOF
)"]
```

### Development の紐付けを確認する

完了条件を満たし、紐付けが承認された Issue ごとに、まず既存のリンクを確認する。

```sh
gh pr view <pr> --json closingIssuesReferences --jq '.closingIssuesReferences[].url'
```

正確な Issue URL がなければ、既定ブランチ向けの PR に承認済みのクローズキーワードを追加するか、
承認済みの手動リンクを GitHub の **Development** 欄で設定する。その後、URL を再確認する。
本文の通常の参照は背景情報として扱う。リンクの設定や検証ができない場合は、PR と Issue の URL を
示して紐付けを保留する。完了条件を満たした時点で、マージ前にここへ戻る。延期したリンクを適用する前に
PR の HEAD、ベース、リポジトリの既定ブランチを確認する。対象範囲や自動クローズの効果が変わった場合は、
改めて承認を得る。

## Step 8. 結果報告

PR の URL、確認済みまたは保留中の Development リンク、簡単な要約を日本語で表示する。`make -s load-status` を実行する。`ci-first` で CI に委譲した場合や、今回の完了条件を確かめる必要がある場合は、[待機前に CI の状態を確認する](#待機前に-ci-の状態を確認する)手順に従う。CI が最後の完了条件を満たした場合は、報告前に [Development の紐付けを確認する](#development-の紐付けを確認する)手順へ戻る。CI の結果または未確認の理由を報告する。

### 待機前に CI の状態を確認する

CI の監視を始める前に、開いている PR の状態を直接取得する。

```sh
gh pr view <pr> --json state,headRefOid,baseRefName,baseRefOid,mergeable,mergeStateStatus,statusCheckRollup
```

PR の HEAD の SHA とベースブランチを結果と一緒に記録する。PR の `baseRefOid` は実際の先端よりも
古いことがあるため、このリポジトリの `git ls-remote origin "refs/heads/<base-branch>"` で
ベースの先端を確認してから、順に確認する。

- PR が開いていなければその状態を報告する。取得が失敗した場合やマージ可否が `UNKNOWN` の場合は、短時間置いて再取得する。それでも取得失敗や不明が続く場合は、未確認と報告する。
- `mergeable` が `CONFLICTING`、または `mergeStateStatus` が `DIRTY` の場合は、コンフリクトと取得できたチェックの状態を報告する。承認済みの範囲で、その PR の実際のベースに対する既存の同期手順と `resolve-merge` を使う。解消差分を push したら HEAD、ベース、CI を再確認する。
- チェックが空、または実行を見込むチェックが見つからない場合は、スケジュールの反映を待ってから、ワークフローの起動条件と現在の HEAD に対する実行履歴（`gh run list --commit <head-sha>`）を確認する。未起動のチェックや、起動対象がない理由を報告する。空の結果では必要なチェックを完了扱いにしない。
- 実行を見込むチェックが待機中または実行中なら `gh pr checks <pr> --watch` で監視する。進捗が止まった場合や監視の終了時には、結果を使う前に PR を再取得する。HEAD またはベースが変わっていれば確認をやり直す。失敗は報告し、確認した HEAD とベースに対する完了結果を受け入れの根拠に使う。

Create 経路:

```text
PR を作成しました: <url>
ベース: <base-branch>
タイトル: <title>
コミット数: N
CI 委譲: <なし / ci-first。gh pr checks の最終結果>
Issue 紐付け: <Issue URL、確認済みまたは保留の理由>
```

Update 経路:

```text
PR を更新しました: <url>
追加コミット数: N
CI 委譲: <なし / ci-first。gh pr checks の最終結果>
Issue 紐付け: <Issue URL、確認済みまたは保留の理由>
```

## Step 9. PR 後レビュー（確認）

PR の URL を報告したら、**必ず PR ベースのレビュー実行可否をユーザーに確認する**（スキップしない／自動実行しない）。 ここで扱うのは PR が存在して初めて可能なレビュー（push 前 `/impl-review` は Step 1 で提示済み）。 `ask the user explicitly` を使う:

- 質問: 「PR を作成/更新しました。コードレビューを実行しますか？」
- 選択肢（該当するものを提示）:
  - 「`/code-review <PR#>` を実行」 — PR ベースのレビュー（`--comment` でインラインコメント可）
  - 「ultrareview を案内」 — クラウド多エージェントレビュー。**ユーザー起動・課金**のためスキルからは起動できず、コマンドの案内のみ
  - 「`/impl-review` を実行」 — Step 1 の push 前ゲートを見送り、今ローカルの別モデル敵対レビュー（認証 / IDOR・DI / SQL・共有スキーマ波及などモックで出ない不具合）を回したい場合のみ提示
  - 「レビューしない」

既定の推奨は変更内容に応じてスケールする。 Step 1 の **変更種別による深さ** ガイダンスに従う（挙動に影響するコード → 既定で推奨 / ドキュメント・ツール主体 → ROI 低を添える）。 最終判断は常にユーザーが優先。

## 制約

- ❌ 保護ブランチ（`production` / `develop` / `staging` / `release/*`）への push
- ❌ `git push --force` / `--force-with-lease`（ユーザーから明示指示があった場合のみ可）
- ❌ 既存 PR のタイトル・本文の自動更新（明示指示があった場合のみ可）
- ❌ working tree に未コミット変更があるまま push する
- ❌ ユーザー確認なしで PR を作成する
- ❌ 既存 PR ブランチへの push を、`AGENTS.md` 指定の文面で再確認せずに実行する
- ✅ `.github/pull_request_template.md` を本文のひな型として使う
- ✅ タイトル・本文は日本語
- ✅ `gh pr create` / `gh pr edit` の body は HEREDOC で渡す
- ✅ 紐付ける前に正確な URL で起点の Issue を確認する

## チェックリスト

完了報告の前に以下を確認する。

- [ ] 現在のブランチが保護ブランチではない
- [ ] push する場合は Step 1 で事前レビューの実行可否を確認し、working tree がクリーンであることを確認した
- [ ] `sh .codex/scripts/gh-read.sh auth-status` が成功した
- [ ] PR テンプレートを読み、本文に反映した
- [ ] タイトル・本文が日本語である
- [ ] タイトルが 70 文字以内である
- [ ] Step 5 で push または紐付けのみの更新に必要な承認を得た
- [ ] 承認済みの紐付けは正確な Issue URL で確認し、保留の場合は両方の URL を報告した
- [ ] PR URL をユーザーに伝えた
- [ ] (必須) PR 作成/更新後に PR ベースのレビュー実行可否を確認した（深さは変更種別でスケール）
- [ ] `--force` 系を使っていない
