> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# Scaffold Infra DB

1 feature の infrastructure (RDB) 層 Repository を生成するスキル。**lean A: spec ファイルなし** — キー・列・結果・エラーが domain Repository IF と生成した DAO から決まるメソッドだけを書き、残りは TODO stub にする。

## 使うとき

- `scaffold-domain` が Repository interface を作成済み AND `make gen-query` で aggregate の表の DAO が生成済み
- `scaffold-endpoint` の 2 番目の step として自動 chain（`scaffold-domain` の後）
- infra 層のみ scaffold する standalone 利用

以下の用途には使いません:

- SQL 生成 / `make gen-query` 実行（スコープ外、前提）
- 既存 Repository 実装に 1 method 追加 — 手で edit
- 非 DB infrastructure 実装

## 読み書き範囲

**読み込み（常時）**:

- `internal/domain/<aggregate>/<aggregate>_repository.go` — 実装対象 interface（method 一覧 + signature）
- `internal/infrastructure/rdb/dao/gen/` — aggregate の表の、生成した model と DAO。`app` の組の `model` と `query` のパッケージに在る（列・Go の型・NULL の可否）
- `internal/infrastructure/rdb/README.md` — 実装規則と、`make go-dao-typecheck-ci` が認める DAO の書き方（`dao` の節）
- `internal/infrastructure/README.md` — infra 層規約
- `internal/infrastructure/rdb/pgerror/README.md` — エラー正規化規則（SQLSTATE mapping、single-normalization-point 原則）
- `internal/infrastructure/rdb/repository/<sibling>/<sibling>_repository.go` — **de facto reference 実装**（infra READMEs は principles を文章で記述するが完全な impl snippet はないため、sibling コードが最も近い具体例。ただし README ルールと衝突した場合は README が勝つ）
- `internal/di/module/persistence.go` — DI 登録対象

**書き込み（承認後）**:

- `internal/infrastructure/rdb/repository/<aggregate>/<aggregate>_repository.go`
- `internal/infrastructure/rdb/repository/<aggregate>/<aggregate>_repository_test.go`
- `internal/di/module/persistence.go`（`fx.Provide(<aggregate>.New)` 追加）

**Triggers (via `make`)**:

- なし。テストと lint は CI に任せる（「検証」を参照）

**触らない**:

- migration / 生成した DAO（read-only 参照）
- 他 aggregate の repository ディレクトリ
- domain 層

## 前提条件

skill が書き込み前に検証:

1. `internal/domain/<aggregate>/<aggregate>_repository.go` 存在、Repository interface 含む
2. `internal/infrastructure/rdb/dao/gen/` の `app` の組に aggregate の表の model と DAO がある
3. `internal/infrastructure/rdb/repository/<aggregate>/` **未存在**（あれば中断）

前提未充足時は明示メッセージで中断（`/scaffold-domain`、`make gen-query`、手動 cleanup 等の案内付き）。

> **環境に関する注記:** `make gen-query` は、local も test も読まない。このブランチの migration から使い捨てのデータベースを作り直すので、要るのは、共有の PostgreSQL が動いていることと、worktree では DB スロットを持っていることだけ。準備は**生 `docker compose` ではなく専用 make ターゲット**で行う: `make infra-start`。スロットの無い worktree では、続けて `make slot-acquire`。本 skill が書く integration テストを走らせるときは、migrate と **seed** の済んだ test DB が要る。`make slot-acquire` は、実行した時点の migration までをこの状態にする。その後に migration を足したときと、主 checkout では、`db-*-migrate-up` だけでなく `make db-init` を実行する。この checkout の 2 つのデータベースを作り直すので、入っていたデータは消える。
>
> **ツールチェーンに関する注記:** 手元で走らせたターゲットがツールのバージョン不整合（例: `golangci-lint` の v1/v2 config エラー）で失敗した場合は、`PATH` の手動書き換えではなく `make install-tools` でローカルのツールを揃えてから再実行する（`mise.toml` を変更した場合は先に `make sync-versions`）。

## 最初のステップ: identity 確認

`AskUserQuestion` を起動直後に必ず呼ぶ（`scaffold-endpoint` から呼ばれて context に aggregate 名がある場合は除く）:

- 質問: 「対象 aggregate 名 (PascalCase, e.g., `User`)」 — `internal/domain/<aggregate-lower>/` + `internal/infrastructure/rdb/repository/<aggregate-lower>/` に解決

## Step 1. 入力読み込み

1. `internal/domain/<aggregate>/<aggregate>_repository.go` を読んで Repository interface method 一覧抽出（signature 付き）
2. `internal/infrastructure/rdb/dao/gen/` の `app` の組の、`model` パッケージから aggregate の表の `<table>.gen.go` を読んで、列・Go の型・NULL の可否を抽出
3. `internal/infrastructure/rdb/README.md` から実装規則と、`dao` の節の、検査が認める問い合わせの書き方を取得
4. `internal/infrastructure/README.md` から layer 規約取得
5. `internal/infrastructure/rdb/pgerror/README.md` を読んで SQLSTATE → apperror mapping と single-normalization-point 原則（全 DB エラーは必ず `pgerror.NormalizeError` 経由）を確認
6. 1 個の sibling repository（`internal/infrastructure/rdb/repository/<sibling>/<sibling>_repository.go` 等）を **具体 reference** として参照 — tracer 配線、`query.Use(driver.Gorm(ctx, r.db))` と `driver.WithQueryName` の利用、pgerror 正規化位置、変換ヘルパー pattern。infra READMEs に完全 code snippet 無いため sibling が最も近い具体例。衝突時は READMEs が勝つ

