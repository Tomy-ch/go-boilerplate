## Go言語のテスト関連のコマンド群
.PHONY: go-test ## CI用のテスト実行（キャッシュ無効）
.PHONY: go-test-cached ## ローカル用テスト実行（キャッシュ有効）
.PHONY: go-test-arch ## アーキテクチャテストだけを実行（DB 不要・約 1 秒）
.PHONY: gen-test-repo ## テストの実行とテストレポートの生成
.PHONY: go-test-cover-ci ## CI用のカバレッジ付きテスト実行
.PHONY: go-test-apperror-ci ## CI用: カバレッジの対象から外れる internal/apperror のテストを実行
.PHONY: go-test-warm-ci ## go-test-cover-ci と同じ引数で組み立てだけを行う（試験は走らせない・CI のキャッシュ用）
.PHONY: cover-gate ## 総カバレッジが閾値以上か検証（CIゲート）
.PHONY: go-test-scripts ## CI用の scripts 配下ツールのテスト実行（キャッシュ無効）
.PHONY: cover-scripts ## scripts 配下ツールの総カバレッジを計測し、下限を割っていれば失敗する
.PHONY: build-scripts ## scripts 配下ツールを scripts/bin/ へビルドする（手元で実バイナリを動かす用）
.PHONY: go-test-fails ## go test のログから失敗だけを抜き出す（LOG= でログ指定、LOG=- で標準入力）

# カバレッジ対象外パッケージ（test / go-test-cached / gen-test-repo / go-test-cover-ci で共有）
#
# node_modules を外すのは、npm が展開する依存ツリーに Go 実装を同梱するパッケージがあり
# （`flatted` の golang/）、`go list ./...` がそれを本体のパッケージとして数えてしまうため。
# 第三者のコードなので母数に入れるとカバレッジが理由なく動く。
GO_TEST_EXCLUDE := /(gen|cmd|mock|apperror|scripts|node_modules)(/|$$)

# 専用のターゲットで 1 回だけ走らせるパッケージ（go-test / go-test-cached / gen-test-repo / go-test-cover-ci で共有）。
# 試験のファイルだけのパッケージに限る。カバレッジの母数は GO_TEST_EXCLUDE だけで決まり、ここでは動かない。
#   sqlaudit/live: go-test-sqlaudit-ci
GO_TEST_SEPARATE := /rdb/sqlaudit/live$$

# カバレッジゲートの下限（docs/rules.md の 90% フロア）。対象は boilerplate 本体
# （internal / pkg）で、GO_TEST_EXCLUDE が scripts を母数から外している。
COVERAGE_THRESHOLD := 90

# scripts/ 配下の開発ツールの下限（計測は cover-scripts）。
SCRIPTS_COVERAGE_THRESHOLD := 95

# DB を使うテストはテスト用 DB の seed を fixture として読む。その seed の issuer はスロットのポートに
# 追従する（.makefiles/database/seed.mk）ため、host 実行の go test にも同じ値を渡す。
#
# DB 名は、make の起動時の値ではなく解決し直した値を渡す。空のまま、または local 系でない APP_ENV で
# 走らせると、internal/config は共有の test へ落とす。許す APP_ENV は config.IsLocalClassEnv と揃える。
override GO_TEST_ENV = $(LOAD_BAND); $(LOAD_SLOT); $(DB_SLOT_ENV); export AUTH_ISSUER; \
	export DB_NAME_LOCAL="$${DB_LOCAL:?この worktree は local 系のデータベースを持ちません。make slot-acquire を実行してください}"; \
	export DB_NAME_TEST="$${DB_TEST:?この worktree はテスト用のデータベースを持ちません。make slot-acquire を実行してください}"; \
	case "$${APP_ENV-}" in ""|local|ci|test) ;; \
		*) echo "❌ APP_ENV=$$APP_ENV では、所有するテスト用データベースを使えません（unset APP_ENV）" >&2; exit 1;; esac; \
	if [ -n "$$GO_TEST_LOAD_ENV" ]; then export $$GO_TEST_LOAD_ENV; fi;

