## 初期化・撤去ツールの起動方法

# 引数と連鎖は .makefiles/github/operation/setup-repository.mk のレシピが持つ。
# 値を `=` で定義するのは、TSX を参照の時点で展開させるため。

# setup-localize:begin
SETUP_TOOL_RUNNER = docker compose run --rm node_tool_runner $(TSX)
SETUP_REPLACE_MODULE = $(SETUP_TOOL_RUNNER) scripts/setup/replace-module
SETUP_REPLACE_APP_METADATA = $(SETUP_TOOL_RUNNER) scripts/setup/replace-app-metadata
SETUP_REPLACE_REPOSITORY_REFERENCE = $(SETUP_TOOL_RUNNER) scripts/setup/replace-repository-reference
SETUP_REPLACE_LICENSE_COPYRIGHT = $(SETUP_TOOL_RUNNER) scripts/setup/replace-license-copyright
SETUP_REPLACE_CODEOWNERS = $(SETUP_TOOL_RUNNER) scripts/setup/replace-codeowners
SETUP_VERIFY_SETUP = docker compose run --rm \
	-e MODULE -e REPOSITORY -e COPYRIGHT_HOLDER -e COPYRIGHT_YEAR -e CODE_OWNERS \
	node_tool_runner $(TSX) scripts/setup/verify-setup
# setup-localize:end
# boilerplate-only:begin
SETUP_REMOVE_BOILERPLATE_IDENTITY = docker compose run --rm node_tool_runner $(TSX) scripts/setup/remove-boilerplate-identity
# boilerplate-only:end
# sample-api:begin
SETUP_REMOVE_SAMPLE_API = docker compose run --rm node_tool_runner $(TSX) scripts/setup/remove-sample-api

# git status と make help を読むため、ツールランナーを経由せずホストで走らせる（worktree では .git が
# マウント外の実体を指すファイルで、コンテナ内から辿れない）。scripts の依存もホスト側に要る。無いと、
# 削除は済んだのに検証だけ走らないという、検証の失敗と区別が付かない状態で止まる。
SETUP_VERIFY_SAMPLE_REMOVAL = pnpm install --dir scripts --frozen-lockfile && $(TSX) scripts/setup/verify-sample-removal
# sample-api:end

# git commit を積むため、ツールランナーを経由せずホストで走らせる。
SETUP_REMOVE_LICENSED_SCANNERS = $(TSX) scripts/setup/remove-licensed-scanners
# lang-choice:begin
# git commit を積むため、ツールランナーを経由せずホストで走らせる。
SETUP_REMOVE_DOC_LANGUAGE = $(TSX) scripts/setup/remove-doc-language
# lang-choice:end
