## tx 所有権 PoC（#1830）と PostgreSQL 固有機能の PoC（#1832）の検査
.PHONY: gen-gormpoc ## PoC の DAO を、所有しているスロットの test データベースから逆生成する
.PHONY: gen-gormpoc-ci ## CI用: PoC の DAO を逆生成して上書きする（接続先は GORMPOC_DB_TEST / GORMPOC_DB_NAME_TEST）
.PHONY: go-test-txpoc-ci ## CI用: PoC の実測テスト、通常のカバレッジ対象から外れる apperror のテスト、dbguard のテストを実行
.PHONY: txpoc-evidence-verify-ci ## CI用: PoC の生の証跡を期待値と照合し、許可した項目だけを検査済みの JSON に写す
.PHONY: go-test-pgpoc-ci ## CI用: PostgreSQL 固有機能の PoC の実測テストを実行
.PHONY: pgpoc-verify-ci ## CI用: PostgreSQL 固有機能の PoC の記録を期待値と照合し、区分を付けた JSON を書く

TXPOC_RAW_DIR ?= tmp/txpoc/raw
TXPOC_VERIFIED ?= tmp/txpoc/verified.json
TXPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/expectations.json
PGPOC_RAW_DIR ?= tmp/pgpoc/raw
PGPOC_TEST_LOG ?= tmp/pgpoc/go-test.json
PGPOC_VERIFIED ?= tmp/pgpoc/verified.json
PGPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/pg_expectations.json

# 子の make を挟むと、呼び出し側がコマンドラインで渡した同名の変数が照合済みの値に勝つため、生成器を直接起動する。
gen-gormpoc: require-db-owner
	@$(LOAD_SLOT); $(DB_SLOT_ENV); \
		if [ -z "$$DB_TEST" ] || [ "$$DB_TEST" != "$$DB_NAME_TEST" ]; then \
			echo "❌ 接続先を確定できません（DB_TEST='$$DB_TEST' DB_NAME_TEST='$$DB_NAME_TEST'）"; exit 1; \
		fi; \
		DB_HOST=localhost DB_PORT=5432 GORMPOC_DB_TEST="$$DB_TEST" GORMPOC_DB_NAME_TEST="$$DB_NAME_TEST" \
			go run ./scripts/app/gormgen

gen-gormpoc-ci:
	go run ./scripts/app/gormgen

go-test-txpoc-ci:
	@rm -rf $(TXPOC_RAW_DIR) && mkdir -p $(TXPOC_RAW_DIR)
	go test -race -count=1 -json -run '^TestTxPoC' \
		./internal/infrastructure/rdb/txpoc/ ./internal/di/module/ \
		-args -txpoc.evidence-dir=$(abspath $(TXPOC_RAW_DIR)) > $(TXPOC_RAW_DIR)/../go-test.json
	go test -race -count=1 ./internal/apperror/... ./internal/infrastructure/rdb/gormpoc/dbguard/...

txpoc-evidence-verify-ci:
	@mkdir -p $(dir $(TXPOC_VERIFIED))
	go run ./internal/infrastructure/rdb/txpoc/cmd/txpocverify $(TXPOC_EXPECTATIONS) $(TXPOC_RAW_DIR) $(TXPOC_VERIFIED)

go-test-pgpoc-ci:
	@rm -rf $(PGPOC_RAW_DIR) && mkdir -p $(PGPOC_RAW_DIR) $(dir $(PGPOC_TEST_LOG))
	go test -race -count=1 -parallel 2 -json -run '^TestPgPoC' ./internal/infrastructure/rdb/txpoc/ \
		-args -txpoc.pg-evidence-dir=$(abspath $(PGPOC_RAW_DIR)) > $(PGPOC_TEST_LOG)

pgpoc-verify-ci:
	@rm -f $(PGPOC_VERIFIED) && mkdir -p $(dir $(PGPOC_VERIFIED))
	go run ./internal/infrastructure/rdb/txpoc/cmd/pgpocverify \
		$(PGPOC_EXPECTATIONS) $(PGPOC_TEST_LOG) $(PGPOC_RAW_DIR) $(PGPOC_VERIFIED)
