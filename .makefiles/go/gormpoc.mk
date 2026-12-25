## tx 所有権 PoC（#1830）の検査
.PHONY: go-test-txpoc-ci ## CI用: PoC の実測テスト、通常のカバレッジ対象から外れる apperror のテスト、dbguard のテストを実行
.PHONY: txpoc-evidence-verify-ci ## CI用: PoC の生の証跡を期待値と照合し、許可した項目だけを検査済みの JSON に写す

TXPOC_RAW_DIR ?= tmp/txpoc/raw
TXPOC_VERIFIED ?= tmp/txpoc/verified.json
TXPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/expectations.json

go-test-txpoc-ci:
	@rm -rf $(TXPOC_RAW_DIR) && mkdir -p $(TXPOC_RAW_DIR)
	go test -race -count=1 -json -run '^TestTxPoC' \
		./internal/infrastructure/rdb/txpoc/ ./internal/di/module/ \
		-args -txpoc.evidence-dir=$(abspath $(TXPOC_RAW_DIR)) > $(TXPOC_RAW_DIR)/../go-test.json
	go test -race -count=1 ./internal/apperror/... ./internal/infrastructure/rdb/gormpoc/dbguard/...

txpoc-evidence-verify-ci:
	@mkdir -p $(dir $(TXPOC_VERIFIED))
	go run ./internal/infrastructure/rdb/txpoc/cmd/txpocverify $(TXPOC_EXPECTATIONS) $(TXPOC_RAW_DIR) $(TXPOC_VERIFIED)
