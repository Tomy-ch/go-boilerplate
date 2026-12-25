## Closed Loop（AI 開発フィードバック）のコマンド群
#
# 打刻は .agents/closed-loop/marks.sh が hook / スキル / git フックから行う。ここは読む側と送る側。
#
# どれもホスト実行にしている。打刻は git の共通ディレクトリ、トランスクリプトは利用者のホーム配下に
# あり、gh は利用者の認証を要る。どれもコンテナからは届かない。
# -----ホストで実行するコマンド群-----
.PHONY: closed-loop-report ## 打刻された開発の窓のフェーズ区間と異常を報告する
.PHONY: closed-loop-send ## 閉じたが未送出の窓を Feedback Issue へ送る
.PHONY: closed-loop-send-dry ## 送出せずに、送る内容だけを表示する
.PHONY: closed-loop-weekly ## 期間内の Feedback Issue を集計し検討課題を並べる（既定は直近に完了した月曜〜日曜。FROM= TO= で期間指定）

# -----ホストで実行するコマンド群-----
closed-loop-report:
	@scripts/node_modules/.bin/tsx scripts/closed-loop

closed-loop-send:
	@.agents/closed-loop/send.sh

closed-loop-send-dry:
	@.agents/closed-loop/send.sh --dry-run

closed-loop-weekly:
	@scripts/node_modules/.bin/tsx scripts/closed-loop/weekly \
		$(if $(FROM),--from $(FROM)) $(if $(TO),--to $(TO))
