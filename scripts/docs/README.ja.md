# scripts/docs

文書とヘルプの生成。

|スクリプト|説明|実行元|
|---|---|---|
|`portal/gen-portal-docs.ts`|`manifest.yaml` に基づきソースドキュメントをポータルの `guides/` にコピー|`make gen-docs`|
|`portal/gen-docs-json.ts`|静的目次用のナビゲーション `docs.json` を生成|`make gen-docs`|
|`portal/gen-static-index.ts`|`docs.json` からポータルの静的目次を生成|`make gen-portal-build`|
|`make-help/`|`.makefiles/*.mk` を解析してターゲット説明を表示|`make help`|
