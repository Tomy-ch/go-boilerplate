# Observability サブシステム設計リファレンス

本書は observability サブシステムの **役割論・シグナルのライフサイクル・実装箇所・提供機能・integrator が書く箇所・用語** を、実装を精査して 1 枚にまとめた参照資料です。パッケージ API の概要は README、計装対象のサブシステムは [worker.ja.md](worker.ja.md) / [outbox.ja.md](outbox.ja.md) / [idempotency.ja.md](idempotency.ja.md) / [rest.ja.md](rest.ja.md) を参照。

---

## 1. 役割論（何を・何のために）

observability は **レイヤーではなく**、各層が OpenTelemetry の 3 シグナル（**traces / metrics / logs**）を、どの層も OTel SDK を知らないまま送出するために依拠する **横断的な基盤（substrate）**です。アプリケーションコードは小さな `LayerTracer` / helper 面だけに依存し、SDK は **`internal/observability` に封じ込め**られています。

以下すべてを規定する 2 つの不変条件：

- **ベンダー非依存な OTLP のみ。** 本パッケージは Collector / Agent サイドカーへ OTLP を話す土台を配線するだけです。ベンダー固有（Grafana / Datadog / New Relic）はその Collector 側にあり、ここには持ち込みません。
- **config 駆動・独立ゲート・フェールセーフ。** 各シグナルは自分の `OBS_*_EXPORTER` 値で有効化され、無効時は no-op フォールバック（exporter 無し・goroutine 無し）になります。observability の失敗が業務処理に影響してはなりません。ただし、有効にしたシグナルの設定で送出できないのは設定の誤りなので、起動を止めます。

責務分担（誰が何を持つか）：

| コンポーネント | 層 | 責務 | 持たないもの |
| --- | --- | --- | --- |
| **providers**（`TracerProvider` / `MeterProvider` / `LoggerProvider`） | observability/provider | config でゲートしつつシグナル別に SDK パイプラインを構築 | 送出先ポリシー・ベンダー knob |
| **`TracerFactory` / `LayerTracer`** | observability | レイヤー別 span 名前空間 | 業務ロジック・ログ行 |
| **meter instruments**（`OutboxMetrics` / `WorkerMetrics` / `IdempotencyMetrics` / `HTTPClientMetrics`） | observability/metrics | meter を所有し型付き記録メソッドを公開 | いつ何を記録するか（所有サブシステムが決める） |
| **Prometheus collectors**（`buildinfo` / `queue`） | observability | scrape エンドポイントにプロセス/broker 状態を公開 | OTLP push |
| **アプリケーションコード**（usecase / repository と、生成された strict handler の外の controller） | controller / usecase / infra | 適切な瞬間に span を `Start` / metric を記録 | provider 構築・exporter 選択 |
| **`StrictMiddleware`**（`httpstack/observability`） | controller | 生成された strict handler のメソッドの呼び出しごとに、バインドと外側の strict middleware の検査の後で、controller の span を 1 つ開始 | HTTP のルート span、usecase / infra の span |
| **DI 配線**（`ObservabilityModule` + shutdown hook） | di | providers の提供・`Shutdown` 登録 | 業務ロジック |
| **`ObservabilityConfig`** | config | `OBS_*` の typed 設定（exporter トグル・protocol・masking・対象ステータス） | ベンダー固有 OTLP キー |
| **`EndpointConfig`** | config | 共用の送出先 `ENDPOINT_OTLP` | 資格情報（Collector 側に置く） |

設計原則（不変条件）：**providers はライフサイクル非依存**である — 具象 SDK provider（`Shutdown` を公開）を返し、shutdown 登録は DI hook に委ねる。ゆえに `observability` は `di/lifecycle` を import しない。

---

## 2. シグナルのライフサイクル（状態遷移）

### 2.1 provider 構築（シグナル別・config ゲート）

各 provider は同型：有効なら OTLP exporter を構築して接続、無効なら常駐 goroutine を持たない no-op provider を返す。

```mermaid
stateDiagram-v2
    [*] --> Checking: New{Tracer,Meter,Logger}Provider(obsCfg, epCfg, res)
    Checking --> Invalid: 有効なシグナルのどれかの設定に誤りがある
    Checking --> Deciding: 有効なシグナルの設定はすべて正しい
    Invalid --> [*]: 起動エラー
    Deciding --> Exporting: <Signal>Enabled()  (OBS_*_EXPORTER active)
    Deciding --> NoOp: disabled (empty / none)
    Exporting --> Registered: exporter 接続 (BatchProcessor / PeriodicReader) + otel.Set*
    NoOp --> Registered: resource のみの provider・processor 無し・goroutine 無し
    Registered --> ShuttingDown: DI OnStop → ProviderShutdowner.Shutdown
    ShuttingDown --> [*]: flush + close (no-op provider は flush 対象なし)

    note right of Exporting
      metrics 経路は追加で Go runtime metrics を開始。
      logs 経路は otelzap core を返す。無効時は nil core (zap → stdout のみ)。
    end note
    note right of Registered
      isActiveExporter(v) = v != "" && !EqualFold(v, "none")
      各シグナルは独立にゲートされる。
    end note
```

