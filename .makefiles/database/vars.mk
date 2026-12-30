# 対象DB。省略すると、この checkout の local 系データベースを選ぶ。
# 所有の条件と DB_LOCAL の定義は .makefiles/database/pool.mk を参照。
DB ?= $(DB_LOCAL)
# 手元と CI で表を所有する役割と、管理者の役割。値は docker/database/sql/ と docker-compose.yaml に合わせる。
# アプリは、どちらも使わず env/.env の DB_USER でつなぐ。
DB_OWNER_USER ?= app_owner
DB_OWNER_PASSWORD ?= app-owner-password
DB_ADMIN_USER ?= postgres
DB_ADMIN_PASSWORD ?= postgres-password
override as_db_owner = DB_USER=$(call sh_quote,$(DB_OWNER_USER)) DB_PASSWORD=$(call sh_quote,$(DB_OWNER_PASSWORD))
override as_db_admin = DB_USER=$(call sh_quote,$(DB_ADMIN_USER)) DB_PASSWORD=$(call sh_quote,$(DB_ADMIN_PASSWORD))
# 作業ディレクトリ
work-dir ?= /app
