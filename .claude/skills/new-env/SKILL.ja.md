> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# New Env

新規環境変数をプロジェクトに end-to-end で追加するスキル。サブシステムの入力の構造体（型付き `Config` がそのまま持つ）への読み込み・getter 公開・各環境サンプル `env` ファイルへの設定・`env/README.md` へのドキュメント追記を一貫して行います。

## 使うとき

- 新規 env var が必要なとき（feature flag、調整可能な timeout、外部サービス URL 等）
- 複数ファイルを同期更新する必要があり、一貫性を保ちたいとき

以下の用途には使いません:

- 既存 env var のリネーム（別ワークフロー、全箇所を一斉リネーム）
- 既存 env var の削除（逆方向の操作で手動推奨）
- 新規サブシステムの追加全体（例: `RedisConfig` 群の新設）。本スキルは既存サブシステム前提。新規サブシステムは最初の変数を手動追加してから本スキルを使用

## 読み書き範囲

**読み込み（常時）**:

- `internal/config/envspec.go` — Loader サブシステム一覧（envPrefix → struct 対応）
- `internal/config/model.go` — Config サブシステム一覧、既存 getter（命名規約）
- `internal/config/config.go` — `buildConfig()` 本体（スライスとポインタの複製、変換した値の持ち方）
- `internal/config/config_testing_fixtures.go` — `expected*` 変数ブロックと mock のフィールド初期化
- `env/.env`（local 既定）, `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast` — 環境別値の配置
- `env/README.md`, `env/README.ja.md` — テーブル形式とサブシステム節名

**書き込み（承認後のみ）**:

- 上記のファイル。各ファイル最小編集（1 箇所追加）

**触らない**:

- `internal/config/` 以外の `internal/` コード
- 生成物

## 最初のステップ: 仕様を収集

**起動直後に必ず `AskUserQuestion` を呼ぶ**。複数質問を 1 回でまとめて収集（バッチ）。

### Question 1: 変数名とサブシステム

- 質問: 「環境変数名（`{PREFIX}_{NAME}` 形式）を入力してください。例: `APP_FEATURE_X` / `DB_READ_REPLICA_HOST`」
- フリーテキスト入力。スキルは:
  1. live `envspec.go` の `Loader` にある `envPrefix:"XXX_"` をすべて挙げる
  2. 変数名の先頭に一致する最も長いものを選ぶ（`CONSUMER_QUEUE_URL` は `CONSUMER_QUEUE_`）。残りが `env` タグの名前。フィールドの型は定義先まで追う（package の別のファイルにあることがある）。`LOCAL_SIGN_IN_` なら止まる。この組は `local_signin.go` で読み込み・検証・組み立てを行い、local 以外では拒否されるため、変数はそこへ手で足す。local 以外では、この組の全体をゼロ値に保つ
  3. ヒット時: 「推定サブシステム: `Application` (envPrefix `APP_`)」を表示して確認
  4. ヒットなし: 候補を提示して prefix 変更を促す、または新規サブシステムは手動追加後に再実行を案内

### Question 2: Go 型と required / default

`AskUserQuestion`（4 択）:

- 質問: 「型と必須・デフォルトを選んでください」
- 選択肢:
  - 「string, required」
  - 「string, default あり（値を後で指定）」
  - 「int / bool / duration, required（型は後で指定）」
  - 「int / bool / duration, default あり（型と値を後で指定）」

後続のフリーテキストで具体型（`int` / `bool` / `time.Duration` / `[]string` 等）と default 値を収集。

### Question 3: 説明

フリーテキスト。ユーザーは **英語または日本語のどちらか**（または両方）を入力。スキルは欠けている側を inline 翻訳で補完し、両 README を同期させる（ユーザーに 2 度書きを強いない）。

- 「説明（日本語または英語のどちらか）」 — 該当する言語の README 行にそのまま記入
- Notes 列（任意） — Secret management / 環境依存等の注記。説明と同じ言語で受け、反対側は翻訳

解決ルール:

- 日本語のみ供与 → `env/README.ja.md` に日本語そのまま、`env/README.md` に英訳を記入
- 英語のみ供与 → 逆方向
- 両方供与 → そのまま使用、翻訳しない
- 翻訳は短く直接的（単行、周辺行と同じテクニカルレジスター）。説明が非自明 / ドメイン特化の場合、Step 2 のプランサマリで提案翻訳を surface してユーザーレビューを取る

### Question 4: 環境別値

`AskUserQuestion`:

- 質問: 「環境別の値を指定しますか？」
- 選択肢:
  - 「全環境同じ値（または default で OK）」
  - 「local だけ別の値を入れる」
  - 「prd だけ別の値を入れる」
  - 「環境ごとに個別指定する（追加質問）」

