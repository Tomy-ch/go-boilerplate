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
商品検索の試作（#2167）も `txpoc` にあり、`pgsearch/` と `pg_search*_test.go` です。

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
- 実測で `gen/pg/query` を使うのは `pg_dao_test.go` と `pg_clause_test.go`、`pgsearch/search.go` だけで、`scripts/lint/gormpoc-typecheck` が許す形に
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

## 商品検索の試作

`txpoc/pgsearch/` は、条件がどれも省略できる今の商品検索を、GORM Gen で書いたものです。一覧と件数は、条件を組み立てる
1 つの関数を共有します。商品のリポジトリは変えず、比べる相手として使います。
`txpoc/testdata/pg_search_expectations.json` は、実装の前に固定したものです。検索ごとに返すべき行と送るべき SQL、
検査が見つけるべきものが書いてあります。

条件を連鎖の外で組み立てられるように、検査には別の指定 `-search` があります。その代わり、ほかの書き方は狭くなります。

- 連鎖の外で条件と並び順を組み立てるのは、決まった形の関数だけ。最初の引数で DAO を受け取り、スライスを 1 つ宣言し、
  必要なら `if` で分けながら足して返す。戻り値は、そのまま `Where` か `Order` に渡す
- DAO の連鎖は 1 つの式で書く。変数に入れて、後から続きを足すことはできない
- 表の別名、`gen.Exists`、`Not` は使えない
- `field.Or` と `field.And` には 2 つ以上の条件を 1 つずつ引数に書き、`field.And` は `field.Or` の中だけに書く。
  条件が 1 つの `Or` を、GORM は前の条件と `OR` でつなぐ
- Gen に無い `ILIKE` は、決まった 1 つの式で書く

試作の結論は、この検査は決めた大きさに収まらない、です。次のことには気づきません。

- 分岐の中での条件の足し忘れ。結果を比べる試験なら見つかる
- 条件を組み立てる途中で動く、データベースの操作
- 後で結合する表を使った結合の条件。PostgreSQL が、実行のときに断る

GORM は、値が 1 つの並びを `IN` でなく `=` で書きます。返る行は同じですが、期待値に固定した SQL と違うので、その試験は
不合格のまま残してあります。

## リポジトリの規則の例外

`internal/infrastructure/README.md` と `internal/infrastructure/rdb/README.md` は、データアクセスに sqlc を求めています。
GORM Gen、Raw SQL、PoC 独自の tx の Manager を許すのは、`gormpoc/`、`txpoc/`、`internal/di/module` の
`txpoc_*_test.go`、`driver` の測定用の経路（`NewMeasuredDB`）だけです。所有者が PoC に限って承認した例外で（#1830、#1832）、
規則そのものは変えていません。Repository や ORM が tx の境界を選ぶこと、GORM の型が Domain 層や Usecase 層に
届くことは、この例外に含みません。

## 撤去

GORM を採用しないとき、または採用した結線がこの PoC を置き換えるときは、このディレクトリを、`scripts/app/gormgen/` と
`scripts/app/` の README のその行、`scripts/lint/gormpoc-typecheck/` と `scripts/lint/` の README のその行、`txpoc/` と `scripts/lint/marker-baseline/baseline.json` の
その行、`txpoc_*_test.go`、`driver` の測定用の経路、`gormpoc.mk` のターゲット、`go-test.yaml` の PoC のステップ、
`scripts/setup/replace-module` の例外（`gormDAODir`）、`go.mod` の GORM のモジュールと一緒に削除します。
