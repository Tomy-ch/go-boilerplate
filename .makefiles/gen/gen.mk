## 生成関連のコマンドの一括実行コマンド群
.PHONY: gen ## 各種ドキュメントやコードを生成します
.PHONY: gen-api ## API関連のドキュメントやコードを生成します
.PHONY: gen-docs ## ドキュメント関連の生成を行います
.PHONY: gen-all-docs ## ドキュメント関連の生成を全て行います
.PHONY: gen-query ## SQLCのコード、DAO、DBスキーマHTMLの生成を行う
.PHONY: gen-query-repo ## ドメイン用のSQLCのコード生成を行う
.PHONY: gen-query-qs ## クエリサービス用のSQLCのコード生成を行う
.PHONY: gen-query-sysq ## システムクエリ用のSQLCのコード生成を行う
.PHONY: gen-query-locked ## gen-query の本体（ロックを持つ make から呼ぶ）
.PHONY: gen-query-repo-locked ## gen-query-repo の本体（ロックを持つ make から呼ぶ）
.PHONY: gen-query-qs-locked ## gen-query-qs の本体（ロックを持つ make から呼ぶ）
.PHONY: gen-query-sysq-locked ## gen-query-sysq の本体（ロックを持つ make から呼ぶ）

gen:
	@echo "🔄 各種ドキュメントやコードの生成します..."
	@$(MAKE) gen-api
	@$(MAKE) gen-query
	@$(MAKE) gen-docs
	@echo "✅ 各種ドキュメントやコードの生成が完了しました。"

gen-api:
	@$(MAKE) gen-bundle-oapi
	@$(MAKE) gen-api-docs
	@$(MAKE) gen-go-code

gen-docs:
	@$(MAKE) gen-portal-docs
	@$(MAKE) gen-docs-json

gen-all-docs:
	@$(MAKE) gen-api-docs
	@$(MAKE) gen-db-schema
	@$(MAKE) gen-docs
	@$(MAKE) gen-test-repo

# DB の作り直しから生成物の書き出しまでを、1 つのロックで囲む（with_schema_gen は database/gen.mk）。
gen-query gen-query-repo gen-query-qs gen-query-sysq:
	@$(call with_schema_gen,$@-locked)

gen-query-locked:
	@$(require_schema_gen)
	@echo "🔄 SQLCのコード、DAO、DBスキーマHTMLを生成します..."
	@# 1 回の make に渡し、共通の前提 schema-gen-db-locked による作り直しを 1 度で済ませる。
	@$(MAKE) dump-schema-locked gen-db-schema-locked gen-dao-locked
	@$(MAKE) merge-dml
	@$(MAKE) gen-sqlc
	@$(MAKE) fmt
	@echo "✅ SQLCのコード、DAO、DBスキーマHTMLの生成が完了しました。"

gen-query-repo-locked:
	@$(require_schema_gen)
	@echo "🔄 ドメイン用のSQLCコードを生成します..."
	@$(MAKE) dump-schema-locked
	@$(MAKE) merge-dml-repo
	@$(MAKE) gen-sqlc
	@$(MAKE) fmt
	@echo "✅ ドメイン用のSQLCコード生成が完了しました。"

gen-query-qs-locked:
	@$(require_schema_gen)
	@echo "🔄 クエリサービス用のSQLCコードを生成します..."
	@$(MAKE) dump-schema-locked
	@$(MAKE) merge-dml-qs
	@$(MAKE) gen-sqlc
	@$(MAKE) fmt
	@echo "✅ クエリサービス用のSQLCコード生成が完了しました。"

gen-query-sysq-locked:
	@$(require_schema_gen)
	@echo "🔄 システムクエリ用のSQLCコードを生成します..."
	@$(MAKE) dump-schema-locked
	@$(MAKE) merge-dml-sysq
	@$(MAKE) gen-sqlc
	@$(MAKE) fmt
	@echo "✅ システムクエリ用のSQLCコード生成が完了しました。"
