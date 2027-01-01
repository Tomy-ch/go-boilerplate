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

## 既存の環境を、分けた役割へ移す

migration とアプリは、別々のデータベースの役割でつなぎます（[ADR-0033 (separate-database-roles)](../docs/adr/0033-separate-database-roles.ja.md)）。これまで 1 つの役割で migration を流してきたデータベースは、次の順で 1 度だけ移します。手元のデータベースでは、`make db-init` がすべてを行い、データも作り直します。

下の `app_owner` と `app` は名前の例です。`app_readwrite` は、migration が権限を与える相手なので固定です。下の文は PostgreSQL 16 以降のための物です。

1. **前提を確かめる。**
    - 表を移すには、今の所有者の権利と、新しい所有者へ `SET ROLE` できることが要る。データベースを移すには `CREATEDB` も要る。新しい所有者には `public` スキーマの `CREATE` が要り、データベースの所有者は既定でこれを持つ。
    - `PUBLIC` が `public` スキーマの `CREATE` を持っていてはならない。PostgreSQL 14 以前から上げたクラスタには、残っていることがある。
    - アプリの役割には、データベースの `CONNECT` と、`public` スキーマの `USAGE` が要る。既定では `PUBLIC` が両方を持つ。環境でこれらを外しているなら、`app_readwrite` に与える。
    - `app_readwrite` という名前の役割が既に在るなら、ログインできず、`SUPERUSER` や `CREATEROLE` などの属性を持たず、どの役割にも入っておらず、知らない役割が入っていないこと。
2. **役割を作る。** `app_readwrite` は `NOLOGIN`、所有者は `LOGIN`、アプリの役割は `LOGIN` で `app_readwrite` にだけ入れる。今の所有者が superuser でなければ、`GRANT app_owner TO <current owner> WITH INHERIT TRUE, SET TRUE` で、新しい所有者の役割に入れる。これで、手順 3 のロックを除き、動いているアプリは次の手順の間も表を使える。
3. **所有を移す。** 1 つのトランザクションで、`ALTER DATABASE <name> OWNER TO app_owner` と、`schema_migrations` を含む `public` のすべての表に対する `ALTER TABLE <table> OWNER TO app_owner` を流す。列に属する sequence は、表と一緒に移る。`REASSIGN OWNED BY postgres` は使えない。`postgres` は、システムに要る物も所有しているため。トランザクションが確定するまで、移した表に対するアプリの文は待ち、`DB_LOCK_TIMEOUT` より長く待った文は失敗する。
4. **新しい所有者で `migrate-up` を流す。** これで、アプリに権限が付く。
5. **アプリの資格情報を差し替えて** 再起動し、手順 2 で入れた所属を外す。元の役割が新しい役割を作った場合は、その `ADMIN` が残り、自分をもう一度入れられる。そのため、元の役割でつなぎ続ける物を残さない。

`app_readwrite` が無く、migration を流す役割がそれを作れないと、`migrate-up` は止まり、版に `dirty` の印が残る。役割を作っても、印は消えない。役割を作り、`schema_migrations` の `version` を 1 つ前に、`dirty` を `false` に戻してから、`migrate-up` をもう一度流す。

## 詳細

- [migrations/README.ja.md](migrations/README.ja.md) — マイグレーションのルールと命名規則
- [seed/README.ja.md](seed/README.ja.md) — シードデータの目的と注意点
