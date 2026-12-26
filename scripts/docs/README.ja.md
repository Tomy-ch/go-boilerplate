# scripts/docs

文書とヘルプの生成。

|スクリプト|説明|実行元|
|---|---|---|
|`portal/`|`docs/portal/manifest.yaml` から文書のポータルを作る。`guides` はソースドキュメントを `guides/` へコピーし、`docs-json` はナビゲーションの `docs.json` を書き、`index` はそこから静的目次を作る|`make gen-docs` / `make gen-portal-build`|
|`make-help/`|`.makefiles/*.mk` を解析してターゲット説明を表示|`make help`|
