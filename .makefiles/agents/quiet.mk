## エージェント向けの静音実行（`make ai-<target>`）
#
# `make ai-<target>` は <target> の出力をまるごと退避し、失敗したときだけログの場所を 1 行で
# 示す（成功時は無出力、終了コードは素通し）。接頭辞である理由、対象外のターゲット、ログを
# 成功時も残す理由は .makefiles/README.md の Conventions / Notes が所管する。

AI_LOG_DIR ?= tmp/ai-logs

.PHONY: clean-ai-logs ## エージェント用ログ（tmp/ai-logs）を削除する

# `make ai-<target>` で <target> を静かに実行する。ターゲット名は `ai-` で始めない
# （明示ルールはパターンルールより優先されるため壊れはしないが、読み手が迷う）。
# `ai-` を重ねた名前は断る。`ai-infra-down` を禁止しても `ai-ai-infra-down` で届くため。
ai-%:
	@$(if $(filter ai-%,$*),echo "❌ ai- を重ねた $@ は実行しません" >&2; exit 1)
	@mkdir -p "$(AI_LOG_DIR)"
	@log=$$(mktemp "$(AI_LOG_DIR)/$*.XXXXXX") || exit $$?; \
	$(MAKE) --no-print-directory "$*" >"$$log" 2>&1; \
	status=$$?; \
	latest="$(AI_LOG_DIR)/$*.txt"; \
	if [ ! -d "$$latest" ] && ln "$$log" "$$log.latest" 2>/dev/null; then \
		mv -f "$$log.latest" "$$latest" 2>/dev/null || rm -f "$$log.latest"; \
	fi; \
	if [ $$status -ne 0 ]; then \
		printf '%s を読み込んでください（make %s が exit %s で失敗）\n' "$$log" "$*" "$$status"; \
	fi; \
	exit $$status

clean-ai-logs:
	@rm -rf "$(AI_LOG_DIR)"