## Step 2. mapping 導出（lean A の核）

Repository method を **mapped** とするのは、次の 4 つがすべて signature・doc comment・生成した model から決まるときだけ:

- キー: 引数がそれぞれ 1 つの列で、等号で比べる
- 読み書きする列
- 結果: 1 行か、条件に合う全部の行
- エラー: 行が無いことと、制約の違反が何を意味するか

mapped の典型は、1 行の挿入と、キーでの 1 行の読み取り。行のロック、競合の扱い、版の確認、結合、検索、独自の条件や並び順を持つ method は、名前が見慣れたものでも **unmapped**。

unmapped の Repository method について:

- 中断せず、**TODO 付き method stub を生成**:

  ```go
  func (r *repository) CountByActive(ctx context.Context, status user.ActiveStatus) (int, error) {
      ctx, endSpan := r.tracer.Start(ctx)
      defer endSpan()

      // TODO: CountByActive の問い合わせを書いてください（独自の条件があるため、自動では作りません）。
      // 書ける形は internal/infrastructure/rdb/README.md の dao の節に在ります。
      // 実 DB の試験も一緒に足してください。
      return 0, errors.New("not implemented")
  }
  ```

- 最終レポートで TODO stub が付いた method を surface

scaffold-controller（mapping 失敗で中断）と異なり、Repository は部分実装でも compile 可能（mapped method のみ動作）。

## Step 3. test 観点 subagent

Agent tool を起動して infra 層 test 観点を実装前に列挙:

- `subagent_type: general-purpose`
- prompt（日本語）: 導出した mapping + `internal/infrastructure/rdb/README.md` `Test Strategy` + 期待される infra 観点:
  - real DB + rollback isolation per test
  - DAO の問い合わせの正当性（キー・列・行が無いときに返す物）
  - pgerror 正規化パス（unique violation、no rows、connection error）
  - observability span 発行
  - 並列実行安全性（Tx serialization）
- 出力: method ごとの test case 構造化リスト

## Step 4. 計画と承認

日本語サマリ表示:

- 作成ファイル + DI モジュール更新
- 各 Repository method: signature + 使う表と列（or unmapped なら TODO マーカーと理由）
- subagent 由来の test method list

質問:

- 「以下の構成で infra-db 層を生成しますか？」
- 選択肢: 「生成する」 / 「修正したい箇所を指摘する」 / 「キャンセル」

## Step 5. ファイル書き込み

順序:

1. `<aggregate>_repository.go` — 主実装
2. `<aggregate>_repository_test.go` — testkit backed integration test
3. `internal/di/module/persistence.go` 更新 — `repository` module に `<aggregate>.New` 追加

実装ファイル規約:

- `package <aggregate>`
- `type repository struct { db driver.DatabaseDriver; tracer observability.LayerTracer }`
- `func New(db driver.DatabaseDriver, tf observability.TracerFactory) <domain>.Repository { return &repository{db: db, tracer: tf.Infra()} }`
- 各 method (mapped):
  - `ctx, endSpan := r.tracer.Start(ctx); defer endSpan()`
  - `q := query.Use(driver.Gorm(ctx, r.db))`（SQL ログ / トレースは driver の接続層で付与。repository ごとのラッパーは不要）
  - 問い合わせは `q.<Table>.WithContext(driver.WithQueryName(ctx, "<aggregate>.<method の snake_case>"))` で始める。名前は定数
  - 比較と代入は生成した列だけで行う（`q.<Table>.<Column>.Eq(...)`）。`Create` では、DB の既定値を持つ列を、設定するか `Omit` で外す
  - model の行 → domain entity 変換（sibling pattern 準拠）
  - エラーを `pgerror.NormalizeError(err)` で wrap。0 件が「対象が無い」を意味する書き込みでは、代わりに `pgerror.NormalizeExecResult(result.RowsAffected, err)` を返す
- 各 method (unmapped): Step 2 の TODO stub
- 複雑なヘルパー（多行 → slice）: sibling pattern（同ファイル内のヘルパー関数）

テストファイル規約:

- `testkit` で real DB + rollback
- 日本語 subtest 名
- mapped method のみテスト; unmapped TODO method は skip stub

## Step 6. 検証

テストと lint は、この skill の手順としては走らせない。手元で走らせてよい場合は `AGENTS.md` の「推奨コマンド」が決める。フォーマットは `/commit` と CI に任せる。テストの合否は CI が決め、カバレッジも CI が測る。

書いたものがコンパイルできることは、触ったパッケージだけを対象に 1 回確かめる。`go vet` はテストのファイルの型も見る。どちらかが失敗したら、直してから先へ進む。この skill の範囲で直せなければ、報告して止まる。rollback はしない:

