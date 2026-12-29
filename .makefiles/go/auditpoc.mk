## SQL の監査（#1831）の検査
.PHONY: go-test-auditpoc-ci ## CI用: SQL の記録の仕組み（#1831）を確かめ、結果を AUDITPOC_RAW_DIR に、照合に使う記録を AUDITPOC_RECORDS_DIR に書く
.PHONY: auditpoc-records-verify-ci ## CI用: SQL の記録を期待値と照合し、すべて一致したときだけ検査済みの JSON を書く

AUDITPOC_RAW_DIR ?= tmp/auditpoc/raw
AUDITPOC_RECORDS_DIR ?= tmp/auditpoc/records
# 検査用の文字列。漏れを探すための目印で、秘密ではない。
AUDITPOC_CANARY := auditpoc-canary
# audit/live/secret_test.go の auditCanaryNumber と同じ値。
AUDITPOC_CANARY_NUMBER := 1831000719
AUDITPOC_VERIFIED ?= tmp/auditpoc/verified.json
AUDITPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/audit/testdata/audit_expectations.json

go-test-auditpoc-ci:
	@rm -rf $(AUDITPOC_RAW_DIR) $(AUDITPOC_RECORDS_DIR) && mkdir -p $(AUDITPOC_RAW_DIR) $(AUDITPOC_RECORDS_DIR)
	@go test -race -count=1 -json -run '^TestAuditPoC' ./internal/infrastructure/rdb/txpoc/audit/live/ \
		-args -auditpoc.evidence-dir=$(abspath $(AUDITPOC_RAW_DIR)) -auditpoc.records-dir=$(abspath $(AUDITPOC_RECORDS_DIR)) \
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
	@go build -o $(AUDITPOC_RAW_DIR)/../auditpocverify ./internal/infrastructure/rdb/txpoc/audit/cmd/auditpocverify
	@$(AUDITPOC_RAW_DIR)/../auditpocverify $(AUDITPOC_EXPECTATIONS) $(AUDITPOC_RAW_DIR)/../empty $(AUDITPOC_VERIFIED) 2>/dev/null; code=$$?; \
		if [ "$$code" -ne 2 ] || [ -e $(AUDITPOC_VERIFIED) ]; then echo "❌ 照合器が空の記録を落としませんでした（exit $$code）"; exit 1; fi
	$(AUDITPOC_RAW_DIR)/../auditpocverify $(AUDITPOC_EXPECTATIONS) $(AUDITPOC_RECORDS_DIR) $(AUDITPOC_VERIFIED)
