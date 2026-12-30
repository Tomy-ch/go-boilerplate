## DBに対する修正コマンド群
# -----Dockerコンテナ内で実行するコマンド群-----
.PHONY: sql-fix-collation ## データベースのコラテーションを修正
# ----CI用ターゲット-----
.PHONY: sql-fix-collation-ci ## データベースのコラテーションを修正（CI用）

# -----Dockerコンテナ内で実行するコマンド群-----
sql-fix-collation: require-db-owner
	@$(call require_owned_db,$(DB)); \
		echo "🔄 データベースのコラテーションを修正します... (database=$(DB))"; \
		$(call tool_run,go_tool_runner) make sql-fix-collation-ci DB=$(call sh_quote,$(DB))
	@echo "✅ データベースのコラテーション修正が完了しました。 (database=$(DB))"

# ----CI用ターゲット-----
sql-fix-collation-ci:
	$(as_db_admin) go run ./cmd/ fix-collation --database $(call sh_quote,$(DB))
