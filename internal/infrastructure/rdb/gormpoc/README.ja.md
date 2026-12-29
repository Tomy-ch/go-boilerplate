# GORM Gen の PoC（`internal/infrastructure/rdb/gormpoc`）

> このファイルは [README.md](README.md)（英語・正本）の日本語訳です。

## 目的

tx 所有権の PoC（#1830）のために生成した、GORM Gen の model と DAO です。接続と tx を所有する Manager が、
その tx を Gen と Raw SQL に貸せるかを測ります。ここにあるものはアプリケーションに結線しておらず、`cmd/` から
作るバイナリはどれも import しません。

|パス|内容|
|---|---|
|`daogen/`|生成器。入口は `scripts/app/gormgen/` で、設定を読み込んで渡す|
|`dbguard/`|生成器が、指定された DB に接続しているかの照合|
|`gen/model/`、`gen/query/`|生成器の出力。手では編集しない|
|`gen/pg/model/`、`gen/pg/query/`|PostgreSQL 固有機能の PoC のための、生成器の出力。手では編集しない|

Manager、束縛（`OpenGorm`、`GormFromContext`）、実測は、隣の `txpoc` パッケージにあります。PostgreSQL 固有機能の
PoC（#1832）も同じ場所にあり、`pg_*` のファイル、`pgverify/`、`cmd/pgpocverify/` です。

## 生成

```bash
make slot-acquire
make gen-gormpoc
make slot-free
```

生成器が `gen/model/` と `gen/query/` を上書きするのは、接続先の照合と 2 つのテーブルの読み取りが済んだ後だけです。
`gen/pg/` は、`txpoc/testdata/pg/schema.sql` から専用のスキーマに表を作って生成し、そのスキーマは後で削除します。
ファイルは削除しません。
テーブルを生成の対象から外すときは、そのテーブルのファイルを手で消してください。

出力は次の入力で決まります。

- `database/migrations/` が作るスキーマ（テーブル `idempotency_keys` と `outbox`）
- `gen/pg/` については、`txpoc/testdata/pg/schema.sql`
- 生成器のソース（`gen.Config` を含む）
- Go の版と、`go.mod` にある `gorm.io/gorm`、`gorm.io/gen`、`gorm.io/driver/postgres` の版

`gorm.io/plugin/dbresolver` を明示的に require しているのは、`gorm.io/gen` が要求する版が、この版の
`gorm.io/gorm` とはコンパイルできないためです。

CI は `gen/` を空にし、マイグレーションを適用した後に生成し直します。コミットした内容と違えば、ファイルの増減も含めて
失敗にします。

## 制約

- 読み書きの分離は使わない。`Query.ReadDB` と `Query.WriteDB` は呼ばない。
- `Query.Transaction` と `Query.Begin` は呼ばない。tx の所有者は Manager だけ。GORM に tx を開かせる実測は負の
  ケースで、名前にそう書いてある。
- Manager から受け取った `*gorm.DB` は、それを渡した `Do` の試行の中でだけ有効。
- 実測で `gen/pg/query` を使うのは `pg_dao_test.go` と `pg_clause_test.go` だけで、`scripts/lint/gormpoc-typecheck` が許す形に
  限る。`txpoc/testdata/pgneg/` の見本は、ビルドと検査が何を止めるかを示すために使う。この検査が見つけられないものは、`PG-N06` のケースに挙げてある。
- 実測と `gen/pg/` の生成は、それぞれ専用のスキーマ `txpoc_<乱数>` を作り、そのスキーマだけを削除する。途中で強制終了したプロセスはスキーマを
  残す。名前は乱数なので、後の実行とは衝突しない。残ったものは
  `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'txpoc\_%'` で一覧し、試験が動いていないことを確かめてから
  手で削除する。

## PostgreSQL 固有機能の PoC が記録するもの

`txpoc/testdata/pg_expectations.json` が、各ケースで観測されるべき値を固定しています。記録の無いケースや、値が違うケースが
あれば、CI は失敗します。「条件付き」は、書き方ごとに決めた条件の下でだけ成り立つという意味です。条件は次の 4 つです。

- `typecheck`: DAO のファイルに型の検査を必ず掛け、検査が許す書き方だけを使う
- `raw-fixed`: SQL は固定のファイルに置き、型の検査の代わりに DB の試験で守る
- `db-now-form`: DB の時刻は、列を持たない式で書く。型の検査を必ず掛ける
- `copy-entry`: COPY は、組込み型だけを受け取る専用の入口から行う

`gen/pg/` は、生成器の 3 つの設定に依存します。初めの 2 つが無いと、値が欠けるか、型が付きません。

