## tx 所有権 PoC（#1830）の検査
.PHONY: gen-gormpoc ## PoC の DAO を、所有しているスロットの test データベースから逆生成する
.PHONY: gen-gormpoc-ci ## CI用: PoC の DAO を逆生成して上書きする（接続先は GORMPOC_DB_TEST / GORMPOC_DB_NAME_TEST）
.PHONY: go-test-txpoc-ci ## CI用: PoC の実測テスト、通常のカバレッジ対象から外れる apperror のテスト、dbguard のテストを実行
.PHONY: txpoc-evidence-verify-ci ## CI用: PoC の生の証跡を期待値と照合し、許可した項目だけを検査済みの JSON に写す
.PHONY: go-test-auditpoc-ci ## CI用: SQL の記録の仕組み（#1831）を確かめ、結果を AUDITPOC_RAW_DIR に、照合に使う記録を AUDITPOC_RECORDS_DIR に書く
.PHONY: auditpoc-records-verify-ci ## CI用: SQL の記録を期待値と照合し、すべて一致したときだけ検査済みの JSON を書く
.PHONY: go-test-txpoc-traced-ci ## CI用: 本番の tracer を付けて PoC の実測テストをもう一度実行し、同じ期待値と照合する

AUDITPOC_RAW_DIR ?= tmp/auditpoc/raw
AUDITPOC_RECORDS_DIR ?= tmp/auditpoc/records
# 検査用の文字列。漏れを探すための目印で、秘密ではない。
AUDITPOC_CANARY := auditpoc-canary
# audit_secret_test.go の auditCanaryNumber と同じ値。
AUDITPOC_CANARY_NUMBER := 1831000719
AUDITPOC_VERIFIED ?= tmp/auditpoc/verified.json
AUDITPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/audit_expectations.json
AUDITPOC_TRACED_DIR ?= tmp/auditpoc/traced
TXPOC_RAW_DIR ?= tmp/txpoc/raw
TXPOC_VERIFIED ?= tmp/txpoc/verified.json
TXPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/expectations.json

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

go-test-auditpoc-ci:
	@rm -rf $(AUDITPOC_RAW_DIR) $(AUDITPOC_RECORDS_DIR) && mkdir -p $(AUDITPOC_RAW_DIR) $(AUDITPOC_RECORDS_DIR)
	@go test -race -count=1 -json -run '^TestAuditPoC' ./internal/infrastructure/rdb/txpoc/ \
		-args -txpoc.evidence-dir=$(abspath $(AUDITPOC_RAW_DIR)) -auditpoc.records-dir=$(abspath $(AUDITPOC_RECORDS_DIR)) \
		-auditpoc.canary=$(AUDITPOC_CANARY) \
		> $(AUDITPOC_RAW_DIR)/../go-test.json 2> $(AUDITPOC_RAW_DIR)/../go-test.err

auditpoc-records-verify-ci:
	@if [ ! -s $(AUDITPOC_RAW_DIR)/../go-test.json ]; then echo "❌ 監査の試験の出力がありません"; exit 1; fi
	@grep -rqF -e '$(AUDITPOC_CANARY)' -e '$(AUDITPOC_CANARY_NUMBER)' \
		$(AUDITPOC_RAW_DIR)/.. $(AUDITPOC_RAW_DIR) $(AUDITPOC_RECORDS_DIR); code=$$?; \
		if [ "$$code" -eq 0 ]; then echo "❌ 検査用の値が出力に残っています"; exit 3; fi; \
		if [ "$$code" -ne 1 ]; then echo "❌ 監査の出力を読めません"; exit 1; fi
	@grep -rqE 'postgres(ql)?://' $(AUDITPOC_RAW_DIR); code=$$?; \
		if [ "$$code" -eq 0 ]; then echo "❌ 接続文字列が出力に残っています"; exit 3; fi; \
		if [ "$$code" -ne 1 ]; then echo "❌ 監査の出力を読めません"; exit 1; fi
	@rm -rf $(AUDITPOC_RAW_DIR)/../empty $(AUDITPOC_VERIFIED) && mkdir -p $(AUDITPOC_RAW_DIR)/../empty $(dir $(AUDITPOC_VERIFIED))
	@go build -o $(AUDITPOC_RAW_DIR)/../auditpocverify ./internal/infrastructure/rdb/txpoc/cmd/auditpocverify
	@$(AUDITPOC_RAW_DIR)/../auditpocverify $(AUDITPOC_EXPECTATIONS) $(AUDITPOC_RAW_DIR)/../empty $(AUDITPOC_VERIFIED) 2>/dev/null; code=$$?; \
		if [ "$$code" -ne 2 ] || [ -e $(AUDITPOC_VERIFIED) ]; then echo "❌ 照合器が空の記録を落としませんでした（exit $$code）"; exit 1; fi
	$(AUDITPOC_RAW_DIR)/../auditpocverify $(AUDITPOC_EXPECTATIONS) $(AUDITPOC_RECORDS_DIR) $(AUDITPOC_VERIFIED)

# tracer のフラグは txpoc だけが持つため、di/module は分けて走らせる。
go-test-txpoc-traced-ci:
	@rm -rf $(AUDITPOC_TRACED_DIR) && mkdir -p $(AUDITPOC_TRACED_DIR)/raw
	@go test -race -count=1 -json -run '^TestTxPoC' ./internal/infrastructure/rdb/txpoc/ \
		-args -txpoc.production-tracer -txpoc.evidence-dir=$(abspath $(AUDITPOC_TRACED_DIR)/raw) \
		> $(AUDITPOC_TRACED_DIR)/go-test.json 2> $(AUDITPOC_TRACED_DIR)/go-test.err
	@go test -race -count=1 -json -run '^TestTxPoC' ./internal/di/module/ \
		-args -txpoc.evidence-dir=$(abspath $(AUDITPOC_TRACED_DIR)/raw) \
		>> $(AUDITPOC_TRACED_DIR)/go-test.json 2>> $(AUDITPOC_TRACED_DIR)/go-test.err
	go run ./internal/infrastructure/rdb/txpoc/cmd/txpocverify \
		$(TXPOC_EXPECTATIONS) $(AUDITPOC_TRACED_DIR)/raw $(AUDITPOC_TRACED_DIR)/verified.json
