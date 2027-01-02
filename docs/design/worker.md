# Worker Subsystem Design Reference

This document consolidates the worker scaffold's **role theory, state transitions, implementation locations, what an integrator must implement, invariants, and glossary** into a single reference, derived from a close reading of the implementation. For the overview see the README; for the adoption rationale see the worker ADRs ([ADR-0053 (broker-agnostic-worker-scaffold)](../adr/0053-broker-agnostic-worker-scaffold.md) onward).

---

## 1. Role theory (what, and what for)

A worker is a **"message-in driving adapter," a peer of the HTTP handler**. It is not a new architectural layer but **another entry point into the Usecase layer**, this time via a queue. If HTTP is "the mouth that takes a synchronous request," the worker is "the mouth that takes a message from a pull-ack queue."

Responsibility split (who owns what):

| Component | Layer | Responsibility | Does NOT hold |
| --- | --- | --- | --- |
| **engine** (`Engine`) | controller | transport orchestration: poll / concurrency & ordering / Ack-Nack discipline / circuit / drain / O11Y | business logic, broker-specifics |
| **seam** (`Consumer`/`Handler`/`FailureHandler`/`Worker`/`State`) | usecase/boundary | the contract between the engine and the outside (broker adapters & business) | implementations |
| **Handler** (business) | implemented by the integrator (calls usecases) | per-message business processing (**idempotent**) | ack/nack/redelivery control (engine's job) |
| **Consumer / FailureHandler** (broker adapter) | infrastructure | broker-specific API ↔ broker-agnostic `Message` conversion | business logic, concurrency control |
| **DI / cli / cmd** | di / cli / cmd(main) | composition / subcommand / lifecycle / health listener | business logic |
| **WorkerConfig** | config | engine-core settings (broker-agnostic) | broker-specific settings (adapter side) |

Design principle (invariant): **the engine depends only on the seam and never imports broker implementations** (mechanically enforced by depguard). This lets the engine be **completed against the fake** and have every invariant tested without a real broker.

`<binary> worker <name>` accepts exactly one worker name. Extra arguments are rejected before startup and workers are configured through environment variables.

---

## 2. State transitions

### 2.1 engine lifecycle (`Engine.Run` / `run.loop` / `run.drain`)

```mermaid
stateDiagram-v2
    [*] --> Idle: New(workers, settings, ...)
    Idle --> Running: Run(ctx, name)  // active=true, markProgress
    Running --> Running: poll → dispatch → process (resident)
    Running --> Draining: ctx done (SIGTERM/OnStop) or Fatal
    Draining --> Stopped: in-flight done or DrainTimeout elapsed
    Stopped --> [*]: Run returns its result (nil / Fatal / unknown)

    note right of Running
      poll loop updates markProgress (basis for readiness)
      an unknown name returns ErrUnknownWorker immediately → Stopped
    end note
    note right of Draining
      intake has stopped; running handlers keep their context until DrainTimeout
      messages not started yet are Nacked with zero delay, after the poll loop and any earlier message with the same key
      at DrainTimeout handlers are cancelled and no new Ack / Nack / Fail is started; unsettled messages may be redelivered
    end note
```

### 2.2 circuit breaker (`circuit.go`)

This is how intake pauses on continued failure ([B4](#5-worker-invariants)).

```mermaid
stateDiagram-v2
    [*] --> Closed
    Closed --> Closed: onSuccess (failures=0) / onFailure or onPollFailure (failures++ and < threshold)
    Closed --> Open: onFailure or onPollFailure with failures ≥ FailureThreshold (trip)
    Open --> HalfOpen: after cooldown the poll loop calls toHalfOpen<br/>cooldown = backoff(openCount)
    HalfOpen --> Closed: onSuccess from every probe received (failures=0, openCount=0)
    HalfOpen --> Open: onFailure from a probe, or onPollFailure (trip, cooldown grows exponentially)

    note right of Open
      Receive is not called during this time (intake stopped).
      Process stays alive and self-heals.
    end note
    note right of Closed
      If FailureThreshold ≤ 0 it never trips (circuit disabled).
      Default is 10 (enabled).
    end note
```

- **Signals**: `onFailure` = handler Retryable failure + FailureHandler failure / `onPollFailure` = `Receive` error / `onSuccess` = handler success + Permanent routed or deferred to broker redrive. A failed Ack does not change the signal.
- **Half-open is decided by its own probes only.** The probe batch is fixed before `Receive`, and only the messages that call returned belong to it. The circuit closes when every one of them has signalled `onSuccess`, and reopens on the first `onFailure`, or on `onPollFailure`, without waiting for the rest. There is no deadline for a probe that does not finish. An empty batch is retried. While Half-open or Open, the result of any other message is ignored. After the circuit closes, a message received outside a probe batch counts when it finishes, even if it was received before the circuit opened; a late result from a finished batch never counts.
- AIMD is not used. cooldown is the exponential backoff from `pkg/backoff` (default 1s → 30s cap).
- **Wait after a `Receive` error** (`run.waitReceiveBackoff`): the poll loop waits before the next `Receive`, whether or not the circuit is enabled — 100ms, doubling to a 1s cap, without jitter.
  - It resets when `Receive` returns without an error, including an empty result. The count is independent of the circuit's `failures`.
  - When the error opens the circuit, this wait is skipped and only the cooldown applies.
  - ctx done (stop or Fatal) ends the wait immediately. Progress is marked on every iteration, so the wait alone does not turn readiness stale unless `ProgressStaleAfter` is about 1s or less.

### 2.3 message processing (`run.process` / `run.handleResult`)

This covers when `Ack` is allowed ([A1](#5-worker-invariants)), delayed redelivery ([A2](#5-worker-invariants)), permanent and fatal failures ([A5](#5-worker-invariants)), and panic recovery ([A6](#5-worker-invariants)).

```mermaid
stateDiagram-v2
    [*] --> Received: obtained via Receive (in-flight token acquired)
    Received --> Returned: engine stopping before Handle starts → Nack (eligible for redelivery at once)
    Received --> AwaitRedelivery: DrainTimeout elapsed first, or the Nack failed
    Received --> Handling: acquire concurrency semaphore → Handle
    Handling --> Acked: success(nil) → Ack / circuit.onSuccess
    Handling --> Nacked: Retryable / recovered panic in Handle → NackWithBackoff / circuit.onFailure
    Handling --> DeadLettered: Permanent with successful FailureHandler → Ack / circuit.onSuccess
    Handling --> AwaitRedelivery: Permanent without FailureHandler / circuit.onSuccess
    Handling --> AwaitRedelivery: FailureHandler failure or recovered panic / circuit.onFailure
    Handling --> AwaitRedelivery: DrainTimeout elapsed before settling (also between a successful Fail and its Ack)
    Handling --> EngineStop: Fatal → triggerFatal (engine stops, this message not Acked)
    Acked --> [*]
    Nacked --> [*]
    DeadLettered --> [*]
    AwaitRedelivery --> [*]
    Returned --> [*]
    EngineStop --> [*]

    note right of Received
      The Extend heartbeat runs from receipt until just before Ack / Nack, including the wait
      for concurrency or for an earlier message with the same key, the FailureHandler call, and draining.
      A message that is neither acked nor nacked stops extending when its processing ends.
      The Ack / Nack call itself is not covered. Each Extend asks for twice the interval from that moment,
      which can be shorter than what was left; the adapter may round it.
      A broker may cap the total time from receipt; requests that would exceed the cap can fail before then.
    end note
    note right of Handling
      classify(err): Fatal > Permanent > Retryable;
      unclassified defaults to Retryable (the "do not drop" side).
    end note
```

---

## 3. Implementation locations (where in the architecture it lives and acts)

### 3.1 Package placement and dependency direction

```mermaid
flowchart TD
    subgraph cmdL["cmd (main)"]
        CMD["cmd/worker.go<br/>newWorkerCommand / SIGTERM"]
    end
    subgraph cliL["internal/cli/worker"]
        CLI["worker.go: RunWorkerWith / resident + drain"]
        HL["health.go: NewHealthServer (/healthz,/readyz)"]
    end
    subgraph diL["internal/di"]
        DIW["worker.go: RunWorker / NewWorkerCore"]
        DIR["worker/runner.go: ProvideEngine (config→Settings)"]
        DIH["worker/hook: RegisterWorkerHooks (engine run + health)"]
        DIM["module/worker.go: WorkerModule (group: workers)"]
        DIC["module/config.go: NewWorkerConfig"]
    end
    subgraph ctrlL["internal/controller/worker  = engine"]
        ENG["runner.go/run.go: Engine, Healthy, poll, drain<br/>process.go: dispatch, handle<br/>extend.go: visibility extension<br/>result.go: Ack / Nack / dead-letter"]
        CIR["circuit.go / classify.go / settings.go / dispatch.go / state.go / errors.go"]
        OBS["telemetry.go: trace continuation, log fields"]
    end
    subgraph seamL["internal/usecase/boundary/worker  = seam"]
        PORT["consumer/handler/failure/worker/state.go + message.go (port + Message)"]
        FAKE["testkit/: test 2nd impl (fake)"]
        MOCK["mock/: generated mocks"]
    end
    subgraph infraL["internal/infrastructure/queue/*  = broker adapter"]
        ADP["Consumer / FailureHandler / adapter Config"]
    end
    subgraph crossL["cross-cutting"]
        APPERR["apperror: ErrRetryable/Permanent/Fatal"]
        BO["pkg/backoff: exponential backoff"]
        CFG["config: WorkerConfig (default tags)"]
        LOG["logging: WorkerNameKey/MessageIDKey/..., PanicKey"]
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
    class CMD,CLI,HL,DIW,DIR,DIH,DIM,DIC,ENG,CIR,OBS,PORT,FAKE,MOCK,ADP,APPERR,BO,CFG,LOG,OTEL done;
```

> Green = implemented here. Dependencies always point inward (`controller→usecase/boundary`, `infrastructure→usecase/boundary`). The `controller` (engine) does not import `infrastructure` (depguard `maintain_a_sound_controller`).

### 3.2 Per-message action sequence (when a real broker is wired)

```mermaid
sequenceDiagram
    participant Q as Broker (e.g. SQS)
    participant C as Consumer (infra adapter)
    participant E as Engine (controller)
    participant H as Handler (business)
    participant F as FailureHandler
    E->>C: Receive(ctx, n)  // poll loop, two-stage gate (circuit/prefetch)
    C->>Q: ReceiveMessage(long-poll)
    Q-->>C: messages
    C-->>E: []Message (ReceiveCount/PartitionKey/traceparent/handle normalized)
    E->>E: count in-flight → start Extend heartbeat → dispatch (empty key = parallel / non-empty = per-key serialized)
    E->>H: Handle(ctx, m)  // span continued
    alt success(nil)
        E->>C: Ack (= DeleteMessage)
    else Retryable / panic in Handle
        E->>C: NackWithBackoff (= visibility d, redeliver)
    else Permanent with FailureHandler
        E->>F: Fail (= DLQ SendMessage)
        opt FailureHandler succeeded
            E->>C: Ack
        end
    else Permanent without FailureHandler
        Note over E,Q: Broker redrive handles the unacknowledged message
    else Fatal
        E->>E: triggerFatal → engine stops
    end
```

While stopping, a message whose Handle has not started takes Nack (= visibility 0) instead. After DrainTimeout no Ack / Nack / Fail / Extend is started, so a message can be both dead-lettered and redelivered.

---

## 4. What an integrator implements (the parts this project does not provide)

This project provides the **engine, seam, fake, a reference broker adapter, and wiring templates**. To run an actual worker in production, the consumer supplies the following (no worker is registered by default).

```mermaid
flowchart LR
    H["① business Handler<br/>Handle(ctx,m) idempotent"]:::need
    C["② Consumer adapter<br/>wire a bundled one / other brokers: new"]:::need
    FW["③ Worker impl<br/>bundle Name/Consumer/Handler/FailureHandler + constructor"]:::need
    R["④ register in WorkerModule<br/>one registration function per worker"]:::need
    W["⑤ DI-provide the broker client/config<br/>(client, adapter Config)"]:::need
    ENVV["⑥ env / IaC<br/>WORKER_*(optional) + broker auth + redrive(max receive count→DLQ)"]:::need
    H --> FW
    C --> FW
    FW --> R --> W --> ENVV
    classDef need fill:#fff8c5,stroke:#bf8700;
```

| # | Required implementation | Location (recommended) | Reference |
| --- | --- | --- | --- |
| ① | business `Handler` (idempotent, calls usecases) | `internal/controller/worker/<name>/` | `worker.Handler` IF |
| ② | `Consumer` (+ `FailureHandler`) adapter | wire a bundled package under `internal/infrastructure/queue/` / new package there otherwise | `worker.Consumer` / `worker.FailureHandler` IF |
| ③ | `Worker` (returns Name/Consumer/Handler/FailureHandler) + `New(...)` | `internal/controller/worker/<name>/` | `worker.Worker` IF |
| ④ | write one function that returns `fx.Options` of ⑤, `provideWorkers(...)` and, when the adapter reports depth, `provideQueueStatsTargets(...)`; call it on one line in `WorkerModule()` | `internal/di/module/<name>.go` and `worker.go` | `internal/di/worker/README.md` |
| ⑤ | `fx.Provide` the broker client and adapter `Config` | `internal/di/module/<name>.go`, in the function of ④ | the adapter package's README |
| ⑥ | env (`WORKER_*` have defaults, override optional) / broker auth / DLQ & redrive (IaC) | `env/` & IaC | `CONSUMER_QUEUE_*` / `WorkerConfig` defaults |

> `CONSUMER_QUEUE_*` names *a* consumer queue, not *the* consumer queue — it is sized for the one worker shipped here. A second worker consuming a different queue gets its own prefix carrying the worker's name (`<WORKER_NAME>_QUEUE_*`); do not overload the existing one. `WORKER_*` stays shared, because engine-core settings are broker-agnostic and per-process.

<!-- sample-api:begin -->
> A worked example of all six ships as part of the removable sample set: `internal/controller/worker/withdrawalarchive` consumes the withdrawal event the outbox emits and archives it to object storage. `make setup-remove-sample-api` removes it and leaves `WorkerModule()` with no worker registered.
<!-- sample-api:end -->

> A wired broker adapter links its SDK into the binary, and `serve` / `worker` / `outbox-relay` share one binary, so linkage cannot be scoped to the role that consumes a queue. Isolation is therefore defined over **coupling**: a concrete broker is named only by its adapter package and the wiring that selects it ([E3](#5-worker-invariants), the isolation of a concrete broker; [ADR-0056 (broker-sdk-isolation-measured-as-coupling)](../adr/0056-broker-sdk-isolation-measured-as-coupling.md)).

---

## 5. Worker invariants

What the engine and its boundaries must keep true. This table is the source for each ID. Code comments and other documents refer to an invariant by its ID.

| ID | What must hold | Where |
| --- | --- | --- |
| **A1** | `Ack` only after `Handle` succeeds. The one other `Ack` follows a permanent failure that was dead-lettered ([A5](#5-worker-invariants)). | [`result.go`](../../internal/controller/worker/result.go) |
| **A2** | A retryable failure is returned for redelivery, and the engine asks the broker for a random delay. The upper bound of the requested delay grows with `ReceiveCount`, up to `NackBackoffMax`. | [`result.go`](../../internal/controller/worker/result.go) |
| **A3** | While a message is held, the engine tries to extend its visibility every `ExtendInterval`. An interval of 0 or less turns this off. When it stops: [2.3](#23-message-processing-runprocess--runhandleresult). | [`extend.go`](../../internal/controller/worker/extend.go) |
| **A5** | A permanent failure is Acked only after the `FailureHandler` succeeds. Without a `FailureHandler` it is not Acked, and is left to the broker's redrive setting. A fatal failure stops the engine without an `Ack`. | [`result.go`](../../internal/controller/worker/result.go), [`process.go`](../../internal/controller/worker/process.go) |
| **A6** | A panic in `Handle` or in the `FailureHandler` is recovered, so it does not take down the engine. A panic in `Handle` is treated as a retryable failure. A panic in the `FailureHandler` is treated as a failed dead-letter: the message is not Acked and is left for redelivery. | [`process.go`](../../internal/controller/worker/process.go), [`result.go`](../../internal/controller/worker/result.go) |
| **A7** | A warning is logged before `Handle` when `ReceiveCount` is `ReceiveCountWarnThreshold` or more. A threshold of 0 or less turns this off. The warning does not dead-letter the message. | [`process.go`](../../internal/controller/worker/process.go) |
| **B1** | At most `Concurrency` calls to `Handle` run at the same time. | [`process.go`](../../internal/controller/worker/process.go) |
| **B2** | At most `MaxInFlight` messages are held between receipt and the end of processing. The poll loop asks for no more than the free slots. | [`run.go`](../../internal/controller/worker/run.go) |
| **B3** | Messages with the same non-empty `PartitionKey` are processed one at a time, in the order received. | [`dispatch.go`](../../internal/controller/worker/dispatch.go) |
| **B4** | Continued failure pauses intake, and probes decide when it resumes. A failure threshold of 0 or less turns this off. See [2.2](#22-circuit-breaker-circuitgo). | [`circuit.go`](../../internal/controller/worker/circuit.go), [`run.go`](../../internal/controller/worker/run.go) |
| **C1** | On stop, once the poll loop has ended, the engine waits until every held message is done or `DrainTimeout` has passed. | [`run.go`](../../internal/controller/worker/run.go) |
| **C2** | Readiness is true only while `Run` is active and less than `ProgressStaleAfter` has passed since `Run` started or the poll loop last made progress, whichever is later. | [`runner.go`](../../internal/controller/worker/runner.go) |
| **D1** | When `Message.Attributes` carries a valid `traceparent`, its trace is continued. | [`telemetry.go`](../../internal/controller/worker/telemetry.go) |
| **D2** | The engine owns its metrics, and none of them depends on a broker. | [`worker_metrics.go`](../../internal/observability/metrics/worker_metrics.go) |
| **D3** | Logs about the outcome of a message carry the worker name, the message ID and the receive count. The error logs of the `Ack` / `Nack` / `Fail` calls themselves do not carry these three. | [`telemetry.go`](../../internal/controller/worker/telemetry.go) |
| **E1** | The engine does not import infrastructure. | [ADR-0056 (broker-sdk-isolation-measured-as-coupling)](../adr/0056-broker-sdk-isolation-measured-as-coupling.md) |
| **E2** | The engine is green on the in-memory fake alone. | [ADR-0056 (broker-sdk-isolation-measured-as-coupling)](../adr/0056-broker-sdk-isolation-measured-as-coupling.md) |
| **E3** | Knowledge of a concrete broker is confined to its adapter package and the wiring that selects it. No core `*.go` and no core document names a broker adapter. | [ADR-0056 (broker-sdk-isolation-measured-as-coupling)](../adr/0056-broker-sdk-isolation-measured-as-coupling.md) |

---

## 6. Glossary

| Term | Meaning |
| --- | --- |
| **seam** | The port set that forms the boundary between the engine and the outside (broker adapters & business Handler). `internal/usecase/boundary/worker`. |
| **port** | The interfaces that make up the seam: `Consumer` / `Handler` / `FailureHandler` / `Worker` / `State`. |
| **Message** | The broker-agnostic message envelope (`ID`/`Body`/`Attributes`/`ReceiveCount`/`PartitionKey`). |
| **PartitionKey** | The normalization key that serializes the same key (empty = parallel). The adapter fills it from a broker value (e.g. SQS MessageGroupId). |
| **ReceiveCount** | Redelivery count. Used to warn about a message that keeps being redelivered ([A7](#5-worker-invariants)). |
| **reserved key (`_receipt_handle`)** | A `_`-prefixed key that isolates broker-specific handle/lease in `Attributes`. The engine passes it through without interpreting it. |
| **`event_type` attribute** | The `Attributes` key under which an adapter surfaces the event kind, so a `Handler` can decide whether a message is its own before decoding the body. Permanent seam vocabulary, not sample-specific: one queue carrying several kinds is a property of the pull-ack model, not of the bundled example, so it survives `make setup-remove-sample-api` like the rest of the seam. |
| **engine** | The driving adapter that runs the selected worker via pull-ack (`controller/worker.Engine`). |
| **poll loop** | The single goroutine that drives `Receive`. It has a two-stage gate (circuit and prefetch). |
| **dispatch** | Routes received messages to processing units. Empty key = parallel, non-empty = per-key serialized. |
| **in-flight / prefetch (`MaxInFlight`)** | The cap on received-but-unsettled (pre Ack/Nack) messages. Do not Receive more than can be handled ([B2](#5-worker-invariants), the in-flight cap). |
| **concurrency (`Concurrency`)** | The cap on concurrent `Handle` executions ([B1](#5-worker-invariants)). |
| **circuit breaker** | The 3-state machine (Closed/Open/HalfOpen) that stops intake on continued downstream failure ([B4](#5-worker-invariants)). |
| **cooldown** | How long it stays Open. Grows per trip via the exponential backoff in `pkg/backoff`. |
| **Ack / Nack / Extend** | Confirm-and-delete / return for redelivery / extend lease (visibility). Methods of the Consumer port. |
| **Retryable / Permanent / Fatal** | Error classification sentinels (`apperror`). Nack-redeliver / route to an app or broker dead-letter path / stop the engine. |
| **FailureHandler / DLQ** | The dead-letter seam for permanent failures, implemented by the adapter / the dead-letter queue. |
| **redrive** | The broker-side setting (IaC) that auto-sends to the DLQ past the maximum receive count. The app's general path is the FailureHandler. |
| **drain (`DrainTimeout`)** | On stop, intake ends first. For each message not started yet, a Nack with zero delay is attempted once the poll loop and any earlier message with the same key have ended; running handlers continue up to the deadline and settle normally. At the deadline their context is cancelled and no new settle call is started, so unsettled messages may be redelivered. A call started before the deadline may or may not have reached the broker. A broker that keeps serving the cancelled long-poll for a moment can hand a returned message to it; that message waits for its visibility timeout. |
| **readiness / liveness / health listener** | A plain net/http that serves `/readyz` (`Healthy()` = progress within `ProgressStaleAfter`) and `/healthz`. The address is bound before the engine starts: if it cannot be bound, the worker fails at startup and does not start receiving. |
| **Settings** | The engine-core behavior settings (an engine-local struct). Mapped from `config.WorkerConfig` via DI. |
| **WorkerConfig** | The engine-core settings (broker-agnostic, `WORKER_*` with `default` tags). Broker-specific settings live in the adapter `Config`. |
| **traceparent / continuation** | W3C trace context. `Extract`ed from `Message.Attributes` to continue the span ([D1](#5-worker-invariants), trace continuation). |