### 2.2 exporter 選択（protocol スイッチ・endpoint 共用）

3 シグナルは `ENDPOINT_OTLP` と `OBS_OTLP_PROTOCOL` を共用。トランスポートは OTLP のみ。

```mermaid
stateDiagram-v2
    [*] --> Settings: new<Signal>Exporter(obsCfg, epCfg)
    Settings --> Invalid: exporter が otlp でない / 未知のプロトコル / 使えない endpoint
    Settings --> Protocol: 正しい
    Protocol --> GRPC: OBS_OTLP_PROTOCOL = grpc
    Protocol --> HTTP: http/protobuf (default) or ""
    Invalid --> [*]: 起動エラー
    GRPC --> [*]: otlp<signal>grpc.New(endpoint)
    HTTP --> [*]: otlp<signal>http.New(endpoint + /v1/<signal>)

    note right of HTTP
      endpoint は土台の URL。付いているパスの後ろへ
      シグナル別パス (/v1/traces, /v1/metrics, /v1/logs) を足す。
    end note
```

- **サンプリング**はコードで `ParentBased(AlwaysSample)` に固定する。`OTEL_TRACES_SAMPLER` を含め、どの環境変数でも変わらない。
- **伝播（propagation）**は W3C `TraceContext` + `Baggage` の複合で、`otel.SetTextMapPropagator` によりグローバル登録される — サービス跨ぎのトレース継続（HTTP in/out、worker の `traceparent`）に必須。

---

## 3. 実装箇所（アーキテクチャ上どこに在り、どう作用するか）

### 3.1 パッケージ配置と依存方向

```mermaid
flowchart TD
    subgraph cfgL["internal/config"]
        OBSCFG["ObservabilityConfig<br/>OBS_* (exporter トグル / protocol / masking)<br/>EndpointConfig<br/>ENDPOINT_OTLP"]
    end
    subgraph obsL["internal/observability = substrate"]
        PROV["provider/provider.go: NewResource / NewTracerProvider / NewMeterProvider"]
        LOGP["provider/log_provider.go: NewLoggerProvider / NewLogCore (otelzap)"]
        TF["tracer_factory.go / layer_tracer.go: TracerFactory → LayerTracer"]
        HELP["helper.go: SpanIDFromContext / NewTraceExtractor"]
        PGX["pgx_tracer.go: NewPgxTracer (otelpgx)"]
        HC["httpclient/: outbound transport + SSRF guard"]
        MET["metrics/: outbox / worker / idempotency / httpclient meter instruments"]
        PROM["metrics/buildinfo + metrics/queue (Prometheus collectors)"]
        SD["provider/shutdown.go: ProviderShutdowner"]
    end
    subgraph diL["internal/di"]
        DIM["module/observability.go: ObservabilityModule"]
        HOOK["server/hook: RegisterObservabilityShutdownHooks"]
    end
    subgraph appL["アプリケーション各層（消費側）"]
        CTRL["controller: handler / outbox relay / worker engine"]
        UC["usecase"]
        INFRA["infrastructure: rdb (pgx) / 外部 HTTP client"]
    end
    subgraph logL["internal/logging = 基盤"]
        LOGGING["Logger (ctx-native) / TraceExtractor interface / LogCore"]
    end
    subgraph exitL["出口"]
        OTLP["OTLP → Collector/Agent (traces/metrics/logs)"]
        SCRAPE["/metrics (promhttp default registry)"]
    end

    OBSCFG --> PROV
    OBSCFG --> LOGP
    DIM --> PROV
    DIM --> LOGP
    DIM --> TF
    DIM --> PGX
    DIM --> HC
    DIM --> PROM
    DIM --> HOOK
    DIM --> HELP
    SD --> HOOK
    LOGP --> LOGGING
    HELP --> LOGGING
    CTRL --> TF
    UC --> TF
    INFRA --> PGX
    INFRA --> HC
    CTRL --> MET
    PROV --> OTLP
    LOGP --> OTLP
    PGX --> OTLP
    MET --> OTLP
    PROM --> SCRAPE

    classDef done fill:#e6ffed,stroke:#2da44e;
    class OBSCFG,PROV,LOGP,TF,HELP,PGX,HC,MET,PROM,SD,DIM,HOOK,CTRL,UC,INFRA,LOGGING,OTLP,SCRAPE done;
```

