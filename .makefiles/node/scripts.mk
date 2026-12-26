## Node 補助スクリプト(TypeScript)のテスト/型検査コマンド群
#
# テストはカバレッジ閾値（scripts/vitest.config.mts の thresholds）まで見るため、判定分岐を
# 足してテストを書き忘れた変更をここで止められる。
# -----Dockerコンテナ内で実行するコマンド群-----
.PHONY: scripts-test ## 補助スクリプト(scripts/**/*.ts)のテストをカバレッジ付き・キャッシュ無効で実行する
.PHONY: scripts-typecheck ## 補助スクリプト(scripts/**/*.ts)の型検査を実行する
# -----CI内で実行するコマンド群-----
.PHONY: scripts-test-ci ## 補助スクリプトのテストをカバレッジ付き・キャッシュ無効で実行する（CI用）
.PHONY: scripts-typecheck-ci ## 補助スクリプトの型検査を実行する（CI用）

# -----Dockerコンテナ内で実行するコマンド群-----
scripts-test:
	@echo "🔍 補助スクリプトのテスト（カバレッジ付き）を開始します..."
	@docker compose run --rm node_tool_runner make scripts-test-ci
	@echo "✅ 補助スクリプトのテストが完了しました。"

scripts-typecheck:
	@echo "🔍 補助スクリプトの型検査を開始します..."
	@docker compose run --rm node_tool_runner make scripts-typecheck-ci
	@echo "✅ 補助スクリプトの型検査が完了しました。"

# -----CI内で実行するコマンド群-----
# vitest / tsc は設定ファイルと同じ scripts/ を起動位置とするため、設定の探索も走査範囲も
# 呼び出し元のカレントディレクトリに左右されない。
scripts-test-ci:
	$(PNPM_SCRIPTS) test

scripts-typecheck-ci:
	$(PNPM_SCRIPTS) typecheck
