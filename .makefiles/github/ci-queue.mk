## pull request の CI の順番を見て、指定した pull request の実行を止め、再開するコマンド群
# -----ホスト上で実行するコマンド群-----
.PHONY: ci-queue ## 開いている pull request を CI が始まった順に出す（読むだけ。WORKERS=<数> で枠と空きも出す）
.PHONY: ci-hold ## PR=<番号> の今の先頭の、終わっていない実行を止める
.PHONY: ci-resume ## PR=<番号> の今の先頭の、取り消された実行を起こす

ci-queue:
	@go run ./scripts/workflow/ci-queue list -workers "$(WORKERS)"

ci-hold:
	@go run ./scripts/workflow/ci-queue hold "$(PR)"

ci-resume:
	@go run ./scripts/workflow/ci-queue resume "$(PR)"
