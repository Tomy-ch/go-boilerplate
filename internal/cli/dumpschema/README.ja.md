# dump-schema

`pg_dump` を使用してデータベーススキーマをダンプし、psql のメタコマンド、バージョンのコメント、空行を出力から除去します。結果は `make go-dao-typecheck-ci` が読みます。

## コマンド

```text
dump-schema [flags]
```

## フラグ

|フラグ|デフォルト|説明|
|---|---|---|
|`--work-dir`|`/app`|作業ディレクトリ（プロジェクトルート）|

## 使い方

```bash
./server dump-schema

./server dump-schema --work-dir /app
```

## 注意点

- 出力先は `database/gen/schema.gen.sql` です。
- `pg_dump` が `PATH` 上に存在し、アプリケーションの DSN でデータベースに接続できる必要があります。
- 次の行は出力から自動的に除去されます: `\` で始まる行（psql メタコマンド）、`-- Dumped from database version` / `-- Dumped by pg_dump version` のバージョンコメント行、およびすべての空行（空白のみ・空の行）。
- デフォルトの `pg_dump` フラグ: `--schema-only --no-owner --no-privileges --format=plain`。
