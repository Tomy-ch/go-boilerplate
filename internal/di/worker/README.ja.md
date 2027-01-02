# worker DI モジュール

`internal/di/worker` は、worker 実行に関わる **DI（依存性注入）コンポーネント**を提供するパッケージです。

## 役割

このディレクトリはアプリケーションの worker フレームワークと `fx` の DI 結合点です。`group:"workers"` タグで登録されたすべての `worker.Worker` プロバイダを集約し、`WorkerConfig` から engine の設定を組み立て、`workerengine.Engine` に組み立て、選択された worker（とその health listener）をアプリケーションの起動／停止にまたがって実行する lifecycle hook を配線します。上位コード（`internal/controller/worker`、`cmd/`、個別 worker 実装）はここでの抽象に依存し、fx 固有のグルーコードはすべて本パッケージに閉じ込めることで、それ以外のコードを framework-agnostic に保ちます。長時間稼働するコンシューマ（worker）プロセス向けに、`internal/di/job/` と対をなします。

## 構成

`runner.go` が Engine を提供し、`hook/` が起動時にそれとヘルスリスナを開始する。job プロファイルが
両者を分けているのと同じ理由による。

## アーキテクチャ

```mermaid
flowchart TB
    FxGroup["fx group:'workers'"]
    EngineIn["EngineIn (fx.In)"]
    ProvideEngine["ProvideEngine"]
    Engine["workerengine.Engine"]
    Config["WorkerConfig / TracerFactory / WorkerMetrics / Logger"]
    Hook["RegisterWorkerHooks"]
    State["worker.State"]
    Start["OnStart: health listener + engine.Run()"]
    Stop["OnStop: cancel + drain"]

    FxGroup --> EngineIn
    Config --> EngineIn
    EngineIn --> ProvideEngine --> Engine
    State --> Hook
    Engine --> Hook
    Hook --> Start --> Stop
```

## DI 登録例

```go
fx.Supply(fx.Annotate(grace, fx.As(new(hook.StopGrace))))   // コマンドと共有する停止の猶予
fx.Provide(
    otelmetrics.NewWorkerMetrics,
    worker.ProvideEngine,
    workercontroller.NewState,
    provideQueueStatsCollector,           // queue depth / DLQ メトリクス収集器
)
fx.Invoke(worker.ValidateShutdownGrace)   // 起動時ガード: 0 < DrainTimeout < 停止猶予
fx.Invoke(hook.RegisterWorkerHooks)
fx.Invoke(queuemetrics.RegisterStatsCollector)
```

`internal/di/module/worker.go` の `WorkerModule(grace)` は、各 worker の登録の関数も呼ぶ。その関数は、worker を `provideWorkers(...)`（`group:"workers"` グループ）で登録し、任意で queue stats 対象を `provideQueueStatsTargets(...)`（`group:"worker.queue_stats_targets"` グループ）で登録する。

## worker 実行フロー

1. CLI が `state.Set(name, done)` で worker 情報をセット
2. アプリケーション起動
3. Start フックが health listener を起動し、`state.Snapshot()` を参照
4. `done` が存在すれば、worker を detached goroutine で `engine.Run()` 実行
5. 停止時に engine の context をキャンセルし、`stopCtx` の範囲で drain を待機

## 注意点

- `state.Set` はアプリケーション起動前に行う必要がある
- フックのライフサイクル詳細（`done == nil` でのスキップ・detached 実行・drain と再配送）は [`hook/README.ja.md`](hook/README.ja.md) を参照
- `ValidateShutdownGrace` は `WORKER_DRAIN_TIMEOUT` が 0 以下、または `APP_SHUTDOWN_TIMEOUT` 以上のときアプリ起動を失敗させる（drain は停止猶予が尽きる前に完了する必要がある）
- queue stats 収集器は queue depth / DLQ メトリクスを出力する。対象が 1 つも登録されていなければ何も出力しない
- worker を追加するときは、`internal/di/module/` に専用のファイルを作り、登録の関数を 1 つ書く。中身は、キューの接続、`provideWorkers(...)`、adapter が滞留量を返せるときの `provideQueueStatsTargets(...)` をまとめた `fx.Options`。次に、`WorkerModule` からそれを 1 行で呼ぶ。worker は `usecase/boundary/worker.Worker` を実装する必要がある
