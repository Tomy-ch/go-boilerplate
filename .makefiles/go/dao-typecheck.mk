## DAO の書き方の検査のコマンド群
.PHONY: go-dao-typecheck-ci ## CI用: 製品のコードが、GORM Gen の DAO を許した形だけで使っているかを型まで調べる
.PHONY: go-dao-typecheck-cover-ci ## CI用: DAO の書き方の検査だけのカバレッジが、scripts の下限以上かを検証

DAO_TYPECHECK_RDB := go-boilerplate/internal/infrastructure/rdb
DAO_TYPECHECK_TOOLS := go-boilerplate/scripts/app
# 生成物・接続を作る側・試作・生成の道具・部品の試験の見本だけを除く。DAO を使う側のパッケージは足さない。
DAO_TYPECHECK_SKIP := $(DAO_TYPECHECK_RDB)/dao/gen,$(DAO_TYPECHECK_RDB)/daogen,$(DAO_TYPECHECK_RDB)/daoexpr/internal/sample,$(DAO_TYPECHECK_RDB)/driver,$(DAO_TYPECHECK_RDB)/testkit,$(DAO_TYPECHECK_RDB)/gormpoc,$(DAO_TYPECHECK_RDB)/txpoc,$(DAO_TYPECHECK_TOOLS)/dao-gen,$(DAO_TYPECHECK_TOOLS)/gormgen
# DAO の操作が 1 つも見つからないと失敗する。検査の対象が外れたことに気づくため。
DAO_TYPECHECK_FLAGS ?=
DAO_TYPECHECK_COVERAGE ?= tmp/dao-typecheck/coverage.out

# パッケージの一覧は、checkout に置くと、依存のファイル名が secret-scan に秘密の値と誤って判定される。
go-dao-typecheck-ci: SHELL := /bin/bash
go-dao-typecheck-ci:
	@set -o pipefail; go list -export -deps -test -json ./... \
		| go run ./scripts/lint/gormpoc-typecheck -all -list /dev/stdin -rdb $(DAO_TYPECHECK_RDB) \
			-schema database/gen/schema.gen.sql -skip $(DAO_TYPECHECK_SKIP) -out /dev/null $(DAO_TYPECHECK_FLAGS)

# scripts 全体の合計では、この検査だけの低下が隠れる。
go-dao-typecheck-cover-ci:
	@mkdir -p $(dir $(DAO_TYPECHECK_COVERAGE))
	go test ./scripts/lint/gormpoc-typecheck -count=1 -covermode=atomic -coverprofile=$(DAO_TYPECHECK_COVERAGE)
	go run ./scripts/lint/cover-gate -profile $(DAO_TYPECHECK_COVERAGE) -threshold $(SCRIPTS_COVERAGE_THRESHOLD)