> アプリケーション各層からの依存は常に `observability` へ**内向き**に入る。`observability` 自身は `config` / `system` / `pkg`、`internal/logging`（実装する `TraceExtractor` interface と`observability/provider` が返す `LogCore` 型）、および OTel SDK に依存する。逆方向は成り立たない — `logging` は `observability` を import しないため、trace ゲートは pull ではなく `TraceExtractor` として注入される。`observability` は `di/lifecycle` を import しない（shutdown は `ProviderShutdowner` で反転）。

### 3.2 metrics の 2 つの出口（これは意図的）

| 経路 | Instruments | プロセスから出る方法 |
| --- | --- | --- |
| **OTLP push**（OTel meter） | `outbox` / `worker` / `idempotency` / `httpclient` / `realtime` + Go runtime + `otelpgx` DB metrics | `MeterProvider` の `PeriodicReader` → Collector。`MetricsEnabled()` のときのみ |
| **Prometheus scrape** | `app_build_info`（buildinfo）, `worker_queue_*`（queue） | default registry に登録し `promhttp` で `/metrics` に公開。`OBS_*` から独立 |

scrape 経路は本質的に *pull* な値（ビルド識別情報は結線時に一度解決、broker queue depth は scrape 毎に polling）のために存在し、OTLP exporter の有効化を必要としません。

---

## 4. 提供機能（observability が提供するもの）

substrate は以下の即利用可能な計装を同梱します。integrator は多くの場合これらを **消費**するだけで、新規追加は 5 節です。

| 機能 | 面 | 備考 |
| --- | --- | --- |
| **レイヤー別トレーシング** | `TracerFactory.Controller()/Usecase()/Infra()` → `LayerTracer.Start`。生成された strict handler の span は、`LayerTracer.StartNamed` を呼ぶ `StrictMiddleware` が開始 | span 名 `layer.package.function`。span だけで、ログ行は出さない |
| **アドホック span helper** | `RunWithSpan`（`layer_tracer.go`） | 渡した `LayerTracer` の上で、任意の関数を span の中で実行。レイヤー名・パッケージ名・関数名を引数で渡すので、同一関数内の複数の span を区別できる |
| **起点 trace への span link** | `LayerTracer.StartWithLink` | 親は呼び出し側の span のままで、carrier は link になる。起因となった trace とは別の時刻・別の場所で起きる処理のための形 |
| **HTTP root span** | `echootel` middleware | リクエスト毎の root span（controller 層 span はこれとほぼ重複 — README 設計ポリシー 5 参照） |
| **DB トレーシング + metrics** | `NewPgxTracer`（`otelpgx`） | 接続情報は属性から抑止 |
| **外向き HTTP RED metrics** | `httpclient.NewHTTPClientTransport` + `metrics.HTTPClientMetrics` | requests / errors / latency + retries / in-flight / breaker 状態 gauge |
| **サブシステム metrics** | `OutboxMetrics` / `WorkerMetrics` / `IdempotencyMetrics` / `RealtimeMetrics` | lag & dead / engine RED + DLQ / 冪等性の結果 & GC / SSE の接続・replay・配送の lifecycle。低カーディナリティラベルのみ |
| **ランタイム metrics** | `runtime.Start` | Go GC / mem / goroutine。`MetricsEnabled()` のときのみ |
| **ビルド情報 gauge** | `metrics/buildinfo` → `app_build_info` | `/version` と同一 source of truth |
| **queue depth gauge** | `metrics/queue` → `worker_queue_depth` | broker adapter から scrape 毎に pull（SQS では approximate） |
| **OTLP ログ送出** | `NewLoggerProvider` + `NewLogCore`（otelzap） | `zap` → OTLP へ橋渡し。無効時は nil core・stdout のみ |
| **コンテキスト伝播** | `NewTextMapPropagator`（W3C TraceContext + Baggage） | サービス / worker 跨ぎのトレース継続 |
| **テストダブル** | `NewNoopTracerFactory`, `NewMock*LayerTracer`, `NewStubSpanContext` | 決定的・実 exporter 無し |

---

## 5. integrator が書く箇所（追加するもの）

substrate はパイプラインと共有 instrument を提供します。新機能を観測するには以下を足します。

