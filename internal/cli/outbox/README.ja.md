# outbox-relay

outbox relay プロセスを起動し、dead 行を復帰させる `replay` サブコマンドを提供します。

## 役割

このコマンドはトランザクショナル outbox パターンの「配信側」を実装します。パターン自体は [`docs/design/outbox.md`](../../../docs/design/outbox.md) を参照してください。常駐する relay は outbox を周期的に poll して pending 行を publish し、`replay` は配送が恒久的に失敗した行（`dead`）を `pending` に戻す運用上の復旧経路です。publish ループが独自のプロセスライフサイクルを持てるよう常駐型の独立したエントリポイントとし、その判定ロジックは薄いコマンド配線から切り離して単体テスト可能なコアに保っています。

## コマンド

```text
outbox-relay --channel=<channel>
outbox-relay replay [flags]
```

## フラグ

`outbox-relay`:

|フラグ|デフォルト|説明|
|---|---|---|
|`--channel`|*(必須)*|このプロセスが担当する配送チャネル（`http` / `realtime`）。1 プロセスがちょうど 1 チャネルを捌き、既定値は持たない。誤ったチャネルで起動した relay は、本来のチャネルに担当者が居ない状態を作る。担当者の居ないチャネルは lag も記録されないため、滞留は「遅い」ではなく「見えない」形になる|

`outbox-relay replay`（チャネル非依存。dead 行は自分のチャネルを保持したまま戻る）:

|フラグ|デフォルト|説明|
|---|---|---|
|`--message-id`|*(なし / 全 dead 行)*|対象の `message_id`。未指定の場合は全 `dead` 行が対象|

## 使い方

```bash
# 1 つの配送チャネルを担当する relay を起動（SIGINT / SIGTERM まで常駐）
./server outbox-relay --channel=http

# 全 dead 行を pending へ戻す
./server outbox-relay replay

# 特定の message_id の行のみ replay する
./server outbox-relay replay --message-id 1b4e28ba-2fa1-11d2-883f-0016d3cca427
```

## 注意点

- `outbox-relay` は outbox テーブルを周期的に poll し、未 publish のメッセージを送信して、終了シグナルを受け取るまで常駐します。
- 停止の猶予（`APP_SHUTDOWN_TIMEOUT`）は、停止の求めを観測した時点から計測されるため、稼働時間に消費されません。起動の残り、巻き戻し、停止処理が、この猶予を分け合います。起動の途中、配送ループを始める前にシグナルを観測したときは、ループを始めず、起動済みのものを止めます。その片付けが猶予の中で成功すれば終了コード 0、そうでなければ終了コード 1 で終わります。DI グラフの組み立て中に観測したシグナルでは、何も起動せずに終了コード 1 で終わります。
- `replay` は、SIGINT / SIGTERM を受けると、同じ猶予の中で app を停止します。更新を始める前なら、何も変えずに終了コード 1 で終わります。更新の途中なら、更新の取り消しを試み、終了コード 1 で終わります。更新は全部反映されるか、まったく反映されないかのどちらかですが、取り消しは確定と競合し得ます。結果を確かめられないときは、エラーがそのことを伝えます。もう一度実行する前に対象を確かめてください。新しい実行は、その時点で `dead` の行を選びます。更新が成功した後は、行数を出力して終了コード 0 で終わります。片付けに失敗したときは、行数をエラーに入れて終了コード 1 で終わります。
- `replay` は `dead` 行を `pending` へ戻し、再 publish の対象に復帰させます。
- `--message-id` は有効な UUID である必要があります。フラグを複数回指定した場合は、最後の値だけを使い、検査します。不正な値の場合は replay を実行する前にパースエラーを返します。
- `replay` は、空の `--message-id` と位置引数を、replay を実行する前に拒みます。全 `dead` 行が対象になるのはフラグを省いたときだけなので、シェル変数が未設定（`--message-id=$ID`）でも対象は広がりません。
- `replay` は `pending` へ戻した行数を出力します。
- CI はアプリケーションコードに触れるすべてのプルリクエストでこのエントリポイントを起動します（`.github/workflows/entrypoint-boot-check.yaml`、[ADR-0095](../../../docs/adr/0095-ci-real-graph-boot-check.ja.md)）。`realtime` と `http` のチャネルごとに relay を起動し、それぞれに fx event logger からの `Application started` と `Application stopped` の両方を要求するため、グラフは組み立つが drain できない relay はこのチェックに失敗します。
