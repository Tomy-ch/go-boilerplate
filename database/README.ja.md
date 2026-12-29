# database

`database/` は、**データベース関連のすべての成果物**を格納するディレクトリです。

マイグレーション、シードデータ、運用 SQL、および生成したスキーマダンプを管理します。

## サブディレクトリの役割

|ディレクトリ|内容|生成コマンド|編集|
|---|---|---|---|
|`migrations/`|スキーマ定義（CREATE TABLE 等）|`make new-migrate-<name>`|手動作成|
|`seed/`|開発・テスト用の初期データ|—|手動作成|
|`gen/`|マイグレーション適用後のデータベースのスキーマダンプ|`make gen-query`|**編集禁止**|
|`maintenance/`|migration の系列外で手動実行する運用 SQL|—|手動|

## データのライフサイクル

```mermaid
flowchart LR
    migrations["migrations/"]
    db["使い捨てデータベース"]
    gen["gen/"]
    page["docs/db-schema/"]
    dao["internal/infrastructure/rdb/dao/gen/"]

    migrations -->|"適用"| db
    db -->|"dump-schema"| gen
    db -->|"gen-db-schema"| page
    db -->|"gen-dao"| dao
```

1. `migrations/` でスキーマを定義
2. `make gen-query` を実行。マイグレーションを使い捨てデータベースへ適用し、スキーマダンプを `gen/` に、スキーマのページを `docs/db-schema/` に、model と DAO を `internal/infrastructure/rdb/dao/gen/` に書き出す
3. `internal/infrastructure/rdb/` に、DAO を使ってクエリを Go で記述

## 関連コマンド

|コマンド|説明|
|---|---|
|`make db-migrate-up DB=<name>`|マイグレーション適用|
|`make db-migrate-down DB=<name>`|マイグレーションロールバック|
|`make new-migrate-<name>`|新規マイグレーションファイル生成|
|`make gen-query`|スキーマダンプ + DB スキーマのページ + DAO の生成|
|`make db-seed`|シードデータ投入|

## 詳細

- [migrations/README.ja.md](migrations/README.ja.md) — マイグレーションのルールと命名規則
- [seed/README.ja.md](seed/README.ja.md) — シードデータの目的と注意点
