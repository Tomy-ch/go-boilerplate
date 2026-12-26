# Tools コンテナ

プロジェクトの**コード生成・バンドル用ツールコンテナ**を定義する Dockerfile です。マルチステージビルドにより Go / Node.js / Python のツール環境を提供します。

## 役割

`docker/tools/Dockerfile` はビルドで必要となるすべてのコード生成・lint・セキュリティ・ドキュメント生成ツールを、言語ごとに 1 ステージずつ隔離したランナーイメージにパッケージングします。開発者と CI はこれらのコンテナを `make` ターゲット（`make gen-api` / `make gen-query` / `make sql-lint` 等）経由で起動するため、誰も Node / Python ツールチェインや個々のツールをローカルにインストールする必要がありません。ホストには Go が要ります。ランナーを起動する前に、`make` が `scripts/toolchain/tool-image` を実行するためです。マシン間でツールバージョンが再現可能になり、生成物が既知のツールチェインに固定されます。

## ビルドターゲット

|ターゲット|ベースイメージ|担当範囲|
|---|---|---|
|`go_tools`|`golang:1.27.5-alpine3.24`|Go のコード生成・lint・セキュリティスキャン・ドキュメント生成（[ツール](#go_tools)）|
|`node_tools`|`node:24.22.1-alpine`|OpenAPI バンドル、Markdown / コミットの lint、スクリプトのテスト（[ツール](#node_tools)）|
|`python_tools`|`python:3.14.11-slim`|SQL の lint（[ツール](#python_tools)）|

## go_tools

Go 用のコード生成・lint・セキュリティ・ドキュメント生成ツール：

|ツール|用途|
|---|---|
|`oapi-codegen`|OpenAPI 仕様から Go サーバー / 型を生成|
|`mockgen`|Go interface からモックを生成|
|`sqlc`|SQL から型安全な Go コードを生成|
|`migrate`|データベースマイグレーション CLI|
|`trivy`|脆弱性・設定ミスのスキャナー|
|`actionlint`|GitHub Actions ワークフローの Lint|
|`shellcheck`|シェルスクリプトの Lint|
|`hadolint`|Dockerfile の Lint|
|`gitleaks`|コミットされた認証情報を検出するシークレットスキャナー|
|`godoc`|Go パッケージドキュメントの配信 / 生成|
|`godoc-static`|godoc 出力から静的 HTML を生成|

## node_tools

OpenAPI ドキュメントの処理、lint、TypeScript のスクリプト用のツール：

|ツール|用途|
|---|---|
|`redocly-cli`|OpenAPI YAML のバンドル（`$ref` 解決）と HTML ドキュメント生成|
|`markdownlint-cli2`|ドキュメント用の Markdown リンター（`make md-lint`）|
|`@commitlint/cli`|コミットメッセージのリンター（`make commitlint`。`commit-msg` フックに配線）|
|`js-yaml`|資格情報や課金の要るスキャナを撤去した後の検査が使う YAML 処理|
|`pnpm`|`scripts/` のロックファイルに従って依存パッケージを `/app/scripts/node_modules` にインストールする。|
|`tsx`|リポジトリの TypeScript 補助スクリプト（`scripts/**/*.ts`）をビルドなしで実行する|
|`typescript`|その型検査（`make scripts-typecheck`）|
|`vitest`|補助スクリプトの判定ロジックの単体テスト（`make scripts-test`）|
|`mermaid`|`scripts/lint/mermaid-lint/index.ts` が ` ```mermaid ` フェンスを本物のパーサで構文検証するために使う（`make md-lint`）|
|`linkedom`|`mermaid.parse` を Node で動かすためのヘッドレス DOM。Markdown 内 mermaid の構文 Lint（`scripts/lint/mermaid-lint/index.ts`）で使用|

## python_tools

SQL リンティングツール：

|ツール|用途|
|---|---|
|`sqlfluff`|migration / DML / seed ファイル用の SQL リンター|

他の 2 つのステージと違い、ツール本体は `mise.toml` 由来ではありません。mise が入れるのは `uv` だけで、
`sqlfluff` はその `uv` が [`python/sqlfluff.txt`](../../python/sqlfluff.txt) から `--require-hashes` 付きで
install します。これにより推移依存まで含めてバージョンとハッシュが固定されます
（[ADR-0084 (mise-ssot-drift-gate)](../../docs/adr/0084-mise-ssot-drift-gate.ja.md)）。

## docker-compose サービス

```yaml
go_tool_runner:     # target: go_tools,    profile: generate
node_tool_runner:   # target: node_tools,  profile: generate
python_tool_runner: # target: python_tools, profile: generate
```

すべてのツールランナーはプロジェクトルートを `/app` にマウントし、root で実行します。

### イメージの名前

`make` は、`docker-compose.yaml` に [`compose.yaml`](compose.yaml) を重ねてランナーを起動します。この override が、
各イメージに `localhost/gobp-tools/<target>:<hash>` という名前を付けます。hash はイメージの中身を決めるファイルから作るので、
入力が同じ checkout は 1 つのイメージを共有し、入力が違う checkout は互いのイメージを置き換えません。

[`scripts/toolchain/tool-image`](../../scripts/toolchain/README.ja.md) が hash を計算し、イメージが無ければ組みます。
入力は、この Dockerfile、2 つの compose ファイル、`.dockerignore`、Dockerfile がリポジトリから COPY するすべてのファイルとその権限、
`DOCKER_DEFAULT_PLATFORM` です。3 つのランナーは同じ hash を使います。

組み立ては、使い捨ての名前で行います。道具は、組んだ後に入力の hash を計算し直し、変わっていないときだけ共有の名前を付けます。
だから、確かめていないイメージを、ほかの checkout が使うことはありません。

- **`COPY` は 1 行に、ファイルのパスをそのまま書いてください。** `ADD`、glob、変数、ディレクトリ、外部のイメージからの
  `COPY --from` など、読み取れない書き方があると、道具は失敗します。`make compose-lint` がこれを検査します。
- **どのランナーを起動するときも、すべての入力が要ります。** lockfile が無いと、それを作り直すターゲットも起動できません。
  先に、そのファイルを Git から戻してください。
- **`make` が読む compose ファイルは、この 2 つだけです。** `COMPOSE_FILE` など手元の override は、ランナーには効きません。
- **イメージは名前で信用します。** ディストリビューションの新しいパッケージのような、入力の外の変化では組み直しません。
  取り込むには `make tool-runners-build-clean` を実行します。
- **古いイメージは残ります。** 入力を変えるたびに、前のイメージが残ります。`docker image ls 'localhost/gobp-tools/*'` で
  一覧を出し、どの checkout も使わないものを `docker image rm` で消します。
- **素の `docker compose run go_tool_runner` は、このイメージを使いません。** Compose のプロジェクトのイメージを使います。
  Compose はそれを 1 度だけ組み、入力が変わっても組み直しません。`make` から起動してください。

## 実行方法

```bash
make gen        # すべてのコード生成を実行
make gen-api    # OpenAPI バンドル + Go コード生成
make gen-query  # sqlc コード生成
```

## ツールを追加する場合

1. 適切な Dockerfile ステージにツールをインストール
2. ステージを増やす場合は、`docker-compose.yaml` に `profiles: [generate]` でサービスを、[`compose.yaml`](compose.yaml) にほかのランナーと同じ 3 つのキーを、`.makefiles/docker/compose.mk` の `TOOL_RUNNERS` にそのサービスを追加
3. 必要に応じて Makefile ターゲットを追加

## 注意点

- すべてのターゲットで作業ディレクトリは `/app`
- Go ツールはビルダーステージでインストールし、ランタイムステージにコピーしてイメージサイズを最小化（`go_tools`）
- `tool` 環境は `mise.toml` と `mise.tool.toml` を読み込みます。PyPI のツールは [python_tools](#python_tools) のハッシュ付き lockfile を使います。
- イメージは `scripts/package.json`、`scripts/pnpm-lock.yaml`、`scripts/pnpm-workspace.yaml` を `/app/scripts` にコピーしてから依存パッケージをインストールする。
