# observability/provider

> このファイルは [README.md](README.md) の日本語訳です。直接編集せず、英語の正本を更新してから同期してください。

このアプリケーションの OpenTelemetry の**リソースと 3 つの Provider**（tracer / meter / logger）、その OTLP の送信先、それらをシャットダウンするハンドルです。

親の `observability` を import するのは propagator のためだけで、親はこのパッケージを import しません。Provider の登録は DI 層で行います。環境変数と、起動を止める条件は、親の README の [設定境界](../README.ja.md#設定境界typed-configベンダー非依存-otlp) にあります。

## 構成

|ファイル|役割|
|---|---|
|`provider.go`|`NewResource`、`NewTracerProvider`、`NewMeterProvider` と、具象 Provider を `trace.TracerProvider` / `metric.MeterProvider` IF として公開する `ProvideTracerProvider` / `ProvideMeterProvider`|
|`log_provider.go`|`NewLoggerProvider` と `NewLogCore`|
|`otlp_endpoint.go`|有効な信号の設定を検査し、信号ごとの送信先を決める|
|`shutdown.go`|`ProviderShutdowner`（otel 非依存の後始末ハンドル）と `NewProviderShutdowner`。di の shutdown hook が利用|

このパッケージのうち、単体テストのカバレッジを免除した分岐は、親の README の [テストカバレッジ例外](../README.ja.md#テストカバレッジ例外超法規的措置) にあります。

## NewTracerProvider

OpenTelemetry のトレーサープロバイダを初期化します。

```go
func NewTracerProvider(obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource) (*sdktrace.TracerProvider, error)
```

特徴

- 与えられたリソースで OpenTelemetry TracerProvider を生成
- `otel.SetTracerProvider` に登録
- W3C `TraceContext` + `Baggage` 伝播器を `otel.SetTextMapPropagator` で登録
  （サービス跨ぎのトレース継続に必須）
- OTLP `SpanExporter`（batch processor）は `TracesEnabled()` のときのみ構築（無効時は何も送出せず goroutine も動かないが、span は有効な ID を持つ）
- サンプラはコードで `ParentBased(AlwaysSample)` に設定するため、`OTEL_TRACES_SAMPLER` では変わらない
- ライフサイクル非依存：`Shutdown` を公開する具象 `*sdktrace.TracerProvider` を返し、
  シャットダウン登録は di 層（`hook.RegisterObservabilityShutdownHooks`）が担う。これにより
  このパッケージは `di/lifecycle` への依存を持たない。

アプリケーションの DI 初期化で利用されます。

## NewResource / NewMeterProvider

```go
func NewResource(appCfg config.ApplicationConfig, bi system.BuildInfo) (*resource.Resource, error)
func NewMeterProvider(obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource) (*sdkmetric.MeterProvider, error)
```

- `NewResource` は `service.name` / `deployment.environment` / `service.version` /
  `service.revision` / `service.build_date` をアプリ設定 + ビルド情報から付与した共有 OTel
  リソースを構築します。
- `NewMeterProvider` は `NewTracerProvider` と対称で、`otel.SetMeterProvider` への登録は
  常に行います。periodic な `MetricReader` の構築と Go **ランタイムメトリクス**計装の開始は、
  `MetricsEnabled()` のときのみ行います（no-op フォールバック時はどちらもスキップ）。これも
  ライフサイクル非依存で、具象 `*sdkmetric.MeterProvider` を返し `Shutdown` 登録は di の hook が担う。
  シャットダウン hook は、3 つの具象プロバイダから作る `ProviderShutdowner` を受け取るため、
  hook の登録によってプロバイダが構築される。

## NewLoggerProvider / NewLogCore（OTLP ログ）

```go
func NewLoggerProvider(obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource) (*sdklog.LoggerProvider, error)
func NewLogCore(obsCfg config.ObservabilityConfig, appCfg config.ApplicationConfig, lp *sdklog.LoggerProvider) logging.LogCore
```

- `NewLoggerProvider` は OTLP ログエクスポータ（batch processor）を `LogsEnabled()` のとき
  のみ構築します（無効時は processor 無しのリソースのみプロバイダ＝goroutine 無し）。
- `NewLogCore` は、アプリの `zap` ログを LoggerProvider へ橋渡しして OTLP 送出する `otelzap`
  core を返します。`LogsEnabled()` が偽なら `nil` を返し、`zap` は stdout 出力のみを続けます。
  これは trace / metric に並ぶ第 3 のシグナルで、アプリケーションコードは変わらず exporter の
  トグルだけが変わります。
