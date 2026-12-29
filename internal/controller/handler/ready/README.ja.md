# Ready ハンドラ (`internal/controller/handler/ready`)

## 役割

`ready` は、readiness プローブエンドポイント **`GET /ready`** を公開します。

readiness プローブは「このインスタンスは今トラフィックを処理できるか？」に答えます。
依存に触れず静的な `{ "status": "ok" }` を返す liveness プローブ
（[`health`](../health) / [`healthz`](../healthz)）とは異なり、`ready` は ready を
報告する前に、重要な下流依存であるデータベースを実際に検証します。

ロードバランサーの振り分けと再起動の判断には、DB を見ない `/health` か `/healthz` を使います。
`/ready` は、起動やデプロイの確認と監視に使います。DB は全台で共有するため、振り分けに使うと
DB の切り替え中に全台が外れることがあります。

## 確認する内容

`GetReady` は `healthcheck` usecase の `CheckHealth` に委譲します。何を確認するかは
[`internal/usecase/healthcheck/README.ja.md`](../../../usecase/healthcheck/README.ja.md)
を参照してください。

DB クエリが失敗した場合、`CheckHealth` はエラーを返し、ハンドラはそれを伝搬するため、
応答が `200` になることはありません。ステータスは共有の
[apperror](../../../apperror/README.md) マッピングで決まります。例えば、接続の拒否や期限切れのように
`apperror.ErrUnavailable` に分類される失敗は `503`、固有の分類を持たない失敗は `500` です。
データベースが応答すれば、usecase は `ok` か `degraded` を報告します。

## 標準ハンドラパターン

これは[親ハンドラガイド](../README.md)に記載された標準パターンに従う恒久ハンドラ
です。`server` 構造体を `BindHandler` が `gen.NewStrictHandler` /
`gen.RegisterHandlers` を通じて組み立て、観測のミドルウェアが操作を span の中で実行します。
ハンドラは単一の usecase 呼び出しを行います。

```go
func BindHandler(
    e *echo.Echo,
    tf observability.TracerFactory,
    healthUsecase healthcheckuc.Usecase,
)
```

- `healthUsecase healthcheckuc.Usecase` が実際の readiness チェックを実行します。
- `tf observability.TracerFactory` は、観測のミドルウェアに渡す controller 層の `LayerTracer` を生成します。

ハンドラが usecase へ渡す `ctx` は、すでにその span を持っています。

`BindHandler` は controller DI モジュール
（[`internal/di/module/controller.go`](../../../di/module/controller.go)）で
`fx.Invoke(ready.BindHandler)` として結線されています。

## レスポンス

`GetReady` は `gen.ReadyResponse`（`GetReady200JSONResponse`）を返します。

| フィールド | 由来 |
| --- | --- |
| `Status` | usecase のステータス（`ok` / `degraded`） |
| `ApplicationTime` | チェック時点の `clock.Now()` |
| `DbLatencyMs` | DB のヘルスチェックにかかった時間。接続を待つ時間も含む（ミリ秒） |
| `DbRespondedAt` | 今回の確認に DB が応答した時刻 |
| `Dependencies` | usecase が probe した縮退しうる依存の一覧。1 つも結線されていなければ項目ごと現れない |

probe に失敗した依存があると `Status` は `degraded` になりますが、応答は `200` のままです。
instance は通常の HTTP をまだ返せるので、エラーにすると、動いている instance の起動やデプロイの
確認が失敗します。エラーになるのはデータベースの失敗だけで、共有の `apperror` の写像がそれを
エラーのステータスに変えます。

`Status` は `ReadyResponseStatus` enum で、そのメンバー（`ok`・`degraded`）は usecase の
ステータス定数に対応します。
