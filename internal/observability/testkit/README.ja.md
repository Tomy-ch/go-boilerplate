# observability/testkit

> このファイルは [README.md](README.md) の日本語訳です。直接編集せず、英語の正本を更新してから同期してください。

計装が出す内容を文字列にする記録器です。変更の前後の出力を、項目ごとではなく全体で比べるために使います。

OTel SDK だけを import し、`internal/` のパッケージは import しません。そのため、テレメトリを出すどのパッケージからも循環なしに使えます。

## 記録器

- `NewMetricRecorder(t) *MetricRecorder` - `MeterProvider()` を計装へ渡し、`Render(t, measured...)` で読みます。各メトリクスをスコープ・名前・種類・temporality・単位・説明つきで、各データポイントをラベルの全組つきで描画します。値が実時計に由来する histogram は `measured` に名前を挙げます。件数と bucket の境界は残り、実測値だけが伏せられます。値が負のときは、伏せずに `<invalid>` と描画します。`HistogramSum(t, name)` は伏せる前の合計を返すので、テストが測った時間の範囲と照らせます。
- `NewLogRecorder(t) *LogRecorder` - `LoggerProvider()` をログ core へ渡し、`Render()` で読みます。標準の相関欄（`trace_id` / `span_id` / `flags`）は独立した行に出るので、同名の属性と取り違えません。
- `NewOTLPReceiver(t) *OTLPReceiver` - テストのプロセス内に立てる OTLP/HTTP の受信口です。`Paths()` は、届いた信号のパスを返します。`PathsContaining(part)` は、本文に `part` を含むパスだけを返します。本文は復号しません。

## 補助

- `SpanStateOf(ctx) SpanState` - `ctx` の span が有効か、記録中かを返します。OTel を import できないパッケージのためのものです。`SpanIDsOf(ctx)` は、その trace ID と span ID を返します。
- `PreserveGlobalProviders(t)` - テストの終了時に、global の provider と propagator を元へ戻します。先に OTel の既定値から取得した tracer や meter は、プロセスが終わるまで no-op のままで、後で登録した provider へは切り替わりません。global はプロセス全体で共有されるので、これを使うテストは、global を読む・差し替えるほかのテストと並列に走らせられません。

## 期待値のファイル

期待する文字列は、テストの隣の `testdata/*.golden` に置き、`go:embed` で読み込みます。モジュール名は `<module>` と書き、比べる前に `ExpandModule(golden)` で展開します。新しいプロジェクトでモジュール名を変える道具が、`.golden` のファイルを対象にしないためです。今の出力からファイルを書き直す切り替えは、意図して置いていません。差分は読むべきものであり、自動の更新は読まずに受け入れることになるためです。