```mermaid
flowchart LR
    S["① 処理を span 化<br/>LayerTracer.Start / RunWithSpan"]:::need
    M["② metric（任意）<br/>meter を所有し fx.Provide"]:::need
    P["③ Prometheus collector（任意）<br/>実装 + Register"]:::need
    E["④ 環境ごとに送出を有効化<br/>OBS_*_EXPORTER=otlp + endpoint"]:::need
    K["⑤ 秘匿値を載せない<br/>mask / label allowlist"]:::need
    S --> M --> P --> E --> K
    classDef need fill:#fff8c5,stroke:#bf8700;
```

| # | 必要な実装 | 推奨箇所 | 参考 |
| --- | --- | --- | --- |
| ① | 新規処理を span で包む | 生成された strict handler は `BindHandler` で観測の `StrictMiddleware` を登録。計装するほかの controller と usecase・repository はメソッドの中 | 既存の `BindHandler` と `LayerTracer.Start` 呼び出し / 任意コードは `RunWithSpan` |
| ② | 新規 metric | `WorkerMetrics` 等の meter 所有 struct を、記録するプロセスの DI module で `fx.Provide` し、所有サブシステムから記録 | `metrics/outbox_metrics.go` / `metrics/worker_metrics.go` |
| ③ | 新規 pull metric | `prometheus.Collector` + `Register` invoke | `metrics/buildinfo` / `metrics/queue` |
| ④ | 環境で送出を有効化 | `OBS_TRACES/METRICS/LOGS_EXPORTER=otlp` + `ENDPOINT_OTLP`（+ `OBS_OTLP_PROTOCOL`） | `env/.env.*` / `env/README.md` |
| ⑤ | span & label に秘匿値/PII を載せない | ユーザー入力に触れる計装全箇所 | `OBS_MASKED_DB_QUERY_ARGS` / `IdempotencyMetrics` の label allowlist / `otelpgx` の接続情報抑止、計装または正規化を通る DB エラーの文を組み直す `pgerror.SafeError` |

> 送出の有効化は **config/IaC** の操作でありコード変更ではない。同一バイナリが、`OBS_*_EXPORTER` が空の環境では no-op、`otlp` の環境では OTLP を push する。

---

## 6. 用語

| 用語 | 意味 |
| --- | --- |
| **signal** | テレメトリ 3 種（traces / metrics / logs）のいずれか。各々が固有の provider と `OBS_*_EXPORTER` トグルを持つ。 |
| **OTLP** | OpenTelemetry Protocol。ここでの唯一の送出トランスポート（`http/protobuf` 既定、または `grpc`）。 |
| **exporter / `isActiveExporter`** | シグナル別トグル。`OBS_*_EXPORTER` 値が空でも `none` でもないとき有効（大文字小文字は区別しない）。有効な値が `otlp` でなければ起動エラー。 |
| **no-op フォールバック** | シグナル無効時に使う resource のみの provider。exporter 無し・batch processor / periodic reader 無し・goroutine 無し。 |
| **resource** | `NewResource` がアプリ設定 + `system.BuildInfo` から構築する共有 OTel 識別情報（`service.name` / `deployment.environment` / `service.version` / `service.revision` / `service.build_date`）。 |
| **`TracerFactory` / `LayerTracer`** | レイヤー別 tracer を生む factory と、`layer.package.function` 名の span を生む layer tracer。ログ行は書かない。 |
| **`RunWithSpan`** | 任意関数を span の中で実行する layer 非依存の helper。ログは出さない。 |
| **propagator** | サービス / worker 境界を越えてトレースコンテキストを運ぶ W3C `TraceContext` + `Baggage` 複合。 |
| **otelzap core** | `zap` ログを OTLP 送出する `NewLogCore` の bridge。`LogsEnabled()` が偽なら `nil`。 |
| **`ProviderShutdowner`** | `observability` が `di/lifecycle` に依存せず DI hook が `Shutdown` を登録できるようにする otel 非依存の後始末ハンドル。 |
| **meter instrument** | サブシステム struct（`OutboxMetrics` 等）が所有し OTLP 送出する OTel counter / histogram / gauge。 |
| **RED** | Requests / Errors / Duration。HTTP client と worker engine で用いる metric 形状。 |
| **info gauge** | 値が常に `1` で識別情報をラベルに持つ Prometheus gauge（`app_build_info`）。 |
| **`PeriodicReader` / `BatchProcessor`** | metric / span のバックグラウンド exporter。シグナル有効時のみ構築。 |
| **runtime metrics** | `runtime.Start` で開始する Go GC / メモリ / goroutine metric。`MetricsEnabled()` のときのみ。 |
| **`otelpgx`** | 明示 provider を注入し接続情報を抑止した pgx 計装（DB span + metric）。 |
| **`/metrics`** | Prometheus collector を公開する `promhttp` scrape エンドポイント（default registry）。OTLP トグルから独立。 |
