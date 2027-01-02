---
status: accepted
date: 2027-01-01
deciders: [maintainers]
tags: [persistence, postgresql, tooling]
---

# ADR-0028: PostgreSQL の式と句で型付き DAO を拡張する

> [英語版](0028-typed-postgresql-dao-extensions.md)が正本です。

## ステータス

accepted

## 背景

[ADR-0026 (sql-schema-generated-queries)](0026-sql-schema-generated-queries.ja.md) は、スキーマを SQL で定義し、
生成された列と型でクエリを組み立てる。
[ADR-0027 (gorm-gen-dao)](0027-gorm-gen-dao.ja.md) は GORM Gen を採用し、DAO を検査の対象とする。
PostgreSQL のクエリには、CTE、`UNION`、`DISTINCT ON` など、
[公式の GORM Gen クエリ API](https://gorm.io/gen/dao.html) に専用の組み立て手段がない構文を必要とするものがある。
同じ結果を返すように書き換えた場合も、発行される SQL の読みやすさや実行時間は変わり得る。

## 決定

公式の型付き DAO API の範囲外にある構文が必要なクエリには、再利用できる PostgreSQL の拡張を `daoexpr` に置く。
GORM または GORM Gen が公開する拡張点を使い、最初の呼び出し元と一緒に拡張を追加する。
意味が等しい書き方を比較するときは、発行される SQL の読みやすさと、実際の利用に近いデータでの実行時間で判断する。
Go 側の呼び出しの書きやすさより、この二つを優先する。

入力には型付きの列、値、クエリを使う。SQL テキストは関数の内部に置き、業務のテーブル名、列名、業務用語はパッケージに持ち込まない。
拡張ごとに検査を追加する。検査は式を返す関数の SQL と引数を確かめ、句を返す関数が出力できる内容を制限する。

書き換えでは、結果とロックの意味が保たれることを確かめる。拡張と呼び出し元を PostgreSQL でテストする。
標準の DAO クエリと再利用できる拡張のいずれでも必要な動作を満たせないときは、
[ADR-0026 (sql-schema-generated-queries)](0026-sql-schema-generated-queries.ja.md) に従って固定 SQL を使う。

## 影響

### ポジティブな影響

- 呼び出し元は、生成された列の型を使って PostgreSQL 固有の式と句を組み立てられる。
- 拡張ごとに、SQL の組み立てと、その書き方を認める検査をレビューできる。

### ネガティブな影響

- 新しい書き方を足すごとに、GORM、Gen、PostgreSQL の更新に合わせて保守する関数と検査が増える。
- 書き方を比較するために、実際の利用に近いデータで計測が必要になる場合がある。

## 検討した代替案

### 標準の DAO API のみを使う

標準の書き方で読みやすい SQL を発行し、実行時間の要件も満たせる場合は、その書き方を優先する。
`UNION` や `LATERAL` 結合を置き換えると SQL の意図が読み取りにくくなる、または実行計画に無視できない影響がある場合は、
拡張を追加する理由になる。

### GORM の句の拡張ライブラリを使う

`gorm-extra-clause-plugin` は CTE や `UNION` を提供する。SQL を文字列で受け取る API は検査が確かめる型付き入力の範囲外にあるため、
このリポジトリで必要な拡張を絞って保守する。

## 補足

- パッケージ: `internal/infrastructure/rdb/daoexpr/`。
- 実装とテストの規則は [Infrastructure RDB README](../../internal/infrastructure/rdb/README.ja.md#daoexpr) に記載する。