# go-test-cover-ci は require-db-owner を前提に持たず、GO_TEST_ENV の確認だけを通る。
go-test: require-db-owner
	@$(GO_TEST_ENV) TGT_PKGS="$$(go list ./... | grep -Ev '$(GO_TEST_EXCLUDE)|$(GO_TEST_SEPARATE)')"; \
	$$GOBP_NICE go test $$TGT_PKGS -race -cover -count=1 $$GO_TEST_P_FLAG

go-test-cached: require-db-owner
	@$(GO_TEST_ENV) TGT_PKGS="$$(go list ./... | grep -Ev '$(GO_TEST_EXCLUDE)|$(GO_TEST_SEPARATE)')"; \
	$$GOBP_NICE go test $$TGT_PKGS -cover $$GO_TEST_P_FLAG

# GO_TEST_EXCLUDE が外す apperror のテストは、ほかのターゲットでは走らない。
go-test-apperror-ci:
	go test -race -count=1 ./internal/apperror/...

# go-lint-fast と対の、手元の答えが要るときに使う軽い組。DB を要さず約 1 秒で終わる。
# depguard が持てない検査（集約間 import の隔離など）はここが受け持つ。
go-test-arch:
	@$(LOAD_BAND); $$GOBP_NICE go test ./internal/architest/... -count=1

gen-test-repo: require-db-owner
	@echo "🔄 テストを実行し、レポートを生成します..."
	mkdir -p docs/coverage
	go clean -testcache
	rm -f docs/coverage/coverage.out
	$(GO_TEST_ENV) TGT_PKGS="$$(go list ./... | grep -Ev '$(GO_TEST_EXCLUDE)|$(GO_TEST_SEPARATE)')"; \
	COVER_PKGS="$$(go list ./... \
		| grep -Ev '$(GO_TEST_EXCLUDE)' \
		| tr '\n' ',' \
		| sed 's/,$$//')"; \
	go test $$TGT_PKGS -coverpkg=$$COVER_PKGS -coverprofile=docs/coverage/coverage.out -covermode=set
	go tool cover -html=docs/coverage/coverage.out -o docs/coverage/index.html
	rm -f docs/coverage/coverage.out
	@echo "✅ テストレポートの生成が完了しました。"

# go-test-warm-ci が作るキャッシュは、コンパイルの引数が go-test-cover-ci と同じときだけ使われる。
override GO_TEST_COVER_CI = $(GO_TEST_ENV) TGT_PKGS="$$(go list ./... | grep -Ev '$(GO_TEST_EXCLUDE)|$(GO_TEST_SEPARATE)')"; \
	COVER_PKGS="$$(go list ./... \
		| grep -Ev '$(GO_TEST_EXCLUDE)' \
		| tr '\n' ',' \
		| sed 's/,$$//')"; \
	go test $$TGT_PKGS -race -coverpkg=$$COVER_PKGS -coverprofile=coverage.out -covermode=atomic -count=1

go-test-cover-ci:
	@$(refuse_ignored_errors)$(GO_TEST_COVER_CI)

# -exec true は、組み立てた試験の代わりに true を起動する。DB もほかのサービスも要らない。
go-test-warm-ci:
	@$(refuse_ignored_errors)$(GO_TEST_COVER_CI) -run '^$$' -exec true

# scripts 配下の開発ツールは GO_TEST_EXCLUDE でカバレッジ母数から外れており、そのままでは
# test / go-test-cached のいずれにも乗らない。ツール自体がゲート（供給網ピン・lint）なので、
# 壊れ方が「静かに何も検査しなくなる」方向に出る。カバレッジ計測とは切り離して実行だけを足す。
go-test-scripts:
	@$(LOAD_BAND); $$GOBP_NICE go test ./scripts/... -race -count=1 $$GO_TEST_P_FLAG

