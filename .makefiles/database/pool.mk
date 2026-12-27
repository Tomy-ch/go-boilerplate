## DB スロットプール（複数 worktree が単一共有 DB を per-worktree データベースで共有）
.PHONY: slot-acquire ## DB スロットを取得しスキーマを作り直す（共有 DB 上に per-worktree DB を貸与）
.PHONY: slot-free ## 保持中の DB スロットだけを解放する（worktree は残す。DB は warm 保持）
.PHONY: slot-release ## worktree を撤収する（app 停止+イメージ削除 → スロット解放 → worktree 削除）
.PHONY: slot-status ## DB スロットプールの占有状況を表示する
.PHONY: require-db-owner ## 自分が所有するデータベースがあることを検証する（DB を触るターゲットの前提）

# ---- 不変条件: データベース : worktree = 1 : 0..1 --------------------------------
# 所有表と、未取得の worktree を既定値へフォールバックさせない理由は
# docs/maintenance/db-worktree-pool.md「The invariant」参照。所有者が居なければ
# 既定値へ落とさず require-db-owner で止める。
# ------------------------------------------------------------------------------

# スロット定義（db-slot が書き出す KEY=VALUE）。取得時だけ生成され、DB 名・ホスト公開ポート・
# app 層の compose プロジェクト名を上書きする。既定値は docker-compose.attach.yaml 側の
# ${VAR:-...}（ホスト公開ポート 8080/2010/2345/6060）と internal/cli/dbslot（app 層の
# compose プロジェクト名・AUTH_ISSUER）。
# -include は、DB_LOCAL / DB_TEST の起動時の値を決める。go test はレシピ内で DB 名を解決し直し、
# app 層の compose は LOAD_SLOT で公開ポートを読み直す（docker/compose.mk 参照）。
-include .gobp-db-slot
export DB_NAME_LOCAL
export DB_NAME_TEST
export SERVE_PROJECT

# DB_LOCAL / DB_TEST は、make の起動時に取り込んだスロット定義の値を使い続ける。並べた前のゴールが
# スロットを替えても読み直さない。所有の表は docs/maintenance/db-worktree-pool.md「The invariant」参照。
DB_LOCAL = $(if $(DB_NAME_LOCAL),$(DB_NAME_LOCAL),local)
DB_TEST = $(if $(DB_NAME_TEST),$(DB_NAME_TEST),test)

override sh_quote = '$(subst ','\'',$(1))'

# $(1) がこの checkout の所有する DB 名でなければ、同じレシピ行の残りを実行させずに止める。
# $(2) は require-owner へ足すフラグ。前提の require-db-owner は 1 回の make で 1 度しか走らず、
# 並べた前のゴールがスロットを替えた後には効かないため、書き込みと同じ行の先頭に置く。
override require_owned_db = go run ./cmd/ db-slot require-owner --db $(call sh_quote,$(1)) $(2) || exit 1

# 利用者がコマンド行か環境で渡した DB が $(1) と違えば（空も含む）止める。
# 別名（db-local-* / db-test-*）は自分で DB を決めるので、渡された名前を黙って読み替えない。
override user_gave_db = $(filter command environment,$(firstword $(origin DB)))
override refuse_other_db = $(if $(user_gave_db),[ $(call sh_quote,$(DB)) = $(call sh_quote,$(1)) ] \
	|| { echo "❌ $@ が使うのは $(1) です。渡された DB="$(call sh_quote,$(DB))" は使いません（環境に残っていれば unset DB）" >&2; exit 1; },:)

# 別名の先頭に置く確認。$(1) が別名の DB、$(2) がその役割（local / test）。
override require_role_db = $(call refuse_other_db,$(1)); $(call require_owned_db,$(1),--role $(2))

# make -i は確認の失敗も無視して次の行へ進むため、データベースとスロットを扱うターゲットでは断る。
# レシピの展開時の $(error) は -i でも無視されない。
# 1 文字のフラグは、1 語目に `-` 無しでまとまるか（ki）、長いフラグの後ろに `-` 付きで並ぶ（-i）。
# `=` を含む語は変数の指定か値付きの長いフラグ、-I はインクルード先、-O は出力のまとめ方なので外す。
override short_flags = $(filter-out --% -I% -O%,$(filter -%,$(firstword -$(MAKEFLAGS)) $(wordlist 2,$(words $(MAKEFLAGS)),$(MAKEFLAGS))))
override ignores_errors = $(strip $(foreach f,$(short_flags),$(if $(findstring =,$(f)),,$(findstring i,$(f)))))
override refuse_ignored_errors = $(if $(ignores_errors),$(error make -i では実行しません。-i を外してください))

# 所有データベースの無い checkout を止める。判定は internal/cli/dbslot の RequireOwner に任せる。
require-db-owner:
	@$(refuse_ignored_errors)go run ./cmd/ db-slot require-owner

slot-acquire:
	@$(refuse_ignored_errors)go run ./cmd/ db-slot acquire
	@echo "🔄 取得したスロットのデータベースを作り直します..."
	@# 取得した DB 名は、この make の起動時には無かったので、.gobp-db-slot を読み直して子の make へ渡す。
	@# 1 回の make の中では db-reinit が 1 度しか実行されないため、DB ごとに make を分ける。
	@set -a; . ./.gobp-db-slot; set +a; \
		$(MAKE) db-reinit DB=$$DB_NAME_LOCAL && $(MAKE) db-reinit DB=$$DB_NAME_TEST
	@# PostgreSQL の採番と DynamoDB EventLog は寿命を揃える必要があり、db-reinit と対で呼ぶ
	@# （理由は docs/maintenance/db-worktree-pool.md「A slot's two stores are reset together」）。
	@$(MAKE) realtime-reset
	@go run ./cmd/ db-slot heartbeat
	@echo "✅ DB スロットを取得しました。make go-test は自 worktree DB(wt<N>_test)、make serve は共有 DB の wt<N>_local を使います。"

slot-free:
	@$(refuse_ignored_errors)go run ./cmd/ db-slot release

# 撤収は docker → slot → git の順。入れ替えられない理由は
# docs/maintenance/db-worktree-pool.md「The order cannot be rearranged」参照。
# --force は付けない（未コミット・未追跡があれば git 自身に拒否させる）。
slot-release:
	@$(refuse_ignored_errors)$(DB_SLOT_ENV); [ "$$GOBP_GIT_CONTEXT" = linked-worktree ] \
		|| { echo "❌ リンク worktree でだけ実行できます（撤収対象の worktree で実行してください）"; exit 1; }; \
	go run ./cmd/ db-slot release --remove-images || exit 1; \
	echo "🧹 worktree を削除します: $(CURDIR)"; \
	unset $$(git rev-parse --local-env-vars); \
	git worktree remove $(call sh_quote,$(CURDIR))

slot-status:
	@go run ./cmd/ db-slot status
