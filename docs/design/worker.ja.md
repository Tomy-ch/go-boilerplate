# Worker サブシステム設計リファレンス

本書は worker scaffold の **役割論・状態遷移・実装箇所・integrator が書く箇所・守りごと・用語** を、実装を精査して 1 枚にまとめた参照資料です。概要は README、採用判断は worker ADR（[ADR-0053](../adr/0053-broker-agnostic-worker-scaffold.ja.md) 以降）を参照。

---

## 1. 役割論（なにが・なんのために）

worker は **HTTP handler と同格の「message-in driving adapter」**。新しいアーキテクチャ層ではなく、**キュー経由で Usecase 層に入るもう 1 つの入口**。HTTP が「同期リクエストを受ける口」なら worker は「pull-ack キューからメッセージを受ける口」。

責務の分担（誰が何を持つか）:

| 構成要素 | 層 | 責務 | 持たないもの |
| --- | --- | --- | --- |
| **engine**（`Engine`） | controller | transport のオーケストレーション：poll / 並列・順序制御 / Ack-Nack 規律 / サーキット / drain / O11Y | 業務ロジック・broker 固有知識 |
| **seam**（`Consumer`/`Handler`/`FailureHandler`/`Worker`/`State`） | usecase/boundary | engine と外界（broker adapter・業務）の契約 | 実装 |
| **Handler**（業務処理） | integrator が実装（usecase を呼ぶ） | メッセージ 1 件の業務処理（**冪等**） | ack/nack/再送制御（engine の責務） |
| **Consumer / FailureHandler**（broker adapter） | infrastructure | broker 固有 API ↔ broker 非依存 `Message` の変換 | 業務ロジック・並行制御 |
| **DI / cli / cmd** | di / cli / cmd(main) | 合成・サブコマンド・lifecycle・health listener | 業務ロジック |
| **WorkerConfig** | config | engine-core の設定（broker 非依存） | broker 固有設定（adapter 側） |

設計原則（不変）: **engine は seam のみに依存し broker 実装を import しない**（depguard で機械担保）。これにより engine は **fake に対して完成**し、実 broker 無しで全不変条件をテストできる。

`<binary> worker <name>` は名前を一つ受け付けます。追加引数は起動前に拒否されます。起動時の設定には環境変数を使います。

---

## 2. 状態遷移図

### 2.1 engine ライフサイクル（`Engine.Run` / `run.loop` / `run.drain`）

```mermaid
stateDiagram-v2
    [*] --> Idle: New(workers, settings, ...)
    Idle --> Running: Run(ctx, name)  // active=true, markProgress
    Running --> Running: poll → dispatch → process（常駐）
    Running --> Draining: ctx 完了(SIGTERM/OnStop) または Fatal
    Draining --> Stopped: in-flight 完了 or DrainTimeout 経過
    Stopped --> [*]: Run が結果を返す（nil / Fatal / unknown）

    note right of Running
      poll loop が markProgress を更新（readiness の基準）
      未登録 name の場合は即 ErrUnknownWorker で Stopped
    end note
    note right of Draining
      受信は止まっている。処理中の Handle の context は DrainTimeout まで有効
      未着手のものは、poll loop と同じ key の先行が終わった後に、遅延なしで Nack する
      DrainTimeout で Handle をキャンセルし、以後は新しい Ack / Nack / Fail を始めない。確定していないものは再配送され得る
    end note
```

### 2.2 サーキットブレーカ（`circuit.go`）

