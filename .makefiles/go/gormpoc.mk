## tx 所有権 PoC（#1830）と PostgreSQL 固有機能の PoC（#1832）の検査
.PHONY: gen-gormpoc ## PoC の DAO を、所有しているスロットの test データベースから逆生成する
.PHONY: gen-gormpoc-ci ## CI用: PoC の DAO を逆生成して上書きする（接続先は GORMPOC_DB_TEST / GORMPOC_DB_NAME_TEST）
.PHONY: go-test-txpoc-ci ## CI用: PoC の実測テスト、通常のカバレッジ対象から外れる apperror のテスト、dbguard のテストを実行
.PHONY: txpoc-evidence-verify-ci ## CI用: PoC の生の証跡を期待値と照合し、許可した項目だけを検査済みの JSON に写す
.PHONY: gormpoc-typecheck-ci ## CI用: PostgreSQL 固有機能の PoC の DAO の書き方を型まで調べ、負例のビルドと検査の結果を実測テストの前に書く
.PHONY: gormpoc-typecheck-cover-ci ## CI用: DAO の書き方の検査だけのカバレッジが、scripts の下限以上かを検証
.PHONY: go-test-pgpoc-ci ## CI用: PostgreSQL 固有機能の PoC の実測テストを実行
.PHONY: pgpoc-verify-ci ## CI用: PostgreSQL 固有機能の PoC の記録を期待値と照合し、区分を付けた JSON を書く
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
PGPOC_RAW_DIR ?= tmp/pgpoc/raw
PGPOC_TEST_LOG ?= tmp/pgpoc/go-test.json
PGPOC_VERIFIED ?= tmp/pgpoc/verified.json
PGPOC_BUILD_DIR ?= tmp/pgpoc/build
PGPOC_EXPECTATIONS := internal/infrastructure/rdb/txpoc/testdata/pg_expectations.json

# 子の make を挟むと、呼び出し側がコマンドラインで渡した同名の変数が照合済みの値に勝つため、生成器を直接起動する。
gen-gormpoc: require-db-owner
	@$(call hold_slot); $(LOAD_SLOT); $(DB_SLOT_ENV); \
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

TYPECHECK_MODULE := go-boilerplate
TYPECHECK_DAO := internal/infrastructure/rdb/txpoc
TYPECHECK_NEG := $(TYPECHECK_DAO)/testdata/pgneg
TYPECHECK_GEN := internal/infrastructure/rdb/gormpoc/gen
TYPECHECK_SELF := scripts/lint/gormpoc-typecheck
TYPECHECK_CHECKS := $(addsuffix .go, \
	n04_column_reassigned n04_column_variable n04_compare_columns n04_dao_replaced n04_empty_not_in \
	n04_expression_type n04_helper_function n04_interface_call n04_method_variable n04_on_conflict_form \
	n04_on_conflict_other_table n04_on_conflict_value n04_set_column n04_untyped_nil n04_update_any \
	n04_update_other_table n04_zero_columns n06_always_true n06_empty_slice_not_in n06_partial_update \
	n06_same_type_column)
TYPECHECK_SAMPLES := $(addprefix $(TYPECHECK_NEG)/check/,$(TYPECHECK_CHECKS)) $(addprefix $(TYPECHECK_NEG)/, \
	n01/control/f.go n01/eq/f.go n01/uuiddecimal/f.go n01/value/f.go n02/f.go \
	scope/missingfile/dao.go scope/missingfile/excluded.go scope/nooperation/dao.go scope/nooperation/idle.go \
	scope/otherfile/dao.go scope/otherfile/other.go scope/untagged/dao.go) \
	$(addprefix $(TYPECHECK_SELF)/testdata/,bad/bad.go good/good.go idle/idle.go idle/external_test.go \
	outside/dao.go outside/other_test.go)
TYPECHECK_CMD = go run ./$(TYPECHECK_SELF)
TYPECHECK_PG_CMD = $(TYPECHECK_CMD) -query $(TYPECHECK_MODULE)/$(TYPECHECK_GEN)/pg/query
TYPECHECK_NEG_CMD = $(TYPECHECK_PG_CMD) -list $(PGPOC_BUILD_DIR)/neg.json

