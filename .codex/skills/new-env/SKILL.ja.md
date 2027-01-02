> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# New Env

サブシステムの入力構造体への読み込み、型付き `Config` の getter、各環境の env サンプル、`env/README.md` を揃えて、環境変数を追加します。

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
- `internal/config/model.go` — Config サブシステム一覧と既存 getter
- `internal/config/config.go` — `buildConfig()` のコピーと変換
- `internal/config/config_testing_fixtures.go` — `expected*` 変数ブロックと mock のフィールド初期化
- `env/.env`（local 既定）, `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast` — 環境別値の配置
- `env/README.md` — 正本の表とサブシステムの節名。日本語対訳はこの対を `canonicalize-doc` で同期するときに開く。

**書き込み（承認後のみ）**:

- 承認済みの計画に記載した設定コード、テスト、サンプル、文書。新しい設定に必要な箇所を編集する。

**触らない**:

- `internal/config/` 以外の `internal/` コード
- 生成物

## 最初のステップ: 仕様を収集

**起動直後に必ず `ask the user explicitly` を呼ぶ**。複数質問を 1 回でまとめて収集（バッチ）。

### Question 1: 変数名とサブシステム

- 質問: 「環境変数名（`{PREFIX}_{NAME}` 形式）を入力してください。例: `APP_FEATURE_X` / `DB_READ_REPLICA_HOST`」
- フリーテキスト入力。スキルは:
  1. 現在の `envspec.go` にある `Loader` の `envPrefix` を列挙する。
  2. 一致する最長の prefix を選ぶ。`CONSUMER_QUEUE_URL` の場合は `CONSUMER_QUEUE_` で、残りが `env` タグになる。該当する型の定義を探す。`LOCAL_SIGN_IN_` は `local_signin.go` が読み込み・検証・構築を受け持ち、local 以外ではグループ全体がゼロ値なので、ここで停止して個別に対応する。
  3. ヒット時: 「推定サブシステム: `Application` (envPrefix `APP_`)」を表示して確認
  4. ヒットなし: 候補を提示して prefix 変更を促す、または新規サブシステムは手動追加後に再実行を案内

### Question 2: Go 型と required / default

`ask the user explicitly`（4 択）:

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

`ask the user explicitly`:

- 質問: 「環境別の値を指定しますか？」
- 選択肢:
  - 「全環境同じ値（または default で OK）」
  - 「local だけ別の値を入れる」
  - 「prd だけ別の値を入れる」
  - 「環境ごとに個別指定する（追加質問）」

選択に応じて環境別値を収集。prd 特化の場合は placeholder commented out（`# DB_HOST` スタイル）の慣例を提示して、それに従うか確認。

### Question 5: モックの既定値

- 質問「テスト用の既定値を追加しますか？」
- 選択肢
  - 「追加する（config_testing_fixtures.go の expected 値と mockLoader）」（推奨）
  - 「追加しない」

テスト固有の値は `MockConfigForTest(t, func(in *config.Loader) { ... })` の編集関数から渡す。`internal/architest` は config 型に `Set*` メソッドが増えると失敗する。

## Step 1. 挿入箇所の計画

既存の実装とテストを読み、各ファイルの挿入箇所を決める。

### `envspec.go`

該当するサブシステムの入力構造体（例 `applicationEnv`）の末尾にフィールドを追加する。

- 必須は `env:"NAME,required"`。
- コードに既定値を持つ場合は `env:"NAME" envDefault:"value"`。

Go 型は確認済みの型を使う。

### `model.go`

サブシステムの設定型（例 `ApplicationConfig`）は `env` に入力構造体を保持する。CIDR のように変換が必要な値に限り、変換結果を保持する非公開フィールドを追加する。

既存 getter の隣に `func (a ApplicationConfig) FeatureX() T { return a.env.FeatureX }` の形で getter を追加する。名前は入力フィールドに合わせる。スライスやポインタはコピーを返す。map は `IsTargetStatusCode` のように検索結果を返す。`internal/architest` が map を返す getter を検出する。

### `config.go`

通常の値は `buildConfig()` が入力構造体ごと代入する。スライス・map・ポインタは既存実装に従ってコピーし、入力経由で完成後の設定が変わらないようにする。変換を要する値は変換先に格納し、コピーした入力構造体側の元のフィールドを空にする。

### `config_testing_fixtures.go`

1. `expected*` ブロックに期待値を定義する。
2. `mockLoader()` の該当する構造体リテラルにその値を入れる。共用するスライス・map・ポインタはコピーする。
3. `setEnvVarsForTesting()` で同じ値を `t.Setenv` に渡す。`TestNew` がここから読み取る。

Question 5 が「追加しない」なら 2 だけを省く。

### テスト更新（必須）

| テストファイル | 更新内容 |
| --- | --- |
| `internal/config/config_test.go` | `TestNew` の該当するサブ構造体の `env` に期待値を追加する。変換する値は変換結果を期待値にし、元のフィールドは空にする。 |
| `internal/config/model_test.go` | getter ごとに `Test<SubStruct>_<Field>` を追加する。既存の `t.Parallel()`、正常系、`MockConfigForTest(t)`、`assert.Equal` の形に従う。 |
| `internal/config/config_testing_fixtures_test.go` | `TestMockConfigForTest` と `Test_mockLoader` の期待値、および `Test_setEnvVarsForTesting` の表明を更新する。変換する値は Config 側で変換結果を、Loader 側で入力値を確認する。 |