失敗が続いたときに受信を止める仕組み（[B4](#5-worker-の守りごと)）。

```mermaid
stateDiagram-v2
    [*] --> Closed
    Closed --> Closed: onSuccess（failures=0） / onFailure または onPollFailure（failures++ かつ < threshold）
    Closed --> Open: onFailure または onPollFailure で failures ≥ FailureThreshold（trip）
    Open --> HalfOpen: cooldown 経過後に poll loop が toHalfOpen<br/>cooldown = backoff(openCount)
    HalfOpen --> Closed: 届いた試行の全件が onSuccess（failures=0, openCount=0）
    HalfOpen --> Open: 試行の onFailure、または onPollFailure（trip、cooldown 指数増分）

    note right of Open
      この間 Receive を呼ばない（intake 停止）。
      プロセスは生存・自己回復。
    end note
    note right of Closed
      FailureThreshold ≤ 0 なら trip しない（サーキット無効）。
      既定は 10（有効）。
    end note
```

- **信号**: `onFailure` = handler の Retryable 失敗 ＋ FailureHandler の失敗 / `onPollFailure` = `Receive` のエラー / `onSuccess` = handler 成功 ＋ Permanent の退避成功またはブローカーへの委任。Ack に失敗しても信号は変わらない。
- **Half-open の判定は、その試行の結果だけで決まる。** 試行のまとまりは `Receive` の前に決まり、その呼び出しで届いたメッセージだけが属する。全件が `onSuccess` になると Closed に戻り、最初の `onFailure` か `onPollFailure` で、残りを待たずに Open へ戻る。終わらない試行を打ち切る期限は無い。1 件も届かなければ試し直す。Half-open と Open の間は、それ以外のメッセージの結果を使わない。Closed に戻った後は、試行の外で受信したメッセージは、Open になる前に受信したものでも、終わった時に数える。終わった試行の遅れた結果は、いつ届いても数えない。
- AIMD は不採用。cooldown は `pkg/backoff` の指数バックオフ（既定 1s→30s 上限）。
- **`Receive` のエラー後の待機**（`run.waitReceiveBackoff`）: poll loop は、サーキットの有効・無効に関わらず次の `Receive` の前に待つ。100ms から倍々で 1s を上限とし、jitter は付けない。
  - `Receive` がエラー無しで返ると、空の結果でも初回の長さに戻る。回数はサーキットの `failures` とは独立に数える。
  - エラーでサーキットが Open になった回は、この待機を飛ばして cooldown だけを待つ。
  - ctx の終了（停止または Fatal）で待機はすぐに終わる。進捗は毎周記録するため、`ProgressStaleAfter` が 1s 程度以下でない限り、この待機だけで readiness が stale になることはない。

### 2.3 メッセージ処理（`run.process` / `run.handleResult`）

`Ack` してよい条件（[A1](#5-worker-の守りごと)）、遅延をつけた再配送（[A2](#5-worker-の守りごと)）、永久失敗と致命的な失敗（[A5](#5-worker-の守りごと)）、panic の回復（[A6](#5-worker-の守りごと)）を扱う。

```mermaid
stateDiagram-v2
    [*] --> Received: Receive で取得（in-flight トークン取得）
    Received --> Returned: Handle を始める前に engine が停止 → Nack（すぐ再配送の対象になる）
    Received --> AwaitRedelivery: 先に DrainTimeout を過ぎた、または Nack に失敗した
    Received --> Handling: concurrency セマフォ取得 → Handle
    Handling --> Acked: 成功(nil) → Ack / circuit.onSuccess
    Handling --> Nacked: Retryable / Handle の panic recover → NackWithBackoff / circuit.onFailure
    Handling --> DeadLettered: Permanent の退避成功 → Ack / circuit.onSuccess
    Handling --> AwaitRedelivery: Permanent の退避先未設定 / circuit.onSuccess
    Handling --> AwaitRedelivery: FailureHandler 失敗または panic recover / circuit.onFailure
    Handling --> AwaitRedelivery: 確定の前に DrainTimeout を過ぎた（Fail が成功してから Ack するまでの間も含む）
    Handling --> EngineStop: Fatal → triggerFatal（engine 停止、当該は Ack しない）
    Acked --> [*]
    Nacked --> [*]
    DeadLettered --> [*]
    AwaitRedelivery --> [*]
    Returned --> [*]
    EngineStop --> [*]

    note right of Received
      Extend ハートビートは、受信から Ack / Nack の直前まで続く。concurrency の待ち、
      同じ key の先行の待ち、FailureHandler の呼び出し、drain の間も含む。
      Ack も Nack もしないメッセージは、処理が終わると延長を止める。
      Ack / Nack の通信中は延長しない。Extend は毎回、その時点から周期の 2 倍を求めるので、
      残りより短くなることがある。adapter が丸めることもある。
      broker によっては受信からの合計時間に上限があり、超える分の要求は上限の前でも失敗し得る。
    end note
    note right of Handling
      classify(err): Fatal > Permanent > Retryable、
      未分類は Retryable 既定（消さない側）。
    end note
```

---

## 3. 実装箇所（このアーキテクチャ上のどこに・どう作用するか）

### 3.1 パッケージ配置と依存方向

```mermaid
flowchart TD
    subgraph cmdL["cmd (main)"]
        CMD["cmd/worker.go<br/>newWorkerCommand / SIGTERM"]
    end
    subgraph cliL["internal/cli/worker"]
        CLI["worker.go: RunWorkerWith / 常駐・drain"]
        HL["health.go: NewHealthServer (/healthz,/readyz)"]
    end
    subgraph diL["internal/di"]
        DIW["worker.go: RunWorker / NewWorkerCore"]
        DIR["worker/runner.go: ProvideEngine (config→Settings)"]
        DIH["worker/hook: RegisterWorkerHooks (engine実行+health)"]
        DIM["module/worker.go: WorkerModule (group: workers)"]
        DIC["module/config.go: NewWorkerConfig"]
    end
    subgraph ctrlL["internal/controller/worker  ＝ engine"]
        ENG["runner.go/run.go: Engine, Healthy, poll, drain<br/>process.go: dispatch, handle<br/>extend.go: visibility extension<br/>result.go: Ack / Nack / dead-letter"]
        CIR["circuit.go / classify.go / settings.go / dispatch.go / state.go / errors.go"]
        OBS["telemetry.go: trace continuation, log fields"]
    end
    subgraph seamL["internal/usecase/boundary/worker  ＝ seam"]
        PORT["consumer/handler/failure/worker/state.go + message.go (port + Message)"]
        FAKE["testkit/: テスト用 2nd impl (fake)"]
        MOCK["mock/: 生成モック"]
    end
    subgraph infraL["internal/infrastructure/queue/*  ＝ broker adapter"]
        ADP["Consumer / FailureHandler / adapter Config"]
    end
    subgraph crossL["横断"]
        APPERR["apperror: ErrRetryable/Permanent/Fatal"]
        BO["pkg/backoff: 指数バックオフ"]
        CFG["config: WorkerConfig (default タグ)"]
        LOG["logging: WorkerNameKey/MessageIDKey/...,PanicKey"]
        OTEL["observability: TracerFactory / otel.Meter"]
    end

    CMD --> CLI
    CMD --> DIW
    CLI --> HL
    DIW --> DIM
    DIM --> DIR
    DIM --> DIH
    DIH --> CLI
    DIR --> ENG
    ENG --> PORT
    ENG --> CIR
    ENG --> OBS
    ENG --> APPERR
    CIR --> BO
    ENG -.classify.-> APPERR
    ADP -- implements --> PORT
    FAKE -- implements --> PORT
    DIR --> CFG
    OBS --> OTEL
    ENG --> LOG

    classDef done fill:#e6ffed,stroke:#2da44e;
    classDef need fill:#fff8c5,stroke:#bf8700;
    class CMD,CLI,HL,DIW,DIR,DIH,DIM,DIC,ENG,CIR,OBS,PORT,FAKE,MOCK,ADP,APPERR,BO,CFG,LOG,OTEL done;
```

> 緑＝本プロジェクトの実装済み。依存方向は常に内向き（`controller→usecase/boundary`、`infrastructure→usecase/boundary`）。`controller`(engine) は `infrastructure` を import しない（depguard `maintain_a_sound_controller`）。

### 3.2 メッセージ 1 件の作用シーケンス（実 broker 配線時）

```mermaid
sequenceDiagram
    participant Q as Broker (e.g. SQS)
    participant C as Consumer (infra adapter)
    participant E as Engine (controller)
    participant H as Handler (業務)
    participant F as FailureHandler
    E->>C: Receive(ctx, n)  // poll loop, 二段ゲート(circuit/prefetch)
    C->>Q: ReceiveMessage(long-poll)
    Q-->>C: messages
    C-->>E: []Message (ReceiveCount/PartitionKey/traceparent/handle 正規化)
    E->>E: in-flight 計上 → Extend ハートビート開始 → dispatch（空 key=並列 / 非空=key 直列）
    E->>H: Handle(ctx, m)  // span 継続
    alt 成功(nil)
        E->>C: Ack（=DeleteMessage）
    else Retryable / Handle の panic
        E->>C: NackWithBackoff（=可視性 d, 再配送）
    else Permanent で FailureHandler が設定済み
        E->>F: Fail（=DLQ SendMessage）
        opt FailureHandler 成功
            E->>C: Ack
        end
    else Permanent で FailureHandler が未設定
        Note over E,Q: Ack せずブローカーの redrive に委ねる
    else Fatal
        E->>E: triggerFatal → engine 停止
    end
```

停止中は、Handle を始めていないメッセージには代わりに Nack（=可視性 0）を使う。DrainTimeout の後は Ack / Nack / Fail / Extend を新しく始めないため、1 件のメッセージが退避と再配送の両方になり得る。

---

## 4. integrator が実装する箇所（本プロジェクトが用意しない部分）

本プロジェクトは **engine・seam・fake・参考用の broker adapter・配線雛形** を提供する。実際に 1 つの worker を本番で動かすには、利用側が次を用意する（既定では登録 worker 0 件）。

```mermaid
flowchart LR
    H["① 業務 Handler 実装<br/>Handle(ctx,m) 冪等"]:::need
    C["② Consumer adapter<br/>同梱のものを配線 / 他 broker は新規"]:::need
    FW["③ Worker 実装<br/>Name/Consumer/Handler/FailureHandler を束ねる + コンストラクタ"]:::need
    R["④ WorkerModule に登録<br/>worker ごとに登録の関数を 1 つ"]:::need
    W["⑤ broker クライアント/設定の DI provide<br/>(client, adapter Config)"]:::need
    ENVV["⑥ env / IaC<br/>WORKER_*(任意) + broker 認証 + redrive(受信回数の上限→DLQ)"]:::need
    H --> FW
    C --> FW
    FW --> R --> W --> ENVV
    classDef need fill:#fff8c5,stroke:#bf8700;
```

| # | 必要な実装 | 置き場（推奨） | 参考 |
| --- | --- | --- | --- |
| ① | 業務 `Handler`（冪等、usecase を呼ぶ） | `internal/controller/worker/<name>/` | `worker.Handler` IF |
| ② | `Consumer`(+`FailureHandler`) adapter | `internal/infrastructure/queue/` に同梱の package を配線 / 無ければそこに新規 package | `worker.Consumer` / `worker.FailureHandler` IF |
| ③ | `Worker`（Name/Consumer/Handler/FailureHandler を返す）+ `New(...)` | `internal/controller/worker/<name>/` | `worker.Worker` IF |
| ④ | ⑤、`provideWorkers(...)`、adapter が滞留量を返せるときの `provideQueueStatsTargets(...)` を `fx.Options` で返す関数を 1 つ書き、`WorkerModule()` から 1 行で呼ぶ | `internal/di/module/<name>.go` と `worker.go` | `internal/di/worker/README.ja.md` |
| ⑤ | broker クライアント・adapter `Config` の `fx.Provide` | `internal/di/module/<name>.go`（④ の関数の中） | adapter の package の README |
| ⑥ | env（`WORKER_*` は既定あり・上書き任意）／broker 認証／DLQ・redrive(IaC) | `env/` ・IaC | `CONSUMER_QUEUE_*` / `WorkerConfig` 既定 |

> `CONSUMER_QUEUE_*` が指すのは *the* consumer キューではなく *a* consumer キューであり、同梱する 1 つの worker に合わせた大きさになっている。別のキューを消費する 2 つ目の worker には、worker 名を含む独自の接頭辞（`<WORKER_NAME>_QUEUE_*`）を与えること。既存のものを兼用しない。`WORKER_*` は engine-core 設定でありプロセス単位・broker 非依存なので共有のままでよい。

<!-- sample-api:begin -->
> ①〜⑥ すべての実例が、削除可能なサンプル群の一部として同梱されている。`internal/controller/worker/withdrawalarchive` が outbox の emit する退会イベントを消費し、オブジェクトストレージへ証跡を書き出す。`make setup-remove-sample-api` はそれを削除し、`WorkerModule()` に worker が 1 つも登録されていない状態にする。
<!-- sample-api:end -->

> ブローカー adapter を配線すると、その SDK はバイナリに入る。`serve` / `worker` / `outbox-relay` は同一バイナリのため、リンクをキューを消費する役割へ絞ることはできない。したがって分離は**結合**で定義する。具体的なブローカーを名指すのは、その adapter のパッケージと、それを選ぶ配線だけである（[E3](#5-worker-の守りごと)、具体的なブローカーの分離。[ADR-0056](../adr/0056-broker-sdk-isolation-measured-as-coupling.ja.md)）。

---

## 5. Worker の守りごと

engine とその境界が守ること。各番号の正本はこの表とし、コードのコメントやほかの文書は、番号で参照する。

| 番号 | 守ること | 実体 |
| --- | --- | --- |
| **A1** | `Handle` が成功したときだけ `Ack` する。ほかに `Ack` するのは、永久失敗を退避できたとき（[A5](#5-worker-の守りごと)）だけ。 | [`result.go`](../../internal/controller/worker/result.go) |
| **A2** | やり直せる失敗は、ランダムな遅延をブローカーに求めて再配送へ戻す。求める遅延の上限は `ReceiveCount` とともに、`NackBackoffMax` まで延びる。 | [`result.go`](../../internal/controller/worker/result.go) |
| **A3** | メッセージを保持する間、`ExtendInterval` ごとに可視性の延長を試みる。0 以下で無効。止まる条件は [2.3](#23-メッセージ処理runprocess--runhandleresult) を参照。 | [`extend.go`](../../internal/controller/worker/extend.go) |
| **A5** | 永久失敗は、`FailureHandler` が成功してからだけ `Ack` する。`FailureHandler` が無ければ `Ack` せず、ブローカーの redrive の設定に任せる。致命的な失敗では、`Ack` せずに engine を止める。 | [`result.go`](../../internal/controller/worker/result.go)、[`process.go`](../../internal/controller/worker/process.go) |
| **A6** | `Handle` と `FailureHandler` の panic は回復し、engine を止めない。`Handle` の panic は、やり直せる失敗として扱う。`FailureHandler` の panic は、退避の失敗として扱い、`Ack` せずに再配送へ任せる。 | [`process.go`](../../internal/controller/worker/process.go)、[`result.go`](../../internal/controller/worker/result.go) |
| **A7** | `ReceiveCount` が `ReceiveCountWarnThreshold` 以上なら、`Handle` の前に警告する。0 以下で無効。警告しても、メッセージの退避はしない。 | [`process.go`](../../internal/controller/worker/process.go) |
| **B1** | 同時に動く `Handle` は、`Concurrency` 件まで。 | [`process.go`](../../internal/controller/worker/process.go) |
| **B2** | 受信から処理の終わりまで保持するメッセージは、`MaxInFlight` 件まで。poll loop は、空きより多くを求めない。 | [`run.go`](../../internal/controller/worker/run.go) |
| **B3** | 空でない同じ `PartitionKey` のメッセージは、受け取った順に 1 件ずつ処理する。 | [`dispatch.go`](../../internal/controller/worker/dispatch.go) |
| **B4** | 失敗が続いたら受信を止め、試行の結果で再開を決める。失敗の閾値が 0 以下で無効。[2.2](#22-サーキットブレーカcircuitgo) を参照。 | [`circuit.go`](../../internal/controller/worker/circuit.go)、[`run.go`](../../internal/controller/worker/run.go) |
| **C1** | 停止するとき、poll loop が終わってから、保持しているメッセージがすべて終わるか `DrainTimeout` が過ぎるまで待つ。 | [`run.go`](../../internal/controller/worker/run.go) |
| **C2** | readiness が真になるのは、`Run` の実行中で、`Run` の開始か poll loop の最後の進みの、遅いほうからの時間が `ProgressStaleAfter` 未満のときだけ。 | [`runner.go`](../../internal/controller/worker/runner.go) |
| **D1** | `Message.Attributes` に有効な `traceparent` があれば、その trace を継続する。 | [`telemetry.go`](../../internal/controller/worker/telemetry.go) |
| **D2** | engine が自分のメトリクスを持ち、どれもブローカーに依存しない。 | [`worker_metrics.go`](../../internal/observability/metrics/worker_metrics.go) |
| **D3** | メッセージの処理結果のログには、worker の名前・メッセージ ID・受信回数を付ける。`Ack` / `Nack` / `Fail` の呼び出し自体のエラーログには、この 3 つを付けない。 | [`telemetry.go`](../../internal/controller/worker/telemetry.go) |
| **E1** | engine は infrastructure を import しない。 | [ADR-0056](../adr/0056-broker-sdk-isolation-measured-as-coupling.ja.md) |
| **E2** | engine は、in-memory の fake だけで green になる。 | [ADR-0056](../adr/0056-broker-sdk-isolation-measured-as-coupling.ja.md) |
| **E3** | 具体的なブローカーの知識は、その adapter のパッケージと、それを選ぶ配線だけに閉じ込める。core の `*.go` も core のドキュメントも、ブローカー adapter を名指さない。 | [ADR-0056](../adr/0056-broker-sdk-isolation-measured-as-coupling.ja.md) |

---

## 6. 用語集

| 用語 | 意味 |
| --- | --- |
| **seam** | engine と外界（broker adapter・業務 Handler）の境界となる port 群。`internal/usecase/boundary/worker`。 |
| **port** | seam を構成する interface：`Consumer` / `Handler` / `FailureHandler` / `Worker` / `State`。 |
| **Message** | broker 非依存のメッセージ封筒（`ID`/`Body`/`Attributes`/`ReceiveCount`/`PartitionKey`）。 |
| **PartitionKey** | 同一 key を直列化する正規化キー（空＝並列）。adapter が broker 値（SQS の MessageGroupId 等）を詰める。 |
| **ReceiveCount** | 再配送回数。再配送が続くメッセージの警告（[A7](#5-worker-の守りごと)）に使用。 |
| **予約キー（`_receipt_handle`）** | broker 固有の handle/lease を `Attributes` に隔離する `_` 接頭辞のキー。engine は解釈せず素通し。 |
| **`event_type` 属性** | adapter がイベント種別を載せる `Attributes` のキー。`Handler` が本文を復元する前に、そのメッセージが自分宛かを判断できるようにする。サンプル固有ではなく seam の恒久的な語彙 — 1 つのキューに複数種別が流れるのは pull-ack モデルの性質であって同梱例の都合ではないため、seam の他の要素と同じく `make setup-remove-sample-api` の後も残る。 |
| **engine** | 選択された worker を pull-ack で実行する driving adapter（`controller/worker.Engine`）。 |
| **poll loop** | `Receive` を回す単一 goroutine。circuit と prefetch の二段ゲートを持つ。 |
| **dispatch** | 受信メッセージを処理単位へ振り分ける。空 key＝並列、非空＝per-key 直列。 |
| **in-flight / prefetch（`MaxInFlight`）** | 受信済み・未確定（Ack/Nack 前）の上限。捌ける以上に Receive しない（[B2](#5-worker-の守りごと)、in-flight の上限）。 |
| **concurrency（`Concurrency`）** | 同時に `Handle` を実行する上限（[B1](#5-worker-の守りごと)）。 |
| **circuit breaker** | 下流失敗継続時に intake を止める 3 状態機械（Closed/Open/HalfOpen、[B4](#5-worker-の守りごと)）。 |
| **cooldown** | Open でいる時間。`pkg/backoff` の指数バックオフで trip ごとに伸長。 |
| **Ack / Nack / Extend** | 確定削除 / 再配送へ戻す / lease（可視性）延長。Consumer port のメソッド。 |
| **Retryable / Permanent / Fatal** | エラー分類 sentinel（`apperror`）。Nack 再配送 / アプリまたはブローカーによる退避 / engine 停止。 |
| **FailureHandler / DLQ** | 永久失敗の退避 seam（adapter が実装する） / dead-letter queue。 |
| **redrive** | 受信回数の上限を超えると自動的に DLQ へ送る、broker 側の設定（IaC）。app の一般経路は FailureHandler。 |
| **drain（`DrainTimeout`）** | 停止時は、まず受信を終える。未着手のメッセージは、poll loop と同じ key の先行が終わり次第、遅延なしの Nack を試みる。処理中の Handle は期限まで続け、通常どおり確定する。期限で Handle の context をキャンセルし、新しい確定の呼び出しは始めないため、確定していないものは再配送され得る。期限の前に始めた呼び出しは、broker に届いたかどうかが分からないことがある。キャンセルした long-poll を少しの間続ける broker では、差し戻したメッセージがそこへ渡ることがあり、そのメッセージは可視性が切れるのを待つ。 |
| **readiness / liveness / health listener** | `/readyz`（`Healthy()`＝進捗が `ProgressStaleAfter` 内）/ `/healthz` を出す plain net/http。アドレスは engine の開始より先に確保し、確保できなければ worker は起動に失敗して、受信を始めない。 |
| **Settings** | engine-core の挙動設定（engine-local struct）。`config.WorkerConfig` から DI でマッピング。 |
| **WorkerConfig** | engine-core 設定（broker 非依存、`WORKER_*`・`default` タグ付き）。broker 固有は adapter `Config`。 |
| **traceparent / 継続** | W3C trace context。`Message.Attributes` から `Extract` して span を継続（[D1](#5-worker-の守りごと)、trace の継続）。 |
