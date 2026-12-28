# redmetrics

HTTP の RED（Rate / Errors / Duration）メトリクスの recorder と、その Echo ミドルウェアです。

## 役割

HTTP サービスの運用可観測性は RED シグナル（リクエストレート・エラーレート・レイテンシ）を土台としており、これらが信頼できるものであるためには、すべてのリクエストに対して一様に計測される必要があります。計測をミドルウェアとして分離することで、各ハンドラが独自に計測値を出さずとも 1 リクエストにつき一貫したメトリクス集合を記録できます。同時に、label 集合を意図的に低カーディナリティに抑えることで、生成される時系列が発散せず秘匿情報も含まないようにしています。

## 補足

- `Middleware(rec Recorder)` は Echo ミドルウェアを返します。`server.RecordOnCompletion` を使い、1 リクエストにつき多くて 1 回だけ記録します。`next` から戻った時点で送信済みならそこで、未送信ならエラーハンドラがエラー応答を書いた時点で記録します。このため status は常に実際に送った値です。duration は `next` から戻るまで、何も送らずにエラーになった場合はエラー応答を書くまでの時間です。
- 既知の限界: 何も書かれなかったリクエストと、エラーハンドラが本文を書けずに `500` のヘッダーだけを送ったリクエストは、計測されません。このミドルウェアが動く前に応答したリクエストも計測されません。CORS の事前確認と、申告された長さが上限を超える本文です。
- 運用系エンドポイント（`/metrics` など）は `ops.IsOpsPath` により計測対象から除外します。
- label は `method` / `route` / `status_code` / `status_class` のみで、高カーディナリティ・秘匿情報になりうる値（raw path・query・user id 等）は含めません。`method` は標準の HTTP メソッドのどれかで、それ以外の値は `other` と記録するので、クライアントがメソッドを作って時系列を増やすことはできません。`route` は Echo の route pattern（例: `/users/:id`）で、取得できない場合は `unknown` に丸めます。分類できない status も同様に `unknown` に丸めます。
- `Recorder` は 1 リクエスト分の記録インターフェースです。`PrometheusRecorder` はこれを実装し、`prometheus.Collector` も満たします。`NewPrometheusRecorder()` は副作用を持たず、`RegisterRecorder(reg, r)` がレジストリへ登録し `AlreadyRegisteredError` は無視します。
- 公開メトリクス: `http_server_requests_total`（counter）と `http_server_request_duration_seconds`（histogram, デフォルトバケット）。
- `mock/` には mockgen 生成の `Recorder` モックが置かれます。手で編集しないでください。
