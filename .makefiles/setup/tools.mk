## 初期化・撤去ツールの起動方法

# 引数と連鎖は .makefiles/github/operation/setup-repository.mk のレシピが持つ。
# 値を `=` で定義するのは、TSX を参照の時点で展開させるため。

# setup-localize:begin
SETUP_REPLACE_MODULE = go run ./scripts/setup/replace-module
SETUP_REPLACE_APP_METADATA = go run ./scripts/setup/replace-app-metadata
SETUP_REPLACE_REPOSITORY_REFERENCE = go run ./scripts/setup/replace-repository-reference
SETUP_REPLACE_LICENSE_COPYRIGHT = go run ./scripts/setup/replace-license-copyright
SETUP_REPLACE_CODEOWNERS = go run ./scripts/setup/replace-codeowners
SETUP_VERIFY_SETUP = go run ./scripts/setup/verify-setup $(SETUP_DRY_RUN_FLAG)
# setup-localize:end
# boilerplate-only:begin
SETUP_REMOVE_BOILERPLATE_IDENTITY = go run ./scripts/setup/remove-boilerplate-identity
# boilerplate-only:end
# sample-api:begin
SETUP_REMOVE_SAMPLE_API = docker compose run --rm node_tool_runner $(TSX) scripts/setup/remove-sample-api

# git status と make help を読むため、ツールランナーを経由せずホストで走らせる（worktree では .git が
# マウント外の実体を指すファイルで、コンテナ内から辿れない）。scripts の依存もホスト側に要る。無いと、
# 削除は済んだのに検証だけ走らないという、検証の失敗と区別が付かない状態で止まる。
SETUP_VERIFY_SAMPLE_REMOVAL = pnpm install --dir scripts --frozen-lockfile && $(TSX) scripts/setup/verify-sample-removal
# sample-api:end

# git commit を積むため、ツールランナーを経由せずホストで走らせる。
SETUP_REMOVE_LICENSED_SCANNERS = go run ./scripts/setup/remove-licensed-scanners
# lang-choice:begin
# git commit を積むため、ツールランナーを経由せずホストで走らせる。
SETUP_REMOVE_DOC_LANGUAGE = go run ./scripts/setup/remove-doc-language
# lang-choice:end
