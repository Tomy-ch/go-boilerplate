## DAO の書き方の検査のコマンド群
.PHONY: go-dao-typecheck-ci ## CI用: 製品のコードが、GORM Gen の DAO を許した形だけで使っているかを型まで調べる

DAO_TYPECHECK_RDB := go-boilerplate/internal/infrastructure/rdb
DAO_TYPECHECK_TOOLS := go-boilerplate/scripts/app
# 生成物・接続を作る側・試作・生成の道具だけを除く。DAO を使う側のパッケージは足さない。
DAO_TYPECHECK_SKIP := $(DAO_TYPECHECK_RDB)/dao/gen,$(DAO_TYPECHECK_RDB)/daogen,$(DAO_TYPECHECK_RDB)/driver,$(DAO_TYPECHECK_RDB)/testkit,$(DAO_TYPECHECK_RDB)/gormpoc,$(DAO_TYPECHECK_RDB)/txpoc,$(DAO_TYPECHECK_TOOLS)/dao-gen,$(DAO_TYPECHECK_TOOLS)/gormgen
# DAO の操作が 1 つも見つからないと失敗する。検査の対象が外れたことに気づくため。
# sample-api:replace-begin
DAO_TYPECHECK_FLAGS ?=
# sample-api:replace-with
# = # 操作が 1 つも無い間だけ許す。DAO を使うコードを足したら、-allow-empty を消す。
# = DAO_TYPECHECK_FLAGS ?= -allow-empty
# sample-api:replace-end

# パッケージの一覧は、checkout に置くと、依存のファイル名が secret-scan に秘密の値と誤って判定される。
go-dao-typecheck-ci: SHELL := /bin/bash
go-dao-typecheck-ci:
	@set -o pipefail; go list -export -deps -test -json ./... \
		| go run ./scripts/lint/gormpoc-typecheck -all -list /dev/stdin -rdb $(DAO_TYPECHECK_RDB) \
			-schema database/gen/schema.gen.sql -skip $(DAO_TYPECHECK_SKIP) -out /dev/null $(DAO_TYPECHECK_FLAGS)
