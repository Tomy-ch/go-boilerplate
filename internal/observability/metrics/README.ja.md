# observability/metrics

> このファイルは [README.md](README.md) の日本語訳です。直接編集せず、英語の正本を更新してから同期してください。

このアプリケーションの **OTel meter instruments** です。値を記録するサブシステムごとに、型が 1 つあります。`MetricsEnabled()` のとき OTLP で送出します。

`internal/` のほかのパッケージは import しません。親の `observability` も、このパッケージを import しません。provider は親に置いたままで、計装のコンストラクタは `MeterProvider` を引数で受け取ります。

配下のディレクトリには Prometheus collector（[buildinfo](buildinfo/README.ja.md)、[queue](queue/README.ja.md)）があります。こちらは送出せず、プロセスから scrape されます。

## Instruments

ラベルは低カーディナリティで、秘匿値 / PII を載せません。

|コンストラクタ|Meter (`go-boilerplate/...`)|Instruments|所有|
|---|---|---|---|
|`NewOutboxMetrics`|`/outbox`|`outbox.lag_seconds`（gauge）, `outbox.dead`（counter）, `outbox.blocked_streams`（gauge）。いずれも `channel` ラベルを持つ|outbox relay|
|`NewWorkerMetrics`|`/worker`|`received` / `processed` / `failed` / `retried` / `dlq` / poll・extend errors（counter）, latency（histogram）, in-flight（up-down）|worker engine（broker 非依存）|
|`NewIdempotencyMetrics`|`/idempotency`|`requests` / `failures` / `expired_cleanup` / `expired_cleanup_failure`（counter）。ラベルは `operation_id` / `result` / `phase` / `job` に限定|冪等性サブシステム|
|`NewHTTPClientMetrics`|`/httpclient`|RED（`requests` / `errors`, latency histogram）+ `retries`, in-flight, `breaker_state` gauge|外向き HTTP client substrate|
|`NewRealtimeMetrics`|`/realtime`|接続（active / accepted / reconnects / rejected / closed / duration）、replay と catch-up（executions / events / depth / failures / in-flight / admission timeouts / lag）、配送（latency、EventLog の appends と lag、wakeup publish failures、recovery、失効の照合）、cleanup（lease heartbeat failures / executions / instances）。label は `reason` / `trigger` / `result` / `outcome` に限る|Realtime Delivery（serve・relay・cleanup ジョブが meter を共有し、提供は各 process の DI module）|

`RealtimeResultOK` / `RealtimeResultError` / `RealtimeResultConflict` は、realtime の meter の `result` ラベルの値です。

## instrument を足すとき

- `meterBuilder` を通して宣言します。生成の最初のエラーを保持します。
- コンストラクタは、記録するプロセスの DI module に登録します。
- realtime の instrument は `realtime_metrics.go` だけで宣言します。`internal/architest` が、そのファイルの名前とラベルを検査し、`internal/observability` の配下で、テスト以外のほかのファイルが realtime の meter の名前を使うことと、`RealtimeMetrics` にメソッドを足すことを禁じます。

このディレクトリの外のコードは、`otelmetrics` という別名で import します。`metrics` は、変数やほかのパッケージの名前として既に使われているためです。

## テストサポート

|関数|説明|
|---|---|
|`NewNoopWorkerMetrics`|no-op meter 上の `WorkerMetrics`|
|`NewNoopHTTPClientMetrics`|no-op meter 上の `HTTPClientMetrics`|
|`NewNoopOutboxMetrics`|no-op meter 上の `OutboxMetrics`|
|`NewNoopRealtimeMetrics`|no-op meter 上の `RealtimeMetrics`|
|`NewObservedWorkerMetrics`|計上値を `CounterValue` で読み出せる `WorkerMetrics`|
|`NewObservedHTTPClientMetrics`|計上値を `LabelValues` で読み出せる `HTTPClientMetrics`|
|`NewObservedRealtimeMetrics`|計上値を `CounterValue` / `HistogramCount` で読み出せる `RealtimeMetrics`|

テスト戦略は [親の README](../README.ja.md#テスト戦略) にあります。

## テストカバレッジ例外（超法規的措置）

|ファイル|関数|未被覆分岐|除外理由|
|---|---|---|---|
|`test_kit.go`|`NewNoop{Worker,HTTPClient,Outbox}Metrics`|`t.Fatalf` ガード|テスト補助 helper。no-op provider は失敗せず、`*testing.T` は署名変更なしに fake 化できない|

エントリを足すときの決まりは [親の README](../README.ja.md#テストカバレッジ例外超法規的措置) にあります。