# 前の実行の結果を読まないよう、置き場所が既にあれば止まる。
# ./... は testdata を含まないため、DAO を使うと決めた見本のほかは、名前を渡して import を調べる。
# 見本は名前で並べる。並べていないファイルが DAO を使えば、範囲の外として止まる。
# 先頭が - の行は、失敗して終わるのが正しい負例。合否は、書いた JSON を読む実測テストが決める。
# 列を落とした DAO は、別の場所へ生成し、-overlay で commit 済みのものと差し替えてビルドする。
gormpoc-typecheck-ci:
	@mkdir -p $(dir $(PGPOC_BUILD_DIR)) && mkdir $(PGPOC_BUILD_DIR) $(PGPOC_BUILD_DIR)/dropped
	go list -race -export -deps -test -json ./$(TYPECHECK_DAO) > $(PGPOC_BUILD_DIR)/dao.json
	git ls-files 'testdata/*.go' '*/testdata/*.go' > $(PGPOC_BUILD_DIR)/testdata.txt
	grep -vxF $(addprefix -e ,$(TYPECHECK_SAMPLES)) $(PGPOC_BUILD_DIR)/testdata.txt \
		> $(PGPOC_BUILD_DIR)/other-testdata.txt || test $$? -eq 1
	sed -e 's|^|./|' -e 's|/[^/]*$$||' $(PGPOC_BUILD_DIR)/other-testdata.txt > $(PGPOC_BUILD_DIR)/other-dirs.txt
	sort -u -o $(PGPOC_BUILD_DIR)/other-dirs.txt $(PGPOC_BUILD_DIR)/other-dirs.txt
	dirs=$$(cat $(PGPOC_BUILD_DIR)/other-dirs.txt) && go list -race -test -json ./... $$dirs \
		> $(PGPOC_BUILD_DIR)/imports.json
	go list -race -export -deps -test -json ./$(TYPECHECK_NEG)/check ./$(TYPECHECK_NEG)/scope/... > $(PGPOC_BUILD_DIR)/neg.json
	jq 'if .ImportPath == "$(TYPECHECK_MODULE)/$(TYPECHECK_GEN)/pg/query" then del(.Export) else . end' \
		$(PGPOC_BUILD_DIR)/neg.json > $(PGPOC_BUILD_DIR)/neg-noexport.json
	-@$(TYPECHECK_NEG_CMD) -target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/check -out $(PGPOC_BUILD_DIR)/check.json \
		-files $$(printf '%s\n' $(TYPECHECK_CHECKS) | paste -s -d , -)
	-@$(TYPECHECK_NEG_CMD) -target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/scope/nooperation \
		-out $(PGPOC_BUILD_DIR)/no-operation.json -files dao.go,idle.go
	-@$(TYPECHECK_NEG_CMD) -target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/scope/missingfile \
		-out $(PGPOC_BUILD_DIR)/missing-file.json -files dao.go,excluded.go
	-@$(TYPECHECK_NEG_CMD) -target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/scope/otherfile \
		-out $(PGPOC_BUILD_DIR)/other-file.json -files dao.go
	-@$(TYPECHECK_CMD) -query $(TYPECHECK_MODULE)/$(TYPECHECK_GEN)/query -list $(PGPOC_BUILD_DIR)/neg.json \
		-target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/scope/untagged \
		-out $(PGPOC_BUILD_DIR)/untagged-column.json -files dao.go
	-@$(TYPECHECK_PG_CMD) -list $(PGPOC_BUILD_DIR)/neg-noexport.json \
		-target $(TYPECHECK_MODULE)/$(TYPECHECK_NEG)/scope/nooperation \
		-out $(PGPOC_BUILD_DIR)/load-error.json -files dao.go
	go list -export -f '{{.ImportPath}} {{.Export}}' ./$(TYPECHECK_NEG)/n01/control ./$(TYPECHECK_NEG)/n02 \
		> $(PGPOC_BUILD_DIR)/controls.txt
	-@go build -json ./$(TYPECHECK_NEG)/n01/... > $(PGPOC_BUILD_DIR)/build.json
	GORMPOC_PG_DROPPED_OUT=$(PGPOC_BUILD_DIR)/dropped go run ./scripts/app/gormgen
	perl -pi -e 's{$(TYPECHECK_MODULE)/\Q$(PGPOC_BUILD_DIR)\E/dropped/}{$(TYPECHECK_MODULE)/$(TYPECHECK_GEN)/pg/}' \
		$(PGPOC_BUILD_DIR)/dropped/query/*.go
	jq -n --arg gen "$(CURDIR)/$(TYPECHECK_GEN)/pg/" --arg out "$(abspath $(PGPOC_BUILD_DIR))/dropped/" \
		'{Replace: ([$$ARGS.positional[] | {key: ($$gen + .), value: ($$out + .)}] | from_entries)}' \
		--args $$(cd $(PGPOC_BUILD_DIR)/dropped && ls model/*.go query/*.go) > $(PGPOC_BUILD_DIR)/overlay.json
	-@go build -json -overlay $(PGPOC_BUILD_DIR)/overlay.json ./$(TYPECHECK_NEG)/n02 > $(PGPOC_BUILD_DIR)/build-dropped.json
	$(TYPECHECK_PG_CMD) -imports $(PGPOC_BUILD_DIR)/imports.json \
		-list $(PGPOC_BUILD_DIR)/dao.json -target $(TYPECHECK_MODULE)/$(TYPECHECK_DAO) \
		-out $(PGPOC_BUILD_DIR)/dao-files.json -files pg_dao_test.go,pg_clause_test.go

# scripts 全体の合計では、この検査だけの低下が隠れる。
gormpoc-typecheck-cover-ci:
	@mkdir -p $(dir $(PGPOC_BUILD_DIR))
	go test ./scripts/lint/gormpoc-typecheck -count=1 -covermode=atomic -coverprofile=$(PGPOC_BUILD_DIR)-coverage.out
	go run ./scripts/lint/cover-gate -profile $(PGPOC_BUILD_DIR)-coverage.out -threshold $(SCRIPTS_COVERAGE_THRESHOLD)

go-test-pgpoc-ci:
	@rm -rf $(PGPOC_RAW_DIR) && mkdir -p $(PGPOC_RAW_DIR) $(dir $(PGPOC_TEST_LOG))
	go test -race -count=1 -parallel 2 -json -run '^TestPgPoC' ./internal/infrastructure/rdb/txpoc/ \
		-args -txpoc.pg-evidence-dir=$(abspath $(PGPOC_RAW_DIR)) \
			-txpoc.pg-build-dir=$(abspath $(PGPOC_BUILD_DIR)) > $(PGPOC_TEST_LOG)

pgpoc-verify-ci:
	@rm -f $(PGPOC_VERIFIED) && mkdir -p $(dir $(PGPOC_VERIFIED))
	go run ./internal/infrastructure/rdb/txpoc/cmd/pgpocverify \
		$(PGPOC_EXPECTATIONS) $(PGPOC_TEST_LOG) $(PGPOC_RAW_DIR) $(PGPOC_VERIFIED)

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
