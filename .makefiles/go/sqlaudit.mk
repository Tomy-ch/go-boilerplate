## SQL の監査（#1831）の検査
.PHONY: go-test-sqlaudit-ci ## CI用: SQL の記録の仕組み（#1831）を確かめ、結果を SQLAUDIT_RAW_DIR に、照合に使う記録を SQLAUDIT_RECORDS_DIR に書く
.PHONY: sqlaudit-records-verify-ci ## CI用: SQL の記録を期待値と照合し、すべて一致したときだけ検査済みの JSON を書く

SQLAUDIT_RAW_DIR ?= tmp/sqlaudit/raw
SQLAUDIT_RECORDS_DIR ?= tmp/sqlaudit/records
# 検査用の文字列。漏れを探すための目印で、秘密ではない。
SQLAUDIT_CANARY := sqlaudit-canary
# sqlaudit/live/secret_test.go の auditCanaryNumber と同じ値。
SQLAUDIT_CANARY_NUMBER := 1831000719
SQLAUDIT_VERIFIED ?= tmp/sqlaudit/verified.json
SQLAUDIT_EXPECTATIONS := internal/infrastructure/rdb/sqlaudit/testdata/audit_expectations.json
# 親は git log では取らない。浅い checkout では、親が無いことになるため。
override SQLAUDIT_SOURCE_ENV = object="$$(git cat-file commit HEAD)" && \
	parents="$$(printf '%s\n' "$$object" | sed -n -e '/^$$/q' -e 's/^parent //p')" || { echo "❌ HEAD の commit を読めません"; exit 1; }; \
	SQLAUDIT_COMMIT="$$(git rev-parse HEAD)" SQLAUDIT_TREE="$$(git rev-parse 'HEAD^{tree}')" SQLAUDIT_PARENTS="$$parents"

go-test-sqlaudit-ci:
	@rm -rf $(SQLAUDIT_RAW_DIR) $(SQLAUDIT_RECORDS_DIR) && mkdir -p $(SQLAUDIT_RAW_DIR) $(SQLAUDIT_RECORDS_DIR)
	@$(GO_TEST_ENV) go test -race -count=1 -json -run '^TestSQLAudit' ./internal/infrastructure/rdb/sqlaudit/live/ \
		-args -sqlaudit.evidence-dir=$(abspath $(SQLAUDIT_RAW_DIR)) -sqlaudit.records-dir=$(abspath $(SQLAUDIT_RECORDS_DIR)) \
		-sqlaudit.canary=$(SQLAUDIT_CANARY) -sqlaudit.commit="$$(git rev-parse HEAD)" \
		> $(SQLAUDIT_RAW_DIR)/../go-test.json 2> $(SQLAUDIT_RAW_DIR)/../go-test.err

sqlaudit-records-verify-ci:
	@if [ ! -s $(SQLAUDIT_RAW_DIR)/../go-test.json ]; then echo "❌ 監査の試験の出力がありません"; exit 1; fi
	@grep -rqF -e '$(SQLAUDIT_CANARY)' -e '$(SQLAUDIT_CANARY_NUMBER)' \
		$(SQLAUDIT_RAW_DIR)/.. $(SQLAUDIT_RAW_DIR) $(SQLAUDIT_RECORDS_DIR); code=$$?; \
		if [ "$$code" -eq 0 ]; then echo "❌ 検査用の値が出力に残っています"; exit 3; fi; \
		if [ "$$code" -ne 1 ]; then echo "❌ 監査の出力を読めません"; exit 1; fi
	@grep -rqE 'postgres(ql)?://' $(SQLAUDIT_RAW_DIR); code=$$?; \
		if [ "$$code" -eq 0 ]; then echo "❌ 接続文字列が出力に残っています"; exit 3; fi; \
		if [ "$$code" -ne 1 ]; then echo "❌ 監査の出力を読めません"; exit 1; fi
	@rm -rf $(SQLAUDIT_RAW_DIR)/../empty $(SQLAUDIT_VERIFIED) && mkdir -p $(SQLAUDIT_RAW_DIR)/../empty $(dir $(SQLAUDIT_VERIFIED))
	@go build -o $(SQLAUDIT_RAW_DIR)/../sqlauditverify ./internal/infrastructure/rdb/sqlaudit/cmd/sqlauditverify
	@$(SQLAUDIT_SOURCE_ENV) $(SQLAUDIT_RAW_DIR)/../sqlauditverify $(SQLAUDIT_EXPECTATIONS) $(SQLAUDIT_RAW_DIR)/../empty $(SQLAUDIT_VERIFIED) 2>$(SQLAUDIT_RAW_DIR)/../empty.err; code=$$?; \
		if [ "$$code" -ne 2 ] || [ -e $(SQLAUDIT_VERIFIED) ]; then cat $(SQLAUDIT_RAW_DIR)/../empty.err; echo "❌ 照合器が、空の記録を違反として落としませんでした（exit $${code}）"; exit 1; fi
	@$(SQLAUDIT_SOURCE_ENV) $(SQLAUDIT_RAW_DIR)/../sqlauditverify $(SQLAUDIT_EXPECTATIONS) $(SQLAUDIT_RECORDS_DIR) $(SQLAUDIT_VERIFIED)
