## GitHub Actions に対するLintコマンド群
# -----Dockerコンテナ内で実行するコマンド群-----
.PHONY: actions-lint ## GitHub Actions 定義(ワークフロー)のLintを実行（actionlint + composite action の run シェル検査 + workflow の検査群）
.PHONY: actions-shellcheck ## composite action の run シェルを shellcheck で検査
.PHONY: shell-lint ## リポジトリ内の *.sh を shellcheck で検査
.PHONY: actions-comment-secret-lint ## upsert-pr-comment を使うジョブへの secret 混入検査のみを実行
.PHONY: actions-comment-fence-lint ## PRコメント本文のフェンス検査(固定長フェンス/実装一致/補間span)のみを実行
.PHONY: actions-cutoff-lint ## ジョブ打ち切り時の振る舞い(timeout-minutes / PRコメントの always())検査のみを実行
.PHONY: actions-mise-pin-lint ## setup-mise の版 / digest / キャッシュキーの整合を検査
.PHONY: required-check-lint ## Ruleset の required context を報告する job と、その pull_request 起動条件を検査
# -----CI内で実行するコマンド群-----
.PHONY: actions-lint-ci ## GitHub Actions 定義のLintを実行(CI用)
.PHONY: actions-actionlint-ci ## actionlint でワークフロー定義をLint(CI用)
.PHONY: actions-shellcheck-ci ## composite action の run シェルを shellcheck で検査(CI用)
.PHONY: shell-lint-ci ## リポジトリ内の *.sh を shellcheck で検査(CI用)
.PHONY: actions-comment-secret-lint-ci ## upsert-pr-comment を使うジョブへの secret 混入を検査(CI用)
.PHONY: actions-comment-fence-lint-ci ## PRコメント本文のフェンス(固定長フェンス/実装一致/補間span)を検査(CI用)
.PHONY: actions-workflow-lint-ci ## workflow の検査 5 種をまとめて実行(CI用)
.PHONY: actions-cutoff-lint-ci ## ジョブ打ち切り時の振る舞いを検査(CI用)
.PHONY: actions-mise-pin-lint-ci ## setup-mise の版 / digest / キャッシュキーの整合を検査(CI用)
.PHONY: required-check-lint-ci ## Ruleset の required context を報告する job と、その pull_request 起動条件を検査(CI用)

# -----Dockerコンテナ内で実行するコマンド群-----
# actionlint と shellcheck は固定した版がコンテナにある。workflow の検査はコンテナが要らず、ホストで動く。
actions-lint:
	@docker compose run --rm go_tool_runner make actions-actionlint-ci
	@docker compose run --rm go_tool_runner make actions-shellcheck-ci shell-lint-ci pr-checks-check
	@$(MAKE) actions-workflow-lint-ci

actions-shellcheck:
	@docker compose run --rm go_tool_runner make actions-shellcheck-ci

shell-lint:
	@docker compose run --rm go_tool_runner make shell-lint-ci

actions-comment-secret-lint: actions-comment-secret-lint-ci

actions-comment-fence-lint: actions-comment-fence-lint-ci

actions-cutoff-lint: actions-cutoff-lint-ci

actions-mise-pin-lint: actions-mise-pin-lint-ci

required-check-lint: required-check-lint-ci

# -----CI内で実行するコマンド群-----
actions-lint-ci: actions-actionlint-ci actions-shellcheck-ci shell-lint-ci pr-checks-check actions-workflow-lint-ci

# actionlint → shellcheck → workflow の検査の順序は入れ替えない
# （理由は .makefiles/README.md の actions-lint-ci 行）。
actions-workflow-lint-ci: actions-comment-secret-lint-ci actions-comment-fence-lint-ci actions-cutoff-lint-ci actions-mise-pin-lint-ci required-check-lint-ci

actions-actionlint-ci:
	actionlint

actions-shellcheck-ci:
	go run ./scripts/workflow/actions-shellcheck

# composite action の中の run は actions-shellcheck が見る。こちらは、ファイルとして置かれた
# シェル（フック・セットアップ・スキル同梱・コンテナの init）を見る。
shell-lint-ci:
	go run ./scripts/workflow/shell-lint

# actionlint は「upsert-pr-comment を使うジョブに secret を渡すな」という規約を表現できない。
actions-comment-secret-lint-ci:
	go run ./scripts/workflow/pr-comment-secret-lint

# actionlint は「PR コメント本文のフェンスを固定長にするな」「素通し経路で span へ値を補間するな」
# という規約を表現できない。
actions-comment-fence-lint-ci:
	go run ./scripts/workflow/pr-comment-fence-lint

# actionlint は「打ち切られたジョブでも PR に結果を残せ」「全ジョブに timeout-minutes を置け」という規約を表現できない。
actions-cutoff-lint-ci:
	go run ./scripts/workflow/actions-cutoff-lint

actions-mise-pin-lint-ci:
	go run ./scripts/workflow/actions-mise-pin-lint

required-check-lint-ci:
	go run ./scripts/workflow/required-check-lint