参照型またはそのまま返さない値では、`loader_test.go` の `TestEnvTypeReferenceFields` と `TestGetterReadsItsOwnField` を確認する。名前が異なる getter は `renamedGetters` に加え、読まないフィールドは該当リストに加える。`fillDistinct` が未対応の型も必要に応じて追加する。参照型では `config_independence_test.go` で入力や戻り値を変えても完成済みの設定に伝わらないことを確認する。

モックの既定値を追加しない場合は、getter テストで `MockConfigForTest(t, func(in *Loader) { in.App.FeatureX = ... })` を使う。省くのは `TestMockConfigForTest` と `Test_mockLoader` の期待値の追記だけ。コピーを返す getter は、戻り値の変更が次の呼び出しに伝わらないことも検証する。

### env ファイル

`env/.env`（ローカル既定）、`.env.ci`、`.env.dev`、`.env.stg`、`.env.prd`、`.env.dast` の該当する節に追記する。コードに既定値があるなら、上書きする環境のファイルだけに書く。prd の明示値がなければ、既存のコメント付きプレースホルダーに従う。

### `env/README.md` と `README.ja.md`

該当するサブシステムの表に行を追加する。`canonicalize-doc` で対訳を同期し、承認された日本語の説明と注記を反映する。

```text
|APP_FEATURE_X|<description>|<type>|<example>|<notes>|
```

## Step 2. プラン表示と承認

変更箇所と内容を日本語で一覧にする。例を示す。

```text
追加する環境変数: APP_FEATURE_X
  サブシステム: Application (envPrefix "APP_")
  型: bool
  required / default: required
  英語説明: Enable experimental X feature
  日本語説明: 試験的な機能 X を有効化
  notes (en): Enable only in development
  per-env 値: local=true / ci=true / dev=false / stg=false / prd=false / dast=false
  モックの既定値: 追加する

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

`ask the user explicitly` で適用、修正箇所の指定、キャンセルのいずれかを確認する。

## Step 3. 変更適用

1. 入力構造体にフィールドを追加する。
2. `model.go` に getter と、必要な場合だけ変換先のフィールドを追加する。
3. コピーまたは変換が必要な場合だけ `config.go` を変更する。
4. テスト用の期待値と `setEnvVarsForTesting()` を更新する。モックの既定値を追加するときは `mockLoader()` も更新する。
5. `config_test.go` の `TestNew` を更新する。
6. `model_test.go` に getter のテストを追加する。
7. Step 1 に従って `config_testing_fixtures_test.go`、必要に応じて `loader_test.go` と `config_independence_test.go` を更新する。
8. 該当する env ファイルを更新する。
9. `env/README.md` を更新し、`canonicalize-doc` で日本語対訳を同期する。

編集ごとに変更が反映されたことを確認する。適用できない編集があれば停止して報告する。

## Step 4. 検証

手元では変更したパッケージのコンパイルを一度確認する。フォーマットは `/commit`、テストの型検査・実行と lint の合否は CI に委ねる。

```bash
go build ./path/to/pkg/...
```

コンパイルの失敗をこのスキルの範囲で直せなければ、変更を保って報告する。

### カバレッジ確認

`internal/config` のカバレッジ 100.0% は CI が測る。すべての追加経路にテストがあることを差分で確認する。Question 5 で省くリテラルの範囲を超えて、テストを省略しない。

## Step 5. クロージング

変数名、変更ファイル数、コンパイル結果、CI で確認する項目を日本語の一行で報告する。コミットはレビュー後に `/commit` で行う。利用者が `internal/config/README.md` の更新も求めた場合は `/sync-readme` を案内する。

## AI 修正スコープ

`AGENTS.md` のスキル実行時の例外は、記載したファイルまたは利用者が承認した範囲に限る。`internal/config/` 以外のコードと生成物は保護対象。

## 制約事項

- サブシステムは現在の `envspec.go` から調べる。
- config 型に `Set*` メソッドを追加しない。
- env ファイルは列挙された6つを対象とし、確認済みの環境だけを編集する。
- 入力と計画の承認を取り、既存のフォーマットと関係のないコードを保つ。
- 出力は日本語とし、テストと lint は CI に委ねる。検証に失敗した場合は変更を保って報告する。

## チェックリスト

- [ ] `ask the user explicitly` で変数名、サブシステム、型、必須か既定値かを確認した
- [ ] 説明と注記、環境別の値、モックの既定値を確認し、計画の承認を得た
- [ ] `envspec.go` と getter を更新し、必要なコピーや変換を追加した
- [ ] 承認済みのモック範囲に従ってテスト用の値と関連テストを更新した
- [ ] env ファイルと日英 README の行を更新した
- [ ] setter の追加がなく、`go build` が成功し、新しい経路にはテストがある
- [ ] 手元で実行した検証を報告した。コミットや push は行っていない
