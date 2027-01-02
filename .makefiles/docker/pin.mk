## Docker base image / docker compose image の digest pin コマンド群
.PHONY: pin-images-resolve ## FROM / compose image の tag を digest へ解決し lockfile を更新
.PHONY: pin-images-apply ## lockfile を元に FROM / compose image を digest へ正規化
.PHONY: pin-images-check ## FROM / compose image が lockfile 通り固定済みか検証（書き換えなし・CI/hook用）

# supply-chain cooldown: N 日未満の新しすぎる digest は採用しない（0 で無効）
PIN_IMAGES_MIN_AGE_DAYS ?= 14
PIN_IMAGES_ALLOW_FRESH ?=
PIN_IMAGES_ONLY ?=
PIN_IMAGES_EXPECT ?=

pin-images-resolve:
	@go run ./scripts/toolchain/pin-images resolve --min-age-days=$(PIN_IMAGES_MIN_AGE_DAYS) --allow-fresh='$(PIN_IMAGES_ALLOW_FRESH)' --only='$(PIN_IMAGES_ONLY)' --expect='$(PIN_IMAGES_EXPECT)'

pin-images-apply:
	@go run ./scripts/toolchain/pin-images apply --only='$(PIN_IMAGES_ONLY)'

pin-images-check:
	@go run ./scripts/toolchain/pin-images check
