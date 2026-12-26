## シークレットスキャン（gitleaks）
# -----Dockerコンテナ内で実行するコマンド群-----
.PHONY: secret-scan ## ワーキングツリーのシークレットスキャンを実行
.PHONY: secret-scan-push ## まだ push していない commit が足した行のシークレットスキャンを実行
# -----CI内で実行するコマンド群-----
.PHONY: secret-scan-ci ## シークレットスキャンを実行(CI用)
.PHONY: secret-scan-push-ci ## 標準入力の tar（secret-scan-push が渡す）のシークレットスキャンを実行(CI用)
.PHONY: secret-scan-history-ci ## コミット履歴全体のシークレットスキャンを実行(CI用)

# -----Dockerコンテナ内で実行するコマンド群-----
secret-scan:
	@$(call tool_run,go_tool_runner) make secret-scan-ci

# 差分はホストの git で作る（go_tool_runner に git は無い）。標準入力は、pre-push フックが渡す
# push の一覧として読む。
secret-scan-push: REMOTE ?= origin
secret-scan-push:
	@go run ./scripts/workflow/push-additions -remote '$(REMOTE)' -- \
		sh -c '$(call tool_run,go_tool_runner,-T) make secret-scan-push-ci'

# -----CI内で実行するコマンド群-----
# --redact: 検出値をログ/PRコメントに出さない（漏洩二次被害の防止）
# --no-color: 非TTY（CI / lefthook ログ）で ANSI エスケープが化けないよう色付けを無効化する
secret-scan-ci:
	gitleaks dir . --no-banner --redact --no-color

# -v は、見つかった場所と Fingerprint を出すため（値は --redact で伏せる）。展開先は使い捨ての
# コンテナの中なので、後始末は要らない。
secret-scan-push-ci:
	@dir=$$(mktemp -d) && tar -x -f - -C "$$dir" && cd "$$dir" || exit 1; \
		[ -n "$$(find . -type f -size +0c)" ] || { echo "検査する行が届いていません。"; exit 1; }; \
		gitleaks dir . --config '$(CURDIR)/.gitleaks.toml' --gitleaks-ignore-path '$(CURDIR)' \
			--no-banner --redact --no-color -v || { \
		echo "本物の秘密なら、その commit から取り除いてから push してください（後の commit で消しても履歴に残ります）。"; \
		echo "誤検知なら、上の Fingerprint を .gitleaksignore に加えてください。"; \
		exit 1; \
	}

# git モードは履歴全体を走査する（dir との違いは .makefiles/README.md の
# secret-scan-history-ci 行）。secret-scan.yaml の週次実行が使う。
secret-scan-history-ci:
	gitleaks git . --no-banner --redact --no-color
