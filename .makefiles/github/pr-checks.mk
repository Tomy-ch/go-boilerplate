## pull request の検査の起動条件を SSOT から生成・検証するコマンド群
.PHONY: pr-checks-apply ## .github/settings/checks.json を各 workflow の on.pull_request の paths / branches へ反映
.PHONY: pr-checks-check ## 各 workflow の pull_request の起動条件が SSOT 通りか検証（書き換えなし・CI/hook用）

pr-checks-apply:
	@go run ./scripts/pr-checks apply

pr-checks-check:
	@go run ./scripts/pr-checks check
