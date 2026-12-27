## pull request の検査の起動条件を SSOT から生成・検証し、merge と昇格の前に結果を確かめるコマンド群
.PHONY: pr-checks-apply ## .github/settings/checks.json を各 workflow の on.pull_request の paths / branches へ反映
.PHONY: pr-checks-check ## 各 workflow の pull_request の起動条件が SSOT 通りか検証（書き換えなし・CI用）
.PHONY: line-checks-start ## 昇格の前に、いまのブランチの先端で、入力で絞らない検査をまとめて手動で起こす（成功と実行中は飛ばす）
.PHONY: line-checks ## line-checks-start で起こした検査の結果を表に出す（1 本でも成功していなければ失敗）
.PHONY: ci-verdict ## PR=<番号> の検査がいま全部成功しているかを、待たずに 1 回だけ読む（通れば head の SHA を出す。書き込みなし）

pr-checks-apply:
	@go run ./scripts/workflow/pr-checks apply

pr-checks-check:
	@go run ./scripts/workflow/pr-checks check

line-checks-start:
	@go run ./scripts/workflow/pr-checks line-start

line-checks:
	@go run ./scripts/workflow/pr-checks line-status

# 番号を確かめるのは Go の側なので、make とシェルに値を解釈させない。コマンドラインの変数は
# 展開してから export されるので、書かれたままの値で上書きする。PR はほかのターゲットも使うので、
# 呼ばれたときだけにする。
ifneq ($(filter ci-verdict ai-ci-verdict,$(MAKECMDGOALS)),)
override PR := $(value PR)
export PR
endif
ci-verdict:
	@go run ./scripts/workflow/pr-checks verdict "$$PR"
