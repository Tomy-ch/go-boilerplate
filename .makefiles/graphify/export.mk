## Graphify knowledge graph
.PHONY: graphify-update ## コード差分だけを Graphify グラフへ反映（決定的・モデル不要）
.PHONY: graphify-update-ci ## CI/tool-runner 内で Graphify のコード差分反映を実行
.PHONY: graphify-export ## Graphify graph.json を決定的な nodes/edges/metadata JSON へ full export
.PHONY: graphify-export-ci ## CI/tool-runner 内で Graphify JSON の full export を実行
.PHONY: graphify-check ## Graphify 成果物が追跡されていないことを検証（書き換えなし・CI用）
.PHONY: graphify-pending ## 意味論抽出がどれだけ溜まっているかを測る（報告のみ）
.PHONY: graphify-source-branch ## 作業ベースに対応する共有グラフの公開元を表示
.PHONY: graphify-fetch ## 公開元の最新成功成果物を graphify-out/shared に取得
.PHONY: graphify-install ## 固定版の Graphify をこのマシンへ入れる（入れ直しも同じ）
.PHONY: graphify-query ## 固定版の Graphify でグラフに問う（答えは stdout、鮮度は stderr）

# SPEC の意味と使いどころは .makefiles/README.md の `.makefiles/graphify` group を参照。
SPEC ?=
# 目安であって門ではない（超えても失敗しない）。値の根拠は .makefiles/README.md を参照。
GRAPHIFY_PENDING_THRESHOLD ?= 3000
GRAPHIFY_BRANCH ?=

graphify-source-branch graphify-fetch: export GRAPHIFY_BRANCH := $(GRAPHIFY_BRANCH)
graphify-source-branch:
	@go run ./scripts/agent/graphify-share resolve

graphify-fetch:
	@go run ./scripts/agent/graphify-share fetch

graphify-install:
	@bash .claude/scripts/bootstrap-external-skills.sh

# 問いの `$` を make に展開させない。コマンドラインの変数は展開してから export されるので、
# 書かれたままの値で上書きする。
override Q := $(value Q)
override GRAPH := $(value GRAPH)
graphify-query: export Q := $(Q)
graphify-query: export GRAPH := $(GRAPH)
graphify-query:
	@bin="$${XDG_CACHE_HOME:-$$HOME/.cache}/go-boilerplate/graphify/bin"; \
	if [ ! -x "$$bin/graphify" ]; then \
		echo '固定版の Graphify がありません。`make graphify-install` で入ります' >&2; \
		exit 1; \
	fi; \
	PATH="$$bin:$$PATH" go run ./scripts/agent/graphify-share query

graphify-update:
	@docker compose run --rm python_tool_runner make graphify-update-ci

# 走査ルートは省略不可。graphify は graphify-out/.graphify_root から復元するが、あれは未追跡かつ
# マシン固有の絶対パスを持つ。
graphify-update-ci:
	@graphify update .

graphify-export:
	@docker compose run --rm go_tool_runner make graphify-export-ci

graphify-export-ci:
	@go run ./scripts/agent/graphify-export graphify-out/graph.json graphify-out

# 検査対象は git の index でツールチェーンではないため、ホストで走らせる。
graphify-check:
	@go run ./scripts/agent/graphify-check $(if $(SPEC),-spec $(SPEC))

# 抽出しないこのターゲットを graphify-extract と名付けないこと。意味論抽出は make から起動できず
# （アシスタントの `/graphify --update`）、正規の経路と手順は .makefiles/README.md にある。
graphify-pending:
	@go run ./scripts/agent/graphify-pending -threshold $(GRAPHIFY_PENDING_THRESHOLD) $(GRAPHIFY_PENDING_ARGS)
