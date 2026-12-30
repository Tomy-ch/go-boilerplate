# scripts/codegen

コードと契約の生成と、生成したものの検査。

|スクリプト|説明|実行元|
|---|---|---|
|`stamp-openapi-version/`|`release/vX.Y.Z` のブランチ名から `X.Y.Z` を導出し `openapi.yaml` の `info.version` に書き込む（先頭の `version:` 行のみ・冪等・非 release ref は no-op）。契約版のみで SHA / build metadata は付けない（commit 単位の追跡は runtime の `/version` の責務）。ホストの `go run` で実行する。|`auto-generate-docs.yaml`|
|`genctxkey/`|Echo コンテキストキーヘルパーの生成（Go コードジェネレータ）。`internal/controller/ctxhelper/generate.go` の `//go:generate` ディレクティブから `go generate ./...` 経由で実行される。|`make gen-go-code`|
|`remove-generated-go/`|追跡中の Go ファイルのうち、`Code generated` のヘッダを持つものを消す。`go generate` が書かない DAO と、`testdata` は除く。生成の前に走らせると、どの生成器ももう書かないファイルが、差分に削除として現れる。消すものが 1 つも無ければ失敗する|`gen-go-artifacts-check.yaml`|
|`openapi-client-check/`|bundle 済み spec（`openapi/openapi.gen.yaml`）を frontend generator（`orval`）に渡して `tmp/openapi-client/` へ生成し、SSE の契約型（`DeliveryEvent` / `ControlEvent` / `StreamCursor`）が生成物に現れなければ失敗する。`redocly lint` と Spectral は spec を文書として判定するだけで、消費側の generator が component を型にできるかは見ない — サーバ側の契約破りが表面化するのは client の生成済み検証だけになる（[openapi/boundary-ownership.md](../../openapi/boundary-ownership.ja.md)）という穴を埋める。生成物が空か宣言を含まない場合は「全型あり」ではなく退化入力（exit 2）として報告する。|`make openapi-client-check` / CI `oapi-lint.yaml`|

詳細は [genctxkey/README.ja.md](genctxkey/README.ja.md) を参照。
