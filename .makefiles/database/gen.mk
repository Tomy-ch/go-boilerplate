## DBに対する生成コマンド群
.PHONY: gen-db-schema ## DBスキーマHTMLをdocs/db-schemaに生成する
# -----Dockerコンテナ内で実行するターゲット-----
.PHONY: schema-gen-db ## 生成用の使い捨てDBを migration から作り直す
.PHONY: dump-schema ## スキーマのダンプを実行
.PHONY: gen-dao ## GORM Gen の model と DAO を、使い捨てDBから作り直す
.PHONY: schema-gen-db-locked ## schema-gen-db の本体（ロックを持つ make から呼ぶ）
.PHONY: dump-schema-locked ## dump-schema の本体（ロックを持つ make から呼ぶ）
.PHONY: gen-db-schema-locked ## gen-db-schema の本体（ロックを持つ make から呼ぶ）
.PHONY: gen-dao-locked ## gen-dao の本体（ロックを持つ make から呼ぶ）
.PHONY: db-ensure ## 指定DBを無ければ作成し、役割・持ち主・拡張(pg_trgm)を準備する
.PHONY: db-local-ensure ## LocalDBを無ければ作成し、役割・持ち主・拡張を準備する
.PHONY: db-test-ensure ## TestDBを無ければ作成し、役割・持ち主・拡張を準備する
# ----CI用ターゲット-----
.PHONY: gen-db-schema-pages-ci ## 指定した出力先にDBスキーマHTMLを生成する（CI用）
.PHONY: dump-schema-ci ## スキーマのダンプを実行（CI用）
.PHONY: gen-dao-ci ## GORM Gen の model と DAO を、接続先のDBから作り直す（CI用）

# 生成用データベースのロックを持ったまま、$(1) のターゲットを動かす。
override with_schema_gen = $(refuse_ignored_errors)go run ./cmd/ db-slot with-schema-gen -- $(MAKE) $(1)

# SCHEMA_GEN_DB が、with_schema_gen の決めた名前のままで、ロックを持っていることを確かめる。
override require_schema_gen = $(refuse_ignored_errors)go run ./cmd/ db-slot require-schema-gen || exit 1

schema-gen-db dump-schema gen-db-schema gen-dao:
	@$(call with_schema_gen,$@-locked)

gen-db-schema-locked: schema-gen-db-locked
	@$(require_schema_gen); \
		echo "🔄 スキーマHTMLを生成します (database=$$SCHEMA_GEN_DB)..."; \
		SCHEMA_DOCS_DIR="$(CURDIR)/docs/db-schema" SCHEMA_DOCS_NETWORK="$(COMPOSE_PROJECT_NAME)_default" \
		$(MAKE) gen-db-schema-pages-ci DB="$$SCHEMA_GEN_DB"
	@echo "✅ docs/db-schema/index.html に生成しました。"

# --no-info: 生成日時を出力から外す。残すと、変更が無くてもズレの検査が落ちる。
# タグを DB ごとに分ける: デーモンは全 checkout で 1 つで、同じタグだと、別の生成が build した image で図を描き得る。
gen-db-schema-pages-ci:
	@set -eu; \
	: "$${SCHEMA_DOCS_DIR:?出力先を指定してください}"; \
	: "$${SCHEMA_DOCS_NETWORK:?データベースのネットワークを指定してください}"; \
	: "$${DB:?データベース名を指定してください}"; \
	mkdir -p "$$SCHEMA_DOCS_DIR"; \
	docker build --tag "gobp-schema-docs:$$DB" docker/schemacrawler; \
	$(as_db_owner) docker run --rm --network "$$SCHEMA_DOCS_NETWORK" \
		--env DB --env DB_USER --env DB_PASSWORD \
		"gobp-schema-docs:$$DB" \
		sh -ec 'schemacrawler --server=postgresql --host=database --port=5432 \
			--database="$$DB" --schemas=public --user="$$DB_USER" --password="$$DB_PASSWORD" \
			--info-level=detailed --command=details --no-info --output-format=htmlx --output-file=/tmp/schema.html >&2; \
			cat /tmp/schema.html' > "$$SCHEMA_DOCS_DIR/index.html.tmp"; \
	grep -qE '<svg([ >]|$$)' "$$SCHEMA_DOCS_DIR/index.html.tmp" || { echo "❌ 生成したHTMLにER図がありません。" >&2; exit 1; }; \
	mv "$$SCHEMA_DOCS_DIR/index.html.tmp" "$$SCHEMA_DOCS_DIR/index.html"