# 出力先を scripts/bin/ に固定する。`go build ./scripts/<tool>` をリポジトリ直下で叩くと
# パッケージ名の実行ファイルがルートへ落ち、追跡対象外のまま数十 MB 残る。-o の付け忘れが
# 起きないようターゲットへ寄せ、置き場所ごと .gitignore で無視する。
build-scripts:
	@echo "🧰 scripts 配下のツールを scripts/bin/ へビルドします..."
	@go build -o scripts/bin/ ./scripts/...
	@echo "✅ ビルドが完了しました（scripts/bin/）。"

# 判定は scripts/lint/cover-gate（テストの当たる Go 側）が持つ。ここが渡すのはしきい値だけで、
# 下限値そのものは docs/rules.md に紐づく設定なので make 側に残す。
cover-gate:
	@go run ./scripts/lint/cover-gate -profile coverage.out -threshold $(COVERAGE_THRESHOLD)

# scripts 配下の計測は本体とはプロファイルを分ける。合流させると片方の劣化がもう片方の
# 合否を動かし、片方の余裕がもう片方の下限割れを隠す。
#
# go test の出力は捨てないこと。-coverprofile はファイルへ書くため、テストが失敗したときの
# テスト名と差分は標準出力にしか残らない。
cover-scripts:
	@trap 'rm -f coverage-scripts.out' EXIT; $(LOAD_BAND); \
	$$GOBP_NICE go test ./scripts/... -coverprofile=coverage-scripts.out -covermode=atomic -count=1 $$GO_TEST_P_FLAG && \
	go run ./scripts/lint/cover-gate -profile coverage-scripts.out -threshold $(SCRIPTS_COVERAGE_THRESHOLD)

# go test のログから、成功しか報告していない行を落とす。何を落とすか・なぜ捨てて安全かは
# .makefiles/README.md の go-test-fails 行が所管する。ここに残すのは各段の前提だけ。
#
# カバレッジ行は 3 つの形で出る（-coverpkg へ渡した全リストが報告ごとに行末へ複製される）。
#   1. `ok  <pkg> <時間>  coverage: X% ... in <全リスト>`   … 通過。ok で落ちる
#   2. `coverage: X% ... in <全リスト>`                      … 失敗パッケージぶん。単独行
#   3. `<TAB><pkg><TAB><TAB>coverage: 0.0% of statements`   … テストの無いパッケージ
# 落ちたときに残るのは 2 と 3 なので、行頭の ok / ? だけを見ていると最大の行が素通りする。
#
# 1 つ目の sed は `gh run view --log` の行接頭辞を剥がす。剥がさないと行頭アンカーが外れる。
# 時刻手前の `[^0-9]*` は BOM を吸うため。ローカルの go test 出力は 2 つ目の TAB の後が日付に
# ならないので当たらない。`of statements in <リスト>` の畳み込みは捨て漏れたときの保険で、
# 絶対パスはリポジトリ相対へ縮めるが、モジュール接頭辞は失敗箇所の手掛かりなので残す。
#
# grep の -a は必須。NUL が 1 バイト混ざると grep はバイナリとみなし、何も出さずに終わる。
# 失敗行が無いときの報せは stderr へ出す。呼び出し側が `> file` で受けて空判定できるように。
LOG ?= $(AI_LOG_DIR)/go-test.txt

go-test-fails:
	@out="$$(cat -- "$(LOG)" \
		| sed -E -e 's|^[^	]*	[^	]*	[^0-9]*[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]+Z ||' \
		| sed -e 's|$(CURDIR)/||g' -e 's|\(of statements\) in .*|\1 in ...|' \
		| grep -avE '^(ok|\?)[[:space:]]' \
		| grep -avE 'coverage: [0-9.]+% of statements')"; \
	if [ -z "$$out" ]; then echo "✅ 失敗行はありません（$(LOG)）" >&2; else printf '%s\n' "$$out"; fi