|列の型|逆生成のまま|Go の型を対応付けた後|列の型も指定した後（ここで使う形）|
|---|---|---|---|
|`uuid`|`string` / `field.String`|`uuid.UUID` / `field.Field`|`uuid.UUID` / `field.ValuerNumber[uuid.UUID]`|
|`numeric`|`*float64` / `field.Float64`（桁が落ちる）|`*decimal.Decimal` / `field.Field`|`*decimal.Decimal` / `field.ValuerNumber[decimal.Decimal]`|
|`bytea`|`*[]uint8` / `field.Field`|`*[]byte` / `field.Bytes`|同左|
|`uuid[]`、`text[]`、`smallint[]`|`*string` / `field.String`|`*[]*uuid.UUID`、`*[]*string`、`*[]*int16` / `field.Field`|同左|
|`timestamptz`、enum、`jsonb`|`*time.Time` / `field.Time`、`*string` / `field.String`|同左|同左|

3 つめの設定は、`default` タグを外します。タグがあると、ゼロ値を挿入できません。GORM が、代わりに
リテラルの既定値を送るか、既定値が式なら列を省くためです。

採用するときは、次の点に注意してください。

- `NotIn` に空のスライスか `nil` を渡すと、`IS NOT NULL` になり、`NOT NULL` の列ではすべての行に一致する。`nil` は呼ぶ前に弾く。
- `pgerror` は `gorm.ErrRecordNotFound` を知らない。正規化の前に変換しないと、行が無いことが内部エラーになる。
- `Create` は、影響した行の数を返さない。
- pgx は、COPY で変換できない値（`PG-C03` の範囲外の整数）に当たると COPY を中止し、サーバーの返事の SQLSTATE `57014` を返す。
  `pgerror` はこれを service unavailable と扱い、文言にはその値が入る。

## SQL の監査

SQL の監査（#1831）は、すべての文・失敗・再試行を追えるかを実測します。`txpoc/audit/` に、本番のクエリの tracer を包む
収集器と、照合器があります。ケースは `TestAuditPoC*` のテストで、それぞれが何を記録すべきかは、実測の前に
`txpoc/audit/testdata/audit_expectations.json` に固定しています。

- 記録では、呼び出し、文がサーバーに届いた証拠、結果、tx の終わりを別々のイベントにします。クライアントから分からない
  結果は、失敗ではなく不明と記録します。
- 届いた証拠は、サーバー自身の文の記録を、試験の接続の通知として受け取ったものです。文と同じ接続を通るため、独立した
  経路ではありません。書込みは、別の接続で読み直して確かめます。
- 期待値の一覧に無い文、引数の値、エラー文は、包んだ tracer に渡しません。
- クエリには、ログ 1 行とメトリクスの記録 1 件も必ずあり、span と操作の番号で結びます。本番の tracer は、Batch と COPY には
  どちらも出しません。
- アプリの出力から値を落としても、サーバーには及びません。PostgreSQL は、値の入ったエラー文を自身のログに書きます。GORM に
  限りません。検査用の値を流す試験は、文とエラーをそのログに出さない接続だけを使い、CI はログから値を探します。
- GORM のロガーは無効のままです。`Scan` は値の入った文をメモリの中で組み立てますが、どこにも出力しません。
- `libraryFacts` は、pgx v5.13.0 と otelpgx v0.14.0 のいまの動きで、あるべき動きではありません。どちらかの版を変えたら
  測り直します。

CI は `make go-test-auditpoc-ci`、`make auditpoc-records-verify-ci` の順に実行します。

## リポジトリの規則の例外

`internal/infrastructure/README.md` と `internal/infrastructure/rdb/README.md` は、データアクセスに sqlc を求めています。
GORM Gen、Raw SQL、PoC 独自の tx の Manager を許すのは、`gormpoc/`、`txpoc/`、`internal/di/module` の
`txpoc_*_test.go`、`driver` の測定用の経路（`NewMeasuredDB`）だけです。所有者が PoC に限って承認した例外で（#1830、#1831、#1832）、
規則そのものは変えていません。Repository や ORM が tx の境界を選ぶこと、GORM の型が Domain 層や Usecase 層に
届くことは、この例外に含みません。

## 撤去

採用した結線がこの PoC を置き換えるときは、このディレクトリを、次の物と一緒に削除します: `scripts/app/gormgen/` と
`scripts/app/` の README のその行、`txpoc/` のうち `txpoc/audit/` を除く全部、`scripts/lint/marker-baseline/baseline.json` の
`txpoc/` の項目、`txpoc_*_test.go`、`gormpoc.mk` と `makefile` のその `include`、`.makefiles/README.md` のその行、`go-test.yaml` の PoC のステップ、
`internal/cli/dbslot/slot_use_recipe_test.go` の `gen-gormpoc` の場面、`DAO_TYPECHECK_SKIP` のうち無くなるパス、
`scripts/setup/replace-module` の `gormDAODirs` のうち `gormpoc/gen/` の項目と、それを期待する試験の場面。

次の物は残します。

- 隣の生成器（`daogen/`）、その出力（`dao/gen/`）、`go.mod` の GORM のモジュール
- `scripts/lint/gormpoc-typecheck/`。製品のコードも調べています
- SQL の監査: `txpoc/audit/`、`auditpoc.mk`、`go-test.yaml` の監査のステップ、`driver` の測定用の経路
