# observability

Echo 用の OpenTelemetry トレーシングミドルウェアです。

## 役割

分散トレーシングは有用であるためにすべてのリクエストを一律にラップする必要があり、スパン生成を各ハンドラに通すのは反復的で誤りやすくなります。トレースの起点をミドルウェアとして分離することで、リクエストごとのサーバスパンを一箇所で開始でき、下流の層は伝播されたトレースコンテキストを自動的に引き継ぎ、ハンドラは計装コードの繰り返しから解放されます。

## 補足

- `Middleware()` は OTel（`echootel`）トレーシングミドルウェアを返します。`PassthroughMiddleware()` は次のハンドラへそのまま渡す no-op ミドルウェアを返します。DI 層はトレースが無効（`ObservabilityConfig.TracesEnabled()` が false）のとき passthrough を選択するため、登録側で条件分岐を持たずに常にミドルウェアスロットが埋まります。
- ミドルウェアはサーバ名を受け取りません。`echootel` の `Config.ServerName` は `server.address` / `server.port` 属性に使うサーバの正式ホスト名であり、サービス名（OTel の Resource が持つ）ではありません。空のままにするとリクエストの `Host` から解決されます。
- サーバーの span と、`echootel` の HTTP メトリクスに記録するステータスは、クライアントが受け取るものと同じです。`echootel` は、エラーハンドラが応答を書く前に、エラーからステータスを読んで記録するため、そのままでは `apperror` が 500 と記録されます。そこで `Middleware()` は、`errorhandler.StatusOf` が解決したステータスを持つエラーを `echootel` に渡します。timeout ミドルウェアは span の外側でエラーを変換するので、先に `timeout.ConvertError` を通します。外側のミドルウェアには元のエラーをそのまま返し、`error.type` と status の説明も元のエラーを表します。span の外側に、エラーのステータスを変えるミドルウェアを足すときは、ここにも同じように反映してください。
- エラーの応答を書けず、まだ何も送っていない場合、エラーハンドラは 500 に切り替えますが、span には送ろうとしたステータスが残ります。その場合は `failed to write error response` のログで分かります。