選択に応じて環境別値を収集。prd 特化の場合は placeholder commented out（`# DB_HOST` スタイル）の慣例を提示して、それに従うか確認。

### Question 5: モックの既定値

- 質問: 「テスト用の既定値を追加しますか？」
- 選択肢:
  - 「追加する（config_testing_fixtures.go の expected 値と mockLoader）」（推奨）
  - 「追加しない」

setter は選択肢に出さない。別の値が要るテストは `MockConfigForTest(t, func(in *config.Loader) { ... })` の編集の関数で与える。config の型に `Set*` メソッドが増えると `internal/architest` が落とす。

## Step 1. 挿入箇所のプラン

各 touch point について、既存パターンを読み取って正確な挿入位置を決める:

### `envspec.go`

該当サブシステムの入力の構造体（例: `applicationEnv`）を見つけ、末尾に新規フィールドを追加（フィールド順序を維持）。タグ形式:

- required: `env:"NAME,required"`
- default あり: `env:"NAME" envDefault:"value"`

フィールド型は Go 型と対応（`string` / `int` / `bool` / `time.Duration` / `[]string`）。

### `model.go`

Config 子構造体（例: `ApplicationConfig`）は入力の構造体を `env` フィールドに丸ごと持つため、新しいフィールドは要らない。例外は、解析した CIDR のように変換が要る値で、変換後の値を持つ private フィールドを別に足す。

同じ子構造体の既存 getter の並びに getter を追加: `func (a ApplicationConfig) FeatureX() T { return a.env.FeatureX }`。名前は入力のフィールドに合わせる。既存 getter をフォーマット template にする（単行 / 複数行、doc コメントスタイル）。スライスとポインタは複製して返す。複製しないと、呼び出し側が確定後の `Config` を書き換えられる。map は複製でも返さず、`IsTargetStatusCode` のように、引いた結果だけを返す（map を返す getter は `internal/architest` がビルドを落とす）。

### `config.go`

ただの値なら変更は要らない。`buildConfig()` が入力の構造体を丸ごと代入する。直すのは次の場合だけ:

- スライス・map・ポインタ: 既存のものと同じ形（`slices.Clone`、nil の確認と新しいポインタ）で複製する。構造体の代入では共有されるため、確定後の `Config` が入力から変わりうる
- 変換が要る値: 変換後のフィールドに入れ、複製した入力の構造体では元のフィールドを空にする

### `config_testing_fixtures.go`

1. `expected*` ブロックに expected 値変数を追加（`expectedApplicationFeatureX = ...`）
2. `mockLoader()` の子構造体リテラルに、その変数を使ってフィールドを追加。変数は全テストで共有するため、スライス・map・ポインタは複製する
3. `setEnvVarsForTesting()` で、同じ expected 値を `t.Setenv` で設定。`TestNew` の入力はここから来る

Question 5 が「追加しない」なら、2 だけを省く。`TestNew` が `Config` 全体を比べるため、1 と 3 は要る。

### テスト更新（必須 — カバレッジを下げない）

`internal/config` パッケージは現在 100% カバレッジ。新規フィールドを追加すると、対応テスト更新を忘れた瞬間にカバレッジが下がる。production 変更と lockstep で 3 つのテストファイルを更新する。スライス・map・ポインタのフィールドと、そのまま返す getter の無いフィールドでは、表の下の 2 つのファイルも要る:

| テストファイル | 更新内容 |
| --- | --- |
| `internal/config/config_test.go` | `TestNew` の期待値 `Config{...}` リテラルで、該当 sub-struct の `env` に 1 行追加。値は `config_testing_fixtures.go` で定義した `expected*` 変数を使用。変換が要る値では、変換後のフィールドを期待値に入れ、元のフィールドは空にする |
| `internal/config/model_test.go` | getter 1 つにつき `Test<SubStruct>_<Field>` 関数を 1 つ追加（厳格に 1:1）。sibling 関数に倣う（各段で `t.Parallel()`、`正常系` グループ、`MockConfigForTest(t).<sub>`、`assert.Equal(t, expected<...>, sub.<Field>())`）。既存テストに束ねない |
| `internal/config/config_testing_fixtures_test.go` | `TestMockConfigForTest`（`Config{...}`）と `Test_mockLoader`（`Loader{...}`）の期待値リテラルに 1 行ずつ追加し、`Test_setEnvVarsForTesting` に確認を 1 つ追加。変換が要る値では、`TestMockConfigForTest` は変換後のフィールドを期待して元のフィールドを空にし、`Test_mockLoader` は入力の値を期待する |

