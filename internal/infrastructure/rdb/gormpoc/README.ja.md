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

Manager、束縛（`OpenGorm`、`GormFromContext`）、実測は、隣の `txpoc` パッケージにあります。

## 生成

```bash
make slot-acquire
make gen-gormpoc
make slot-free
```

生成器が `gen/` を上書きするのは、接続先の照合と 2 つのテーブルの読み取りが済んだ後だけです。ファイルは削除しません。
テーブルを生成の対象から外すときは、そのテーブルのファイルを手で消してください。

出力は次の入力で決まります。

- `database/migrations/` が作るスキーマ（テーブル `idempotency_keys` と `outbox`）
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
- 実測はそれぞれ専用のスキーマ `txpoc_<乱数>` を作り、そのスキーマだけを削除する。途中で強制終了した試験はスキーマを
  残す。名前は乱数なので、後の実行とは衝突しない。残ったものは
  `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'txpoc\_%'` で一覧し、試験が動いていないことを確かめてから
  手で削除する。

## SQL の監査

SQL の監査（#1831）は、すべての文・失敗・再試行を追えるかを実測します。`txpoc/audit/` に、本番のクエリの tracer を包む
収集器と、照合器があります。ケースは `TestAuditPoC*` のテストで、それぞれが何を記録すべきかは、実測の前に
`txpoc/testdata/audit_expectations.json` に固定しています。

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
`txpoc_*_test.go`、`driver` の測定用の経路（`NewMeasuredDB`）だけです。所有者がこの PoC に限って承認した例外で（#1830、SQL の監査は #1831）、
規則そのものは変えていません。Repository や ORM が tx の境界を選ぶこと、GORM の型が Domain 層や Usecase 層に
届くことは、この例外に含みません。

## 撤去

GORM を採用しないとき、または採用した結線がこの PoC を置き換えるときは、このディレクトリを、`scripts/app/gormgen/` と
`scripts/app/` の README のその行、`txpoc/` と `scripts/lint/marker-baseline/baseline.json` の
その行、`txpoc_*_test.go`、`driver` の測定用の経路、`gormpoc.mk` のターゲット、`go-test.yaml` の PoC のステップ、
`scripts/setup/replace-module` の例外（`gormDAODir`）、`go.mod` の GORM のモジュールと一緒に削除します。
