# instrumentation

`instrumentation` は、HTTP レイヤーにおける **可観測性（Observability）と ID 付与（RequestID）を提供するミドルウェア DI モジュール群**をまとめたディレクトリです。

Tracing / Logging / Metrics の基盤となる **リクエスト識別子の生成**と**トレース連携ミドルウェア**を提供します。

## モジュール一覧

|モジュール|種別|Priority|説明|
|---|---|---|---|
|`RequestIDModule()`|Use|1|リクエスト単位の一意な ID を生成|
|`ObservabilityModule()`|Use|2|OpenTelemetry トレーシング統合|
|`HTTPRedMetricsModule()`|Use|6|HTTP RED メトリクス（request count / duration / status）を Prometheus recorder で計測|
|`LoggingModule()`|Use|9|HTTP リクエスト / レスポンスの構造化ログ|

## Priority 順序

RequestID（Priority 1）→ Observability（Priority 2）の順で、**ID 付与 → トレース開始**となるよう設計されています。

HTTPRedMetrics（Priority 6）は Observability の後に動くため、トレースコンテキスト確立後に計測できます。OpenAPI の検証（7）より**外側**にあるため、検証や認証で断られたリクエストも計測され、計測した duration には検証と認証の時間が含まれます。Logging（9）よりも**外側**にあるため、Logging まで届いたリクエストの duration には Logging が行を書く時間が含まれます。`request received` は常に含まれ、ハンドラが戻る前に送信済みの応答では `request handled` も含まれます。何も送らずにエラーになった場合は、`request handled` を書く前に HTTPRedMetrics が記録します。

## 注意点

- RequestID / Observability / HTTPRedMetrics / Logging は **UseMiddleware として Priority 付きで適用**
- Observability は `ObservabilityConfig` に依存 — **本番 / 非本番で挙動が変わる可能性あり**
- `HTTPRedMetricsModule()` は DB モジュールが提供する `prometheus.Registerer` に recorder を登録するため、メトリクスは同一の `/metrics` エンドポイントで公開される。運用系パス（`/metrics`, `/health` 等）は計測対象から除外される
- ミドルウェア追加や Priority 変更時は、他の UseMiddleware との衝突に注意
