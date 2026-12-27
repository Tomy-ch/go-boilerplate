# job hook

`internal/di/job/hook` は、アプリケーション起動時に CLI で指定されたジョブを自動実行するための **ライフサイクルフック**を登録するパッケージです。

## 役割

`RegisterJobHooks` はジョブを `lifecycle.SupervisedRunner`（worker / outbox relay hook も使う共通プリミティブ）に載せ、`lifecycle.Registrar` に Start と Stop の両フックを登録します。Start 時に以下の処理を行います。

```mermaid
flowchart TB
    Start["Start フック"]
    Requested{"StopGrace.StopRequested()?"}
    GiveUp["理由を返す。ジョブは始めない"]
    Snapshot["state.Snapshot()"]
    Check{"done == nil?"}
    NoJob["ログ出力 → Shutdown"]
    RunJob["goroutine で runner.Run()"]
    Done["done <- err → Shutdown"]

    Start --> Requested
    Requested -- yes --> GiveUp
    Requested -- no --> Snapshot --> Check
    Check -- yes --> NoJob
    Check -- no --> RunJob --> Done
```

1. `grace.StopRequested()` を確かめる。停止を求められていれば、ジョブを始めずにその理由を返し、Fx が巻き戻す
2. `state.Snapshot()` でジョブ名・引数・done チャネルを取得する
3. `done == nil` の場合: ログに出して `sd.Shutdown()` を発火する
4. それ以外: goroutine で `runner.Run(jobCtx, name, args)` を実行し、結果を `done` へ送ってから `sd.Shutdown()` を呼ぶ

ジョブ実行 context（`jobCtx`）は `SupervisedRunner` が供給します。`context.Background()` 由来のため起動 context が `OnStart` 後にキャンセルされても巻き込まれず、かつ **`OnStop` でキャンセル**されます。これが `--timeout` とシグナルを機能させます——CLI が timeout 超過や SIGINT / SIGTERM で `app.Stop` を呼ぶと `OnStop` が `jobCtx` をキャンセルして猶予の範囲で待ち、context を見るジョブ（長い DB クエリ等）は中断します。詳細は `lifecycle/README.md`（SupervisedRunner）参照。

## 使用フロー

CLI 側で起動前に `State` をセットしておきます。

```go
done := make(chan error, 1)
state.Set("user-count", []string{"--active-only"}, done)
// アプリケーション起動 → Start フックでジョブが実行される
err := <-done
```

## 注意点

- `state.Set(name, args, done)` をアプリケーション起動前に行う必要がある
- ジョブ実行は別ゴルーチンで非同期に開始される
- `StopGrace` は、プロセス全体の停止の猶予のうち、このフックが使う部分で、`internal/cli/stopgrace` が実装する。確かめるのは 1 回だけなので、その後に求められた停止は、実行中のジョブの停止として扱う
- `done` チャネルはフック側で `close` する（呼び出し側でクローズしないこと）
- `shutdowner.Shutdown()` は Fx に通知するだけで、`app.Stop` は CLI が結果を受け取るか待機を終えたときに呼ぶ