# 作業用データベースではなく使い捨て DB を読む。理由は docs/maintenance/db-worktree-pool.md
# 「schema-generation isolation」参照。
schema-gen-db-locked:
	@# FORCE を付けない: ロックを取らずに同じ DB を読んでいる接続があれば、切断せずここで止まる。
	@# template0: template1 に手元で足された物を図へ持ち込まない。
	@$(require_schema_gen); set -e; \
		printf '%s\n' "$$SCHEMA_GEN_DB" | grep -qxE 'gen_schema(_wt[0-9]+)?' \
			|| { echo "❌ 生成用のデータベースではないため、作り直しません: '$$SCHEMA_GEN_DB'" >&2; exit 1; }; \
		go run ./cmd/ db-slot require-owner --db "$$SCHEMA_GEN_DB"; \
		echo "🔄 生成用の使い捨てデータベースを migration から作り直します (database=$$SCHEMA_GEN_DB)..."; \
		docker compose exec -T database psql -U postgres -v ON_ERROR_STOP=1 \
			-c "DROP DATABASE IF EXISTS $$SCHEMA_GEN_DB" -c "CREATE DATABASE $$SCHEMA_GEN_DB TEMPLATE template0"
	@# 上と行を分ける: $(MAKE) を含む行は make -n でも実行されるため、DROP と同じ行に置かない。
	@$(require_schema_gen); set -e; \
		$(MAKE) db-ensure DB="$$SCHEMA_GEN_DB"; \
		$(MAKE) db-migrate-up DB="$$SCHEMA_GEN_DB"

dump-schema-locked: schema-gen-db-locked
	@$(require_schema_gen); \
		echo "🔄 スキーマのダンプを実行します (database=$$SCHEMA_GEN_DB)..."; \
		$(call tool_run,go_tool_runner,-e DB_NAME="$$SCHEMA_GEN_DB") make dump-schema-ci work-dir="$(work-dir)"
	@echo "✅ スキーマのダンプが完了しました。"

gen-dao-locked: schema-gen-db-locked
	@$(require_schema_gen); \
		echo "🔄 DAOを生成します (database=$$SCHEMA_GEN_DB)..."; \
		$(call tool_run,go_tool_runner,-e DB_NAME="$$SCHEMA_GEN_DB") make gen-dao-ci
	@echo "✅ DAOの生成が完了しました。"

# timezone は DB コンテナのクラスタ既定を継承するため、データベースごとには設定しない。
db-ensure: require-db-owner
	@$(call require_owned_db,$(DB)); \
		docker compose exec -T database psql -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$(DB)'" | grep -q 1 \
		|| docker compose exec -T database psql -U postgres -c "CREATE DATABASE $(DB)" || exit 1; \
		docker compose exec -T database psql -U postgres -d $(DB) -1 -v ON_ERROR_STOP=1 < docker/database/sql/lib/prepare-database.sql

db-local-ensure: require-db-owner
	@$(call require_role_db,$(DB_LOCAL),local); $(MAKE) db-ensure DB=$(DB_LOCAL)

db-test-ensure: require-db-owner
	@$(call require_role_db,$(DB_TEST),test); $(MAKE) db-ensure DB=$(DB_TEST)

# ----CI用ターゲット-----
dump-schema-ci:
	$(as_db_owner) go run ./cmd/ dump-schema --work-dir=$(work-dir)

gen-dao-ci:
	$(as_db_owner) go run ./scripts/app/dao-gen
