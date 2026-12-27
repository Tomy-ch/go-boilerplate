# worker

名前を指定した pull-ack worker を常駐プロセスとして起動し、終了シグナルを受け取るまで実行します。

## コマンド

```text
worker <worker-name>
```

## フラグ

worker 名を一つ指定します。追加の位置引数や未対応のフラグを指定すると起動前にエラーになります。

## 使い方

```bash
# 名前を指定して worker を起動
./server worker myworker
```

## 注意点

- `job` と異なり、worker は常駐プロセスです。1 回の実行で終了せず、engine の完了チャネルを待ち続けます。
- SIGINT / SIGTERM を受けると engine を drain してグレースフルに停止し、engine の終了結果（drain 中に起きた `Fatal` を含む）を停止猶予が終わるまで待ちます。猶予が終わったと分かった後に結果をもう一度だけ確かめ、届いていればそれに従い、無ければ、待つのをやめて終了コード 1 で終了します。
- engine 側が自走停止する場合（例: `Fatal` や unknown worker）もあり、その際はその結果でプロセスが終了します。
- グレースフルストップは停止猶予（`APP_SHUTDOWN_TIMEOUT`、停止タイムアウトの単一軸）で上限が設けられ、停止開始時点から計測されます。この猶予は、停止処理と engine の終了結果を待つ時間で共有します。停止用 context はキャンセルを切り離しつつ trace/baggage は引き継ぎます。起動時に `0 < WORKER_DRAIN_TIMEOUT < APP_SHUTDOWN_TIMEOUT` を検証します。
- 本パッケージは、metrics/pprof サーバーとは別の専用 mux で health listener（`/healthz` liveness、`/readyz` readiness）を公開できます。開始関数は、アドレスを確保してから戻るか、エラーを返します。エラーのとき、worker は起動に失敗し、受信を始めません。
