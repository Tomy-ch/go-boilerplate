# カート GC ジョブガイド（`internal/controller/job/cartgc`）

> このファイルは [README.md](README.md) の日本語訳です。直接編集せず、英語版を更新してから反映してください。

## オニオンアーキテクチャでの役割

- **ワンショットの GC エントリポイント**（Controller 層 / CLI の driving adapter）です。Usecase 層へのもう 1 つの入口であり、新しいアーキテクチャ層ではありません。
- カートの有効期限のうち、**回収の半分**を受け持ちます。リクエスト経路は期限切れのカートを無いものとして扱いますが、行は残します。このジョブがその行を明細ごと削除するため、放置されたカートは溜まりません。
- 外部スケジューラ（k8s CronJob / cron）が、**デーモンではなく cron として**起動します。1 回の `cmd job cart-gc` が掃除して終了します。
- ジョブが持つのは **args の解釈、span の開始と終了、結果のログ出力**だけです。掃除そのものは `cart.Usecase` に委譲し、Repository には直接触れません。
- サンプルのカート API の一部です。このパッケージは `make setup-remove-sample-api` で削除されます。

## 公開 API

- `New(logging logging.Logger, tf observability.TracerFactory, usecase cart.Usecase) job.Job` — DI のコンストラクタです。Controller 層の tracer を `tf.Controller()` で取得します。`internal/di/module/job.go` で `group:"jobs"` に登録されます。
- `job.Job` インターフェース（`internal/usecase/boundary/job`）を実装します。
  - `Name() string` — ジョブのキー `"cart-gc"` を返します。
  - `Execute(ctx context.Context, args []string) error` — args を解釈し、usecase へ委譲し、結果をログへ出力します。

## 依存

| 依存 | 用途 |
| --- | --- |
| `cart.Usecase` | `PurgeExpired(ctx, batchSize) (int, error)` — 期限切れのカートを `batchSize` 件ずつ削除し、合計削除件数を返します |
| `logging.Logger` | 構造化された結果ログ |
| `observability.TracerFactory` | `tf.Controller()` による Controller 層の tracer |

## 実行の流れ（`Execute`）

1. Controller の span を開始し（`tracer.Start`）、終了を `defer` します。
2. args をバッチサイズとして解釈し、`usecase.PurgeExpired(ctx, batchSize)` を呼びます。
3. 成功したら、削除件数を `logging.JobResultKey` で **Info** に出力します。
4. 失敗したら、伝播の前に削除件数を **Warn** に出力します（理由は [job/README.md § GC / batch jobs](../README.md)）。エラーはそのまま返します（Runner / CLI へ伝わり、そこで終了コードが決まります。ジョブは `os.Exit()` を呼びません）。

## Args

受け付けるのは `--batch-size=N` だけです。

| 入力 | 結果 |
| --- | --- |
| （なし） | バッチサイズ `0` → usecase が自身の既定値を使います |
| `--batch-size=N`（正の int32） | `N` 件ずつ掃除します |
| 未知のフラグ | エラー（何も掃除しません） |
| `--batch-size` を 2 回以上指定 | エラー |
| `N <= 0` / 数値でない / 負数 | エラー |

## 補足

- 冪等に設計されています。再実行しても、既に期限切れのカートを削除するだけなので、安全にやり直せます。排他ロックは持ちません。多重起動の制御はスケジューラの責務です（[ADR-0116 (scheduled-job-concurrency-delegated)](../../../../docs/adr/0116-scheduled-job-concurrency-delegated.md)）。
- **更新中のカートは待ち、その更新で有効期限が、実行の基準の時刻以降へ延びたら残します。** そのカートの分だけバッチが満たなくなるため、期限切れのカートを残したまま終わることがあります。残りは次の実行が回収します。
- ロックの待ち時間の上限を超えたバッチと、デッドロックで中断されたバッチは、再試行せずに実行を失敗させます。そのバッチはロールバックされ、カートは次の実行の対象に残ります。
- バッチの応答が届く前に接続が切れるか取り消されると、そのバッチは削除されていても、報告する件数に入らないことがあります。
- 掃除の手順は [docs/spec/usecase/cart.md](../../../../docs/spec/usecase/cart.md)（`PurgeExpired`）に定めています。
