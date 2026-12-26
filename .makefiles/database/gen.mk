## DBに対する生成コマンド群
.PHONY: gen-db-schema ## DBスキーマHTMLをdocs/db-schemaに生成する
# -----Dockerコンテナ内で実行するターゲット-----
.PHONY: dump-schema ## スキーマのダンプを実行
.PHONY: db-ensure ## 指定DBを無ければ作成し、拡張(pg_trgm)を初期化する
# ----CI用ターゲット-----
.PHONY: gen-db-schema-pages-ci ## 公開用のDBスキーマHTMLを一時出力先に生成する
.PHONY: dump-schema-ci ## スキーマのダンプを実行（CI用）

gen-db-schema: require-db-owner
	@echo "🔄 所有している local データベースのスキーマHTMLを生成します..."
	@$(DB_SLOT_ENV); password="$$(docker compose exec -T database printenv POSTGRES_PASSWORD)" || exit 1; \
		SCHEMA_DOCS_DIR="$(CURDIR)/docs/db-schema" SCHEMA_DOCS_NETWORK="$(COMPOSE_PROJECT_NAME)_default" \
		DB_USER=postgres DB_PASSWORD="$$password" $(MAKE) gen-db-schema-pages-ci DB="$$DB_LOCAL"
	@echo "✅ docs/db-schema/index.html に生成しました。"

gen-db-schema-pages-ci:
	@set -eu; \
	: "$${SCHEMA_DOCS_DIR:?公開用の一時出力先を指定してください}"; \
	: "$${SCHEMA_DOCS_NETWORK:?一時データベースのサービスネットワークを指定してください}"; \
	: "$${DB:?一時データベース名を指定してください}"; \
	: "$${DB_USER:?一時データベースのユーザーを指定してください}"; \
	: "$${DB_PASSWORD:?一時データベースのパスワードを指定してください}"; \
	mkdir -p "$$SCHEMA_DOCS_DIR"; \
	docker build --tag gobp-schema-docs docker/schemacrawler; \
	docker run --rm --network "$$SCHEMA_DOCS_NETWORK" \
		--env DB --env DB_USER --env DB_PASSWORD \
		gobp-schema-docs \
		sh -ec 'schemacrawler --server=postgresql --host=database --port=5432 \
			--database="$$DB" --schemas=public --user="$$DB_USER" --password="$$DB_PASSWORD" \
			--info-level=detailed --command=details --output-format=htmlx --output-file=/tmp/schema.html >&2; \
			cat /tmp/schema.html' > "$$SCHEMA_DOCS_DIR/index.html.tmp"; \
	test -s "$$SCHEMA_DOCS_DIR/index.html.tmp"; \
	mv "$$SCHEMA_DOCS_DIR/index.html.tmp" "$$SCHEMA_DOCS_DIR/index.html"

# dump-schema(ローカル) は作業用データベースを避け、当該ブランチの migration だけから再構築した
# 使い捨て DB($(SCHEMA_GEN_DB)) をダンプする。所有者ごとに 1 つ持つ理由まで含め
# docs/maintenance/db-worktree-pool.md「schema-generation isolation」参照。
# ローカル専用のガードで、CI は fresh な postgres service に対し dump-schema-ci を直接呼ぶ。
SCHEMA_GEN_DB ?= $(if $(SLOT),gen_schema_wt$(SLOT),gen_schema)

dump-schema: require-db-owner
	@echo "🔄 スキーマのダンプを実行します（$(SCHEMA_GEN_DB) を migration から再構築してダンプ）..."
	@$(MAKE) db-ensure DB=$(SCHEMA_GEN_DB)
	@$(MAKE) db-drop-tables DB=$(SCHEMA_GEN_DB)
	@$(MAKE) db-migrate-up DB=$(SCHEMA_GEN_DB)
	@docker compose run --rm -e DB_NAME=$(SCHEMA_GEN_DB) go_tool_runner make dump-schema-ci work-dir="$(work-dir)"
	@echo "✅ スキーマのダンプが完了しました。"

# compose 初期化 SQL(docker/database/sql) と同じ拡張で使い捨てスキーマ DB をブートストラップする
# （dbslot の PgxAdmin.SetupDatabase と等価）。timezone は DB コンテナの TZ 由来のクラスタ既定を
# そのまま継承するため、ここでは設定しない。DB コンテナが起動している前提（gen-query と同じ）。
db-ensure: require-db-owner
	@docker compose exec -T database psql -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$(DB)'" | grep -q 1 \
		|| docker compose exec -T database psql -U postgres -c "CREATE DATABASE $(DB)"
	@docker compose exec -T database psql -U postgres -d $(DB) -c "CREATE EXTENSION IF NOT EXISTS pg_trgm;"

# ----CI用ターゲット-----
dump-schema-ci:
	go run ./cmd/ dump-schema --work-dir=$(work-dir)
