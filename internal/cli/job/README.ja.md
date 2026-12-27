# job

登録済みのジョブを名前を指定して CLI から実行します。ジョブは同期的に実行され、完了、`--timeout`、SIGINT / SIGTERM のいずれかまで待機します。

## コマンド

```text
job <job-name> [args...] [flags]
```

## フラグ

|フラグ|デフォルト|説明|
|---|---|---|
|`--timeout`|*(なし / 無制限)*|最大実行時間（例: `30s`, `5m`）|

## 使い方

```bash
# タイムアウト付きでジョブを実行
./server job user-count --timeout 30s

# タイムアウトなしでジョブを実行
./server job cleanup-expired
```

## 注意点

- ジョブ名は DI レイヤー（`di.RunJob()`）に登録されているジョブに対応している必要があります。
- `--timeout` を超えたとき、または `--timeout` の有無によらず SIGINT / SIGTERM を受けたとき、ジョブはキャンセルされます。どちらも終了コードは 1 です。DI グラフの組み立て中や起動中にシグナルが来ると、クリーンアップが走らないことがあります。
- クリーンアップ処理（`stop`）は、成功・失敗・タイムアウト・中断に関わらず常に呼び出されます。停止猶予（`APP_SHUTDOWN_TIMEOUT`、停止タイムアウトの単一軸。`fx.StopTimeout` にも設定）で上限が設けられ、その失敗（OTel flush / DB pool close 等）はジョブ結果と **Join**（`xerrors.Join`）され呼出側へ伝播するため、ジョブ自体が成功でも後始末が失敗すれば非ゼロ exit code になります。
- Cobra は共通の `--timeout` を処理し、`job outbox-gc --batch-size=100` のような固有引数を各ジョブへ渡します。各ジョブが固有引数を検証します。`--` の後は共通フラグもそのままジョブへ渡ります。
