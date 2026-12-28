## DAO の書き方の検査のコマンド群
.PHONY: go-dao-typecheck-ci ## CI用: 製品のコードが、GORM Gen の DAO を許した形だけで使っているかを型まで調べる

DAO_TYPECHECK_DIR := tmp/dao-typecheck
DAO_TYPECHECK_RDB := go-boilerplate/internal/infrastructure/rdb
DAO_TYPECHECK_TOOLS := go-boilerplate/scripts/app
# 生成物・接続を作る側・試作・生成の道具だけを除く。DAO を使う側のパッケージは足さない。
DAO_TYPECHECK_SKIP := $(DAO_TYPECHECK_RDB)/dao/gen,$(DAO_TYPECHECK_RDB)/daogen,$(DAO_TYPECHECK_RDB)/driver,$(DAO_TYPECHECK_RDB)/testkit,$(DAO_TYPECHECK_RDB)/gormpoc,$(DAO_TYPECHECK_RDB)/txpoc,$(DAO_TYPECHECK_TOOLS)/dao-gen,$(DAO_TYPECHECK_TOOLS)/gormgen
# DAO の操作が 1 つも無いと失敗する。商品検索を移すまでは無いため、そこまでの間だけ許す。
DAO_TYPECHECK_FLAGS ?= -allow-empty

go-dao-typecheck-ci:
	@mkdir -p $(DAO_TYPECHECK_DIR)
	go list -export -deps -test -json ./... > $(DAO_TYPECHECK_DIR)/packages.json
	go run ./scripts/lint/gormpoc-typecheck -all -list $(DAO_TYPECHECK_DIR)/packages.json -rdb $(DAO_TYPECHECK_RDB) \
		-schema database/gen/schema.gen.sql -skip $(DAO_TYPECHECK_SKIP) \
		-out $(DAO_TYPECHECK_DIR)/result.json $(DAO_TYPECHECK_FLAGS)
