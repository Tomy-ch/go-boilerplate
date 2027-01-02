# outbox relay hook

`internal/di/outboxrelay/hook` は、outbox relay engine の poll ループをアプリケーションの起動／停止にまたがって駆動するための **ライフサイクルフック**を登録するパッケージです。relay 専用プロセス（`cmd outbox-relay`）でのみ使用します。

## 役割

`RegisterRelayHooks` が `lifecycle.Registrar` に Start フックと Stop フックを登録し、以下の処理を行います。

```mermaid
flowchart TB
    Start["OnStart フック"]
    Requested{"StopGrace.StopRequested()?"}
    GiveUp["理由を返す。engine は起動しない"]
    Run["goroutine で engine.Run()"]
    Stop["OnStop フック"]
    Cancel["cancel()"]
    Wait["engineDone / stopCtx 待ち"]

    Start --> Requested
    Requested -- yes --> GiveUp
    Requested -- no --> Run
    Stop --> Cancel --> Wait
```

1. Start 時: 停止を求められていれば、engine を起動せずにその理由を返し、Fx が巻き戻す。そうでなければ、poll ループ（`engine.Run(engineCtx)`）を detached goroutine で起動し、即座に返す（Start はブロックしない）
2. Stop 時: `engineCtx` をキャンセルし、`stopCtx` の範囲でループの終了を待つ

## 使用フロー

1. relay 専用プロセス（`cmd outbox-relay`）が `OutboxRelayModule` で起動する
2. Start フックが poll ループを detached goroutine で起動する
3. 停止時に Stop フックが engine の context をキャンセルし、`stopCtx` の範囲でループ終了を待つ

## 注意点

- Start/Stop 配線（detached goroutine・停止時キャンセル・grace 内 drain）は `lifecycle.SupervisedRunner` に委譲する
- `StopGrace` は、プロセス全体の停止の猶予のうち、このフックが使う部分で、`internal/cli/stopgrace` が実装する。確かめるのは 1 回だけなので、その後に求められた停止は、稼働中の relay の停止として扱う
- `engine.Run` の戻り値は意図的に無視される（リトライ／バックオフはループ自身が管理する）
- このフックは `internal/di/module/outboxrelay.go` の `OutboxRelayModule` から配線される
