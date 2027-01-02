.PHONY: opencode-check ## OpenCode の設定、参照、フックと打刻スクリプトの構文を検査
opencode-check:
	@node .opencode/check.mjs
	@sh -n .agents/closed-loop/marks.sh
	@git diff --check HEAD
