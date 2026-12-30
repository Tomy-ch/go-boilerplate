> これは [README.md](README.md) の日本語訳です。英語版が正典であり、このファイルへの直接編集はしません。更新は `README.md` から反映します。

# `.codex/` — このリポジトリの Codex 設定

このディレクトリには、リポジトリとともに配布する Codex 設定を置きます。プロジェクト既定値、再利用可能なスキル、読み取り専用のエージェント役割、および scaffold / 検証ワークフローで使う spec テンプレートが含まれます。信頼した clone には、個人の認証情報やアカウント設定を含めずに、同じリポジトリレベルの開発ワークフローが提供されます。

## `AGENTS.md` との関係

[`AGENTS.md`](../AGENTS.md) は人間が管理する運用契約です。エージェントが変更できる範囲、保護対象、アーキテクチャ境界、Git ルール、検証要件を定めます。このディレクトリを利用または変更する前に読みます。

`config.toml` はこの scaffold が意図する Codex の運用方針を記録するものであり、リポジトリレベルの読み込み設定ではありません。`codex-cli 0.145.0` での計測時点では、Codex はプロジェクトレベルの設定を自動読み込みしません。値を適用するには、`-c key=value` を渡す、`--profile` でレイヤーする、または `~/.codex/config.toml` に反映します。Codex の有効な既定値はこの意図した方針と一致しているため、現在このファイルが読み込まれないことによる設定誤りはありません。生成物の保護、禁止する Git 操作、リポジトリの変更範囲といった細かな安全規約は重複させず、`AGENTS.md` を正典とします。

## 構成

| パス | 用途 |
| --- | --- |
| `config.toml` | sandbox ポリシー、承認ポリシー、有効な機能を記録した Codex の運用方針です。Codex はこれを自動読み込みしないため、`-c`、`--profile`、または `~/.codex/config.toml` で適用します。 |
| `skills/<name>/` | 再利用可能なワークフローです。各スキルは英語正典の `SKILL.md` を持ち、`agents/openai.yaml` は Codex の UI メタデータを提供します。一部のスキルは `scripts/` や `prompts/` を同梱します。 |
| `agents/` | 層別監査やレビュー検証のような、読み取り専用の並列作業の役割定義です。統合スキルは委譲可能な場合にこれらを使い、そうでない場合は同じ役割の指示をインラインで実行します。 |
| `hooks.json` | プロジェクトのフックです。doc-router フックは `apply_patch` の対象パスを共通ルータへ渡し、それを統べる文書を名指させます。 |
| `scaffold-spec/` | `new-spec-*`、`verify-spec`、`scaffold-*` スキルが実行時に読む spec 形式定義です。ここを更新すると、形式をスキルに重複させず共有形式を変更できます。 |

## Graphify

[graphify-code](skills/graphify-code/SKILL.md) に従って、グラフの選択、鮮度の確認、呼び出し元や影響範囲の探索を行います。問い合わせ用ラッパーは結果を直接表示します。検索語と、ローカルまたは共有グラフのパスを指定します。

```bash
sh .codex/scripts/make-ai.sh graphify-query Q="transaction boundary" GRAPH=graphify-out/shared/graph.json
```

## 初回セットアップ

個人用ツールのインストールと認証は、このリポジトリ外で行います。認証情報、トークン、利用者固有の MCP 設定をここへ commit しません。

```bash
codex login
gh auth login       # GitHub を使うスキルで必要
make install-tools  # リポジトリで固定したホスト用ツールを導入
```

コンテナ化したツールやデータベースを使うワークフローには Docker が必要です。プロジェクトの検証コマンドは、リポジトリルートのドキュメントと `AGENTS.md` に従います。

`sh .codex/scripts/install-locked.sh mise` も `make install-tools` を使い、[`mise.toml`](../mise.toml) のホスト用ツールを導入します。

MCP サーバー、個人のモデル設定、アカウント固有の plugin は、利用者の Codex 設定に置きます。すべての信頼した clone が必要とし、かつ秘密情報やマシン固有の値を含まない場合に限り、プロジェクトレベルの integration を追加します。

### 推奨する外部スキル

本リポジトリは `graphify`（`/graphify`）を公式に推奨します。何をするツールかは [`.claude/README.md`](../.claude/README.md) を参照してください。user スコープ（`~/.codex/skills/graphify/`）へ入るため、信頼した clone には含まれません。

Codex と Claude Code の両方を 1 つの bootstrap で導入し、バージョンは `python/graphify.in` の pin を読みます。

```bash
make graphify-install
```

スクリプトが `.claude/` にあるのは、本リポジトリがエージェント用スクリプトをそこへ置いているだけの理由で、対象は全アシスタントです。運用上の注意（グラフの除外対象、ローカル完結のコマンドと LLM API を呼ぶコマンドの区別、uninstall の消し残り）は [`.claude/README.md`](../.claude/README.md) に、バージョン昇格の手続きは [`docs/design/security.md`](../docs/design/security.md) にあります。

## 規約

- **英語が正典です。** スキルと設定の本文は英語で記述します。実行時にユーザーへ見せる出力は、`AGENTS.md` に従い既定で日本語です。
- **リポジトリのスキル作成・更新には `$manage-skill` を使います。** スキルは簡潔に保ち、決定的で再利用する処理は prompt に重複させず同梱スクリプトへ置きます。
- **エージェントの役割は狭く、読み取り専用に保ちます。** 統合スキルがユーザー承認と書き込みを担当するため、委譲作業を安全に並列実行できます。
- **スキルとエージェント役割は `.claude/` と 1:1 に対応し、`make md-skill-lint` がそれを強制します。** 検査するのは存在だけです（本文はコピーではなく意味ポートのため）。意図的に片側だけへ置くスキルの登録手順は [`scripts/lint/README.md`](../scripts/lint/README.md)（Skill Lint 節）にあります。
- **利用可能なワークフローの確認には `$tool-map` を使います。** リポジトリローカルのスキル、エージェント役割、相互参照を一覧化します。
- **個人設定をここへ置きません。** モデル設定、認証情報、個人用 MCP サーバー、その他のマシン固有の既定値は `~/.codex/` を使います。
