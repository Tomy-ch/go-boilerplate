# worker hook

`internal/di/worker/hook` は、CLI で選択された worker engine（とその health listener）をアプリケーションの起動／停止にまたがって実行するための **ライフサイクルフック**を登録するパッケージです。

## 役割

`RegisterWorkerHooks` が `lifecycle.Registrar` に Start フックと Stop フックを登録し、以下の処理を行います。

```mermaid
flowchart TB
    Start["OnStart フック"]
    Health["startHealth()"]
    Bound{"アドレスを確保できた?"}
    Fail["StopGrace.Fail(err) → OnStart が失敗 → engine 起動せず"]
    Requested{"StopGrace.StopRequested()?"}
    GiveUp["stopHealth() → OnStart が理由を返す → engine 起動せず"]
    Snapshot["state.Snapshot()"]
    Check{"done == nil?"}
    NoWorker["ログ出力 → engine 起動せず"]
    RunWorker["goroutine で engine.Run()"]
    Done["done <- err"]
    Stop["OnStop フック"]
    Cancel["cancel() → drain 待ち"]
    StopHealth["stopHealth()"]

    Start --> Health --> Bound
    Bound -- no --> Fail
    Bound -- yes --> Requested
    Requested -- yes --> GiveUp
    Requested -- no --> Snapshot --> Check
    Check -- yes --> NoWorker
    Check -- no --> RunWorker --> Done
    Stop --> Cancel --> StopHealth
```

1. Start 時: health listener を起動する。アドレスを確保できなければ、フックは `StopGrace.Fail` にエラーを知らせてからそれを返し、engine を起動しない。すでに停止を求められていれば、フックは待ち受けを閉じ、engine を起動せずにその理由を返す。どちらでもなければ `state.Snapshot()` で worker 名と done チャネルを取得する
2. `done == nil` の場合: 「実行する worker なし」をログに出し、engine を起動せず戻る
3. それ以外: detached goroutine で `engine.Run(engineCtx, name)` を実行し、結果を `done` へ送る
4. Stop 時: `engineCtx` をキャンセルし、`stopCtx` の範囲で engine の drain を待ってから health listener を停止する

## 使用フロー

CLI 側で起動前に `State` をセットしておきます。

```go
done := make(chan error, 1)
state.Set("user-events", done)
// アプリケーション起動 → Start フックで worker が停止まで実行される
err := <-done
```

## 注意点

- Start/Stop 配線（detached goroutine・停止時キャンセル・grace 内 drain）は `lifecycle.SupervisedRunner` に委譲し、health listener をその `OnStartAux` / `OnStopAux` として渡す
- `StopGrace` は、プロセス全体の停止の猶予のうち、このフックが使う部分。`internal/cli/stopgrace` が実装する。確かめるのは 1 回だけなので、その後に求められた停止は、稼働中の worker の停止として扱う
- `StopGrace.Fail` に知らせるのはこのフックだけ。worker のグラフに失敗し得る `OnStart` フックを足すときは、そのフックも知らせる必要がある。知らせないと、シグナルが来るまで巻き戻しに期限が無い
- `state.Set(name, done)` をアプリケーション起動前に行う必要がある
- drain 期限を超えた未完了処理は Ack されず再配送される
