# docker compose のプロジェクト構成（infra 層 / app 層）
#
# 固定ポートでしか動けないサービスは全 checkout で 1 インスタンスを共有して INFRA_PROJECT に置き、
# checkout 毎に要る api_server / mock_auth_server だけを per-checkout のプロジェクトへ分ける。
# 各変数の役割は .makefiles/README.md「Compose project definitions (compose.mk)」参照。
INFRA_PROJECT ?= $(if $(GOBP_DB_SHARED_PROJECT),$(GOBP_DB_SHARED_PROJECT),gobp-shared)
INFRA_SERVICES ?= database observability garage elasticmq dynamodb_local goaws
APP_SERVICES ?= api_server mock_auth_server

# DB ツーリング（go_tool_runner / docker compose exec database）は共有 DB と同じネットワークで
# 動く必要があるため、プロジェクト名を明示しない compose 呼び出しは INFRA_PROJECT に寄せる。
COMPOSE_PROJECT_NAME ?= $(INFRA_PROJECT)
export COMPOSE_PROJECT_NAME

# slot-acquire と serve を 1 回の make に並べても取得後の公開ポートが使われるよう、スロット定義はレシピ内で読む。
override LOAD_SLOT = set -a; if [ -f .gobp-db-slot ]; then . ./.gobp-db-slot; fi; set +a

# ホストの gh からトークンを借りる理由は
# docs/maintenance/local-environment.md「Image builds borrow the host's GitHub token」参照。
LOAD_GH_TOKEN = export GITHUB_TOKEN="$${GITHUB_TOKEN:-$$(gh auth token 2>/dev/null || true)}"

# 起動対象は常にサービス名で明示するため、profile 指定は対象を絞る用途ではなく有効化のためだけに置く
# （COMPOSE_INFRA は profile 無指定。tools 等でサービス名を省く呼び出しがあり、development を混ぜられない）。
COMPOSE_INFRA = $(LOAD_GH_TOKEN); docker compose -p $(INFRA_PROJECT)
override COMPOSE_APP = $(LOAD_SLOT); $(DB_SLOT_ENV_EXPORTED); $(LOAD_GH_TOKEN); \
	docker compose -p "$${APP_PROJECT:?この worktree は app のプロジェクトを持ちません。make slot-acquire を実行してください}" \
	-f docker-compose.yaml -f docker-compose.attach.yaml $(if $(filter 1,$(LOCAL_SIGN_IN)),-f docker-compose.local-sign-in.yaml) --profile development

TOOL_RUNNERS = go_tool_runner node_tool_runner python_tool_runner
TOOL_COMPOSE = docker compose -f docker-compose.yaml -f docker/tools/compose.yaml

# 標準入力を閉じるのは、secret-scan-push が渡す tar を、後のコマンドに残すため。
# platform を空でも渡すのは、組むときに使わない .env の値で、起動だけが別の platform を求めないため。
tool_image = TOOL_IMAGE_TAG="$$(go run ./scripts/toolchain/tool-image $(1) < /dev/null)" || exit 1; export TOOL_IMAGE_TAG DOCKER_DEFAULT_PLATFORM="$${DOCKER_DEFAULT_PLATFORM-}"

# $(1) のツールランナーを起動する。$(2) は docker compose run に足す指定。
tool_run = $(call tool_image,$(1)); $(TOOL_COMPOSE) run --rm $(if $(2),$(2) )$(1)

# スロットと git 文脈から導かれる値（DB_LOCAL / DB_TEST / APP_PROJECT / AUTH_ISSUER /
# INFRA_NO_RECREATE / REALTIME_*）の導出は internal/cli/dbslot だけが持つ。レシピ内で 1 回解決して
# 読む（パース時に置くと make の全呼び出しにビルドが乗るため）。
# make 側に同じ導出を書き写さないこと（理由は internal/cli/dbslot/README.md「Resolved values」）。
# LOAD_SLOT が読むのはスロットの生の値（API_HOST_PORT など）で、こちらは導出済みの値を読む。
# 解決に失敗したときは `exit 1` を eval させて止める。空の解決結果で走らせると、リンク worktree の
# 検出が黙って外れたまま共有インフラを触ることになる。
override DB_SLOT_ENV = eval "$$(go run ./cmd/ db-slot env || echo 'exit 1')"

# 解決値を環境変数として撒く版。compose ファイルの ${DB_LOCAL} / ${REALTIME_*} と、その名前を読む子プロセスが使う。
# host の go test へ渡す値は GO_TEST_ENV が選ぶ。
override DB_SLOT_ENV_EXPORTED = set -a; $(DB_SLOT_ENV); set +a

# 共有インフラへ up を打つレシピは、RESOLVE_INFRA_FLAG を先に走らせ、INFRA_NO_RECREATE_SH を up へ渡す。
# ほかの checkout が使用中なら稼働中のコンテナを作り直さない（判定は internal/cli/dbslot の InfraGuard、
# 理由は docs/maintenance/db-worktree-pool.md「Re-creation of the infra layer」）。
# INFRA_NO_RECREATE をコマンド行で渡せば判定より優先し、空なら使用中でも定義に合わせて作り直す。
# 環境の値は --no-recreate だけを読む。環境に残った空の値で保護が外れないようにするため。
override infra_flag_on_command_line = $(filter command,$(firstword $(origin INFRA_NO_RECREATE)))
override infra_flag_in_environment = $(filter --no-recreate,$(INFRA_NO_RECREATE))
override RESOLVE_INFRA_FLAG = $(if $(infra_flag_on_command_line)$(infra_flag_in_environment),:,infra_flag="$$(go run ./cmd/ db-slot infra-flag)" || exit 1)
override INFRA_NO_RECREATE_SH = $(if $(infra_flag_on_command_line),$(INFRA_NO_RECREATE),$(or $(infra_flag_in_environment),$$infra_flag))