- `internal/config/loader_test.go`: `TestEnvTypeReferenceFields` は、スライス・map・ポインタの入力フィールドをすべて挙げている。新しいものは、複製してからここに足す。`TestGetterReadsItsOwnField` は、getter を同じ名前の入力フィールドと組にする。名前が違うときは `renamedGetters` に組を足し、そのまま返す getter が無いときは、読まれないフィールドの一覧に足す。map のように `fillDistinct` がまだ扱わない種類のフィールドでは、そこに分岐も足す
- `internal/config/config_independence_test.go`: スライス・map・ポインタでは、入力や返り値を書き換えても確定後の `Config` に届かないことを確かめる

Question 5 でモックの既定値を断っても、テストは省かない。getter に対応するテストが無いと `internal/architest` が落とすため、getter のテストでは編集の関数（`MockConfigForTest(t, func(in *Loader) { in.App.FeatureX = ... })`）で値を与える。省くのは `TestMockConfigForTest` と `Test_mockLoader` の期待値だけ。複製を返す getter では、返り値を書き換えても次の呼び出しの値が変わらないことも確かめる。

### env ファイル

`env/.env`（local 既定）, `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast` それぞれで:

- セクションコメント（例: `# Application`）を見つける
- 該当セクション下に新変数行を追記（整列を維持）。コードの default を持つ変数は、上書きする env ファイルにだけ書く（`env/README.md`）
- prd はユーザーが prd 値を指定しない限り commented placeholder 慣例（`# APP_FEATURE_X`）をデフォルト

### `env/README.md` と `README.ja.md`

該当サブシステム表（例: `### Application`）の末尾に行追加:

```text
|APP_FEATURE_X|<description>|<type>|<example>|<notes>|
```

日本語 README は日本語の説明 / notes。

## Step 2. プラン表示と承認

提案変更内容を日本語サマリで表示:

```text
追加する環境変数: APP_FEATURE_X
  サブシステム: Application (envPrefix "APP_")
  型: bool
  required / default: required
  英語説明: Enable experimental X feature
  日本語説明: 試験的な機能 X を有効化
  notes (en): 開発環境のみ true 推奨
  per-env 値: local=true / ci=true / dev=false / stg=false / prd=false
  テストヘルパー: mock のみ

修正対象:
  - internal/config/envspec.go (applicationEnv 構造体に 1 行追加)
  - internal/config/model.go (ApplicationConfig の getter を 1 つ追加)
  - internal/config/config.go (変更なし。スライス・map・ポインタの複製か、値の変換が要るときだけ buildConfig() に追加)
  - internal/config/config_testing_fixtures.go (expected 値 + setEnvVarsForTesting に 1 行ずつ追加。既定値を追加するなら mockLoader にも)
  - internal/config/config_test.go (TestNew 期待値構造体に 1 行追加)
  - internal/config/model_test.go (Test<SubStruct>_<Field> を 1 つ追加)
  - internal/config/config_testing_fixtures_test.go (Test_setEnvVarsForTesting に 1 行追加。既定値を追加するなら TestMockConfigForTest・Test_mockLoader の期待値にも)
  - env/.env, .env.ci, .env.dev, .env.stg, .env.prd, .env.dast (各 1 行追加。default ありなら、上書きするファイルだけ)
  - env/README.md, env/README.ja.md (Application 表に行追加)

説明の補完:
  - 入力: 日本語のみ供与
  - 英語訳（自動生成、レビュー対象）: "Enable the experimental X feature"
```

`AskUserQuestion`:

- 質問: 「以上の内容で適用しますか？」
- 選択肢: 「適用する」 / 「修正したい箇所を指摘する」 / 「キャンセル」

## Step 3. 変更適用

各ファイルに対して `Edit` ツールを使用し、読み取った context から正確な anchor 文字列（該当サブシステム / 節の最終既存フィールド）を導出。順序:

1. `envspec.go`
2. `model.go`（getter。別のフィールドは、変換した値のときだけ）
3. `config.go`（複製か変換が要るときだけ）
4. `config_testing_fixtures.go`（expected 値変数 + `setEnvVarsForTesting()`。`mockLoader()` のリテラルは、モックの既定値を追加するときだけ）
5. `config_test.go`（TestNew リテラル — カバレッジ維持）
6. `model_test.go`（getter ごとの `Test<SubStruct>_<Field>` — カバレッジ維持）
7. `config_testing_fixtures_test.go`（Test_setEnvVarsForTesting。TestMockConfigForTest と Test_mockLoader のリテラルは、モックの既定値を追加するときだけ — カバレッジ維持）。Step 1 で要るとした場合は、続けて `loader_test.go` と `config_independence_test.go`
8. env ファイル（各 1 Edit: `env/.env`（local 既定）, `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast`）
9. `env/README.md` → `env/README.ja.md`

