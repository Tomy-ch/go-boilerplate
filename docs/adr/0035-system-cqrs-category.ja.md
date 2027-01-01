---
status: accepted
date: 2026-07-04
deciders: [maintainers]
tags: [persistence, cqrs]
---

# ADR-0035: CQRSの分割の外に位置する第4のデータアクセスカテゴリとしてsystem_cqrsを導入する

## ステータス

accepted

## 背景

`internal/infrastructure/rdb/` の下のデータアクセスのコードは、アーキテクチャ上の役割ごとに整理されている。

| カテゴリ | 目的 |
| --- | --- |
| `repository/` | 集約CRUD（ドメインレイヤーインターフェース） |
| `query_service/` | ユースケース固有の読み込みクエリ（ユースケースレイヤーインターフェース） |
| `command_service/` | 集約ごとの作業に分けられない書き込み（[ADR-0036](0036-commandservice-atomicity-criterion.ja.md)）（ユースケースレイヤーインターフェース） |

これらの3つの役割のいずれにも属さないクエリが存在する。ヘルスチェック・べき等キーの検索・outbox行のポーリングはインフラレベルの操作であり、以下の性質を持つ。

- ユーザー向けのユースケースによって駆動されない
- ドメイン集約に対応しない
- ビジネスフィーチャーに関わらずすべてのデプロイに存在しなければならない

これらのクエリを`repository/`や`query_service/`に強制的に入れることは誤解を招く — ユースケースがインターフェースを宣言しているかどうかに関わらず、集約のオーナーを持たない。専用のカテゴリがその区別を明示的にする。

## 決定

`internal/infrastructure/rdb/system_cqrs/`はシステム運用クエリ（ヘルス検証・べき等性強制・outbox配信・リアルタイム配信の連番の割り当て）のための**第4のデータアクセスカテゴリ**である。ヘルス検証は自分のクエリを持たず、`driver`を通してデータベースへpingする。実装は`persistenceModule`内の専用`system_cqrs`サブモジュール（`internal/di/module/persistence.go`）に登録される。

`system_cqrs`カテゴリは[ADR-0034](0034-lightweight-cqrs.ja.md)で説明したCQRSの読み込み/書き込み分割の明示的な外側に位置する。アプリケーションのビジネスロジックではなくインフラの関心事に対応する。

DAOのクエリと固定のSQLについては、4つのカテゴリすべてが同じ規則に従う（[ADR-0026](0026-sql-schema-generated-queries.ja.md)）。生成したDAOの分け方はこれと異なり、テーブルで分ける。`dao/gen/system/`はべき等性・outbox・リアルタイム配信が使うテーブルを持ち、`dao/gen/app/`は生成対象のほかのすべてのテーブルを持つ（[ADR-0029](0029-dao-from-migrated-database.ja.md)）。カテゴリはクエリが何のためのものかを表し、DAOの分け方は、アプリケーションのテーブルをすべて取り除いたときにどのテーブルが残るかを表す。

## 影響

### ポジティブな影響

- システム運用クエリがアプリケーションのクエリから分けて置かれ、`repository/`を読む人がヘルスチェックやべき等性書き込みに出会わない。
- インフラ実装（ヘルスチェック・べき等性・outbox）がRepositoryやQueryServiceモジュールを汚染することなく専用のDIサブモジュールに明確に登録される。
- 4つのデータアクセスカテゴリが`persistenceModule`内の4つのサブモジュールに直接対応し、ディレクトリとDIの配線が同じ構造になる。

### ネガティブな影響

- 新しいクエリを配置する際に開発者が4カテゴリモデルを把握しなければならず、2カテゴリまたはフラットモデルと比較して認知オーバーヘッドが増える。
- `system_cqrs`という名称は読み込み専用に聞こえるが、べき等性書き込みとoutboxの挿入を含む。「インフラ運用」という言葉の方が正確だが長い。

## 検討した代替案

### システムクエリをrepository/にマージする

シンプルな構造だが、`repository/` はドメイン集約と厳密な 1:1 構造を維持しているため、集約のオーナーを持たないシステム運用上の関心事をここに置くべきではない。ドメイン集約の関心事とインフラ運用の関心事を混在させる。ヘルスチェックとべき等キーは集約を持たない。それらを`repository/`に置くことは誤解を招きRepositoryの概念の一貫性を損なう。

### 単一のinfrastructure/カテゴリ

より汎用的 — CQRS以外のすべてのクエリを1か所に置く。4カテゴリモデルが提供するロールごとの明確さが失われ、どのクエリがドメイン関連かインフラ関連かが不明瞭になる。

### 専用のカテゴリなし（システムクエリを`rdb/`の直下に置く）

ディレクトリが1つ減る。上の2つと同じ理由で却下した。これらのクエリがどの集約にも属さないことを示すものがなくなり、読む人が1つずつ見分けなければならなくなる。

## 補足

- Source: [`internal/infrastructure/rdb/README.md`](../../internal/infrastructure/rdb/README.ja.md)の§ "Directory Structure"。
- Source: [`internal/infrastructure/rdb/system_cqrs/README.md`](../../internal/infrastructure/rdb/system_cqrs/README.ja.md)。
- DI登録: [`internal/di/module/persistence.go`](../../internal/di/module/persistence.go)。
- 関連: [ADR-0034](0034-lightweight-cqrs.ja.md)（system_cqrsが外側に位置するCQRS分割）；[ADR-0029](0029-dao-from-migrated-database.ja.md)（DAOの生成方法）。
