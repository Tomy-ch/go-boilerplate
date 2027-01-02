## 生成関連のコマンドの一括実行コマンド群
.PHONY: gen ## 各種ドキュメントやコードを生成します
.PHONY: gen-api ## API関連のドキュメントやコードを生成します
.PHONY: gen-docs ## ドキュメント関連の生成を行います
.PHONY: gen-all-docs ## ドキュメント関連の生成を全て行います
.PHONY: gen-query ## DAO、DBスキーマのSQLダンプとHTMLの生成を行う
.PHONY: gen-query-locked ## gen-query の本体（ロックを持つ make から呼ぶ）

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
gen-query:
	@$(call with_schema_gen,$@-locked)

gen-query-locked:
	@$(require_schema_gen)
	@echo "🔄 DAO、DBスキーマのSQLダンプとHTMLを生成します..."
	@$(MAKE) dump-schema-locked gen-db-schema-locked gen-dao-locked
	@$(MAKE) fmt
	@echo "✅ DAO、DBスキーマのSQLダンプとHTMLの生成が完了しました。"