各 edit 後に成功確認（`Edit` ツールが成否を返す。失敗時は停止して報告）。

## Step 4. 検証

テストと lint は、この skill の手順としては走らせない。手元で走らせてよい場合は `AGENTS.md` の「推奨コマンド」が決める。フォーマットは `/commit` と CI に任せる。テストの合否は CI が決め、カバレッジも CI が測る。

書いたものがコンパイルできることは、触ったパッケージだけを対象に 1 回確かめる。`go vet` はテストのファイルの型も見る。どちらかが失敗したら、直してから先へ進む。この skill の範囲で直せなければ、報告して止まる。rollback はしない:

```bash
go build ./path/to/pkg/...
go vet ./path/to/pkg/...
```

手元で走らせたテストが失敗したときは surface して停止。自動 rollback はしない（ユーザーが fix-forward を判断）。

### カバレッジ確認

`internal/config` のカバレッジは 100.0% を保つ。測るのは CI。新しいコードにテストの漏れが無いかは、編集を読んで確かめる:

1. 新しいコードパス（典型的には新 getter と、足した場合の `buildConfig()` の行）のすべてにテストがある
2. Step 3 のテスト更新（`config_test.go`, `model_test.go`, `config_testing_fixtures_test.go`）が新フィールドを含む（Question 5 で省いたリテラルを除く）
3. 漏れがあれば追加する

Question 5 の答えにかかわらず、テストの無い新しいコードパスを残したままスキル完了報告をしない。

## Step 5. クロージング

- 1 行サマリ: 「<VAR_NAME> を追加。<N> ファイル更新。コンパイルは確かめました。テストと lint は手元で走らせていません。合否と coverage は CI で確かめます。」。手元で一部を走らせたときは、後半を、走らせた範囲と結果に置き換える
- スキルは commit しない。レビュー後に `/commit` 推奨
- `internal/config/README.md` も更新したい場合（個別変数の説明ではなく package 全体）は `/sync-readme` を推奨

## AI 修正スコープ

CLAUDE.md / AGENTS.md の "Exception: Skill Execution" により、本スキル実行中は AI Modification Scope の制約が緩和される。スコープ:

- 上記のファイル（またはユーザーが確認したサブセット）

保護対象:

- `internal/config/` 以外のすべてのコード
- 生成物

## 制約事項

- ❌ サブシステムリストをハードコードする — 必ず live `envspec.go` から導出
- ❌ config の型に `Set*` メソッドを追加（テスト用でも不可）
- ❌ 列挙した 6 ファイル以外の env ファイルを変更
- ❌ 仕様確認 `AskUserQuestion` をスキップ
- ❌ プラン表示なしで変更を適用
- ❌ 新変数と無関係なコードに触る
- ✅ ユーザー向け出力は日本語
- ✅ env ファイルのフォーマット維持（列整列、コメントスタイル）
- ✅ README テーブルのフォーマット維持（列数と順序）
- ✅ テストと lint は CI に任せ、サマリにそう書く
- ✅ 検証失敗を surface、自動 rollback しない

## チェックリスト

- [ ] `AskUserQuestion` で変数名 + サブシステムを確認
- [ ] Go 型と required/default を確認
- [ ] 説明を英語または日本語のどちらかで受け、欠けている側を自動翻訳して Step 2 プランでレビュー surface
- [ ] 環境別値を解決（単一 default または環境別 override）
- [ ] mock ヘルパースコープを確認
- [ ] プラン全体を表示してユーザーが承認
- [ ] `envspec.go` と `model.go`（getter）を該当サブシステムで更新。`config.go` は、複製か変換が要るときに更新
- [ ] `config_testing_fixtures.go` を更新（`mockLoader()` は、Question 5 が「追加する」のときだけ）
- [ ] `config_test.go`, `model_test.go`, `config_testing_fixtures_test.go` を新フィールドカバー用に更新。`loader_test.go` と `config_independence_test.go` は、Step 1 で要るとした場合に更新
- [ ] 6 env ファイル全てを該当サブシステムコメント配下に追加（コードの default があるなら、上書きするファイルだけ）
- [ ] `env/README.md`, `env/README.ja.md` にテーブル行追加
- [ ] config の型に `Set*` メソッドを追加していない
- [ ] 触ったパッケージで `go build` と `go vet` が通った
- [ ] テストと lint を手順として走らせていない。手元で走らせていないものを最終サマリに書いた
- [ ] `internal/config` の新しいコードパスすべてにテストがある
- [ ] commit / push を行っていない
- [ ] 最終サマリは日本語
