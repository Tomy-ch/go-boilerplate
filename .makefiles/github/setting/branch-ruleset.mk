## ブランチ保護ルールを設定する
.PHONY: apply-branch-protection ## .github/settings/branch-protection.json のルールセットを対象リポジトリに適用

apply-branch-protection:
	@set -e; \
	RULESETS=$$(jq -ce 'if type == "array" and length > 0 and ([.[].name] | length == (unique | length)) then .[] else error("ruleset names must be unique") end' .github/settings/branch-protection.json); \
	REPO=$$(gh repo view --json name,owner -q '.owner.login + "/" + .name'); \
	EXISTING=$$(gh api --paginate "/repos/$$REPO/rulesets?includes_parents=false"); \
	printf '%s\n' "$$RULESETS" | while IFS= read -r RULESET; do \
		NAME=$$(printf '%s\n' "$$RULESET" | jq -er '.name'); \
		ID=$$(printf '%s\n' "$$EXISTING" | jq -ers --arg name "$$NAME" 'add | [.[] | select(.name == $$name) | .id] | if length > 1 then error("duplicate remote ruleset") else (first // "") end'); \
		URL="/repos/$$REPO/rulesets"; \
		METHOD=POST; \
		if [ -n "$$ID" ]; then METHOD=PUT; URL="$$URL/$$ID"; fi; \
		printf '%s\n' "$$RULESET" | gh api --method "$$METHOD" -H "X-GitHub-Api-Version: 2022-11-28" "$$URL" --input - > /dev/null; \
		echo "✅ $$REPO の $$NAME を適用しました。"; \
	done