```bash
go build ./path/to/pkg/...
go vet ./path/to/pkg/...
```

infra 層の目標は ≥85%。mapped メソッドをテストと突き合わせて読み、漏れている経路にテストを足す。手元で走らせたテストが失敗したときは TODO + FB、自動 rollback なし。

> **DI 検証（runtime）:** `go build` / `make go-test` は Fx グラフを構築しない — provider 欠落・`New` の未登録・コンストラクタのシグネチャ不整合は、コンパイル/テストではなく**アプリ起動時**に初めて失敗する。DI 登録（`fx.Provide(<aggregate>.New)`）後はアプリが実際に起動するか確認する: `make dev-up` で起動中なら保存で `air` が再ビルドするので、`api_server` のログが `[Fx] RUNNING`（"http server started"）に到達し、Fx の `provide` / `invoke` エラーが無いことを確認する。新規環境の注意: コンテナは **vendor モード**でビルドするため先に `make tidy-lib`（`vendor/` 生成）を実行する — 未生成だと Fx 実行前に `inconsistent vendoring` で失敗する。

## Step 7. クロージング

```text
<Aggregate> infra-db 層を生成しました。<N> ファイル作成 + DI 1 行追加。
  mapped: <X> methods (生成した DAO を使用)
  unmapped: <Y> methods (TODO stub、問い合わせと実 DB の試験を手で書く)
コンパイルは確かめました。テストと lint は手元で走らせていません。合否と coverage は CI で確かめます。
次は scaffold-usecase で application service、または scaffold-endpoint で残層を続行できます。
```

手元で一部を走らせたときは、テストと lint の文を、走らせた範囲と結果に置き換える。

commit しない。

## AI 修正スコープ

「Exception: Skill Execution」clause により:

- 書き込み scope: `internal/infrastructure/rdb/repository/<aggregate>/`（新規 dir）+ `internal/di/module/persistence.go`（1 行追加）
- aggregate ディレクトリ既存時は中断

触らない:

- migration / 生成した DAO（read-only 参照）
- 他 repository / query_service / system_query ディレクトリ
- domain 層

## 制約事項

- ❌ コードを言い換える／*なぜ*その設計にしたかを説明するコメントを足す — コードコメントは最小（振る舞い・契約のみ）。理由は commit message / README に置きコードに書かない。宣言の godoc（unexported 含む）は1行で残す。**分量も対象**: このスキルが生成する面は構造上すべて慣用的であり、コンストラクタ / Params 構造体 / 行→エンティティ変換 / handler テンプレートに複数行の説明を付けるのはノイズ。契約を1行で述べて止める。`docs/rules.md` にある repo 全体のルールを書き写さない。抑制であって根絶ではなく、真に非自明な Why は残す。
- ❌ Repository に業務ロジック発明（データ orchestration のみ）
- ❌ SQL 生成 / `make gen-query` 実行（スコープ外）
- ❌ `dao/gen/` の生成ファイル手 edit
- ❌ test 観点 subagent スキップ
- ❌ identity 確認 `AskUserQuestion` スキップ
- ❌ 既存 aggregate repository ディレクトリ上書き
- ❌ 他 aggregate の repository に触る
- ❌ 失敗時 auto-rollback（TODO + FB）
- ❌ unmapped method の問い合わせを推測で書く（TODO stub + hand-off）
- ✅ ユーザー向け出力 + テストケース名は日本語
- ✅ 既存 `repository/<sibling>/` を具体 reference として利用（infra READMEs に完全 impl snippet 無いため）。ルール衝突時は READMEs が勝つ
- ✅ mapped とするのは、キー・列・結果・エラーがすべて domain IF と生成した model から決まる method だけ
- ✅ 同 skill 実行内で DI 登録更新
- ✅ 部分実装 OK — mapped method は生成、unmapped method は TODO stub

## チェックリスト

- [ ] identity (aggregate 名) 確認
- [ ] 前提検証（domain IF 存在、表の DAO 存在、対象ディレクトリ未存在）
- [ ] domain Repository IF を read（authoritative signature）
- [ ] 生成した model から aggregate の表の列を抽出
- [ ] `internal/infrastructure/rdb/README.md` + `pgerror/README.md` + sibling repo を read（READMEs canonical、sibling は具体 reference）
- [ ] mapping 導出完了（mapped + unmapped 両リスト準備）
- [ ] test 観点 subagent 起動
- [ ] 計画表示（mapped + unmapped 明確に区別）し承認
- [ ] 実装ファイル書き込み; mapped method は生成した DAO を使用、unmapped method は TODO stub
- [ ] テストファイル書き込み; mapped method のみテスト
- [ ] `internal/di/module/persistence.go` 更新（新 `fx.Provide`）
- [ ] 触ったパッケージで `go build` と `go vet` が通った
- [ ] テストと lint を手順として走らせていない。手元で走らせていないものを最終サマリに書いた
- [ ] 最終サマリで mapped count + unmapped count + 次手順案内を明示
- [ ] commit / push なし
