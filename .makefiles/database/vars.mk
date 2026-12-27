# 対象DB。省略すると、この checkout の local 系データベースを選ぶ。
# 所有の条件と DB_LOCAL の定義は .makefiles/database/pool.mk を参照。
DB ?= $(DB_LOCAL)
# 作業ディレクトリ
work-dir ?= /app
# マージDMLタイプ
type ?=
