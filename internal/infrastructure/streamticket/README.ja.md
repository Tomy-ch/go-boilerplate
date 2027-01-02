# infrastructure/streamticket

stream ticket の seam（`internal/usecase/boundary/realtime.StreamTicketStore`）— client が stream を開くときに提示する、
hash で保存される短命の credential（[ADR-0078](../../../docs/adr/0078-query-ticket-stream-authentication.ja.md)）— を
実装する adapter 群です。

|パス|役割|
|---|---|
|`streamticket.go`|実装を選ぶ唯一の場所。DI module が共有の `*dynamodb.Client` を渡す|
|`dynamodb/table.go`|`TableSpec` — partition key `ticket_hash`、`expires_at` の TTL。secondary index は無い|
|`dynamodb/stream_ticket.go`|adapter 本体|

## seam の写像

| seam | DynamoDB |
| --- | --- |
| ticket の item | `ticket_hash`（S、partition key）、`subject`、`destination`、`scope`、`initial_cursor`（N）、`issued_at`（RFC 3339 nano）、`expires_at`（N、epoch **秒** — TTL 属性でもあるので期限は秒精度） |
| 失効の item | `ticket_hash` = `revocation#` + 長さを付けた `subject` と `destination` の SHA-256（16 進）、`revoked_until`（N、epoch **ナノ秒**）、`expires_at`（N、epoch 秒。TTL 属性）。`subject` / `destination` 属性は持たない。以前の版が作った table にはその組の index が残っており、その版は index が返したものを消すため |
| `Save` | `PutItem` — 同じ hash の再保存は上書き。hash が空なら `ErrInvalidArgument` |
| `Find(hash, destination, asOf)` | ticket を `ConsistentRead` の `GetItem` で読み、続けてその `subject` × `destination` の失効の item も同じく読む。無い、別の destination に結び付いている、`asOf >= expires_at`、または `issued_at <= revoked_until` は `ok=false`。最初の 3 つは 2 回目の読み取りより前に決まるので、その読み取りが失敗してもエラーにはならない — 期限は呼び出し側の時計が決め、TTL は掃除にすぎない。失効の item を読めないときはエラーであり、有効とは答えない |
| `Invalidate(revocation)` | 失効の item の `PutItem`。まだ無いか、`revoked_until` がより古いときだけ書く。条件で拒否されたら成功扱い。既にある記録が同じかそれより広い範囲を覆っている |
| `RevokedUntil(subject, destination)` | 失効の item だけを `ConsistentRead` の `GetItem` で読む。`Find` の 2 回目と同じ読み取り。無ければ `ok=false`、読めないか解釈できなければエラー |

ticket を消さずに記録を置く理由: 削除が届くのは保存済みの ticket だけで、探すには index が要り、DynamoDB はそれを結果整合でしか
読めない。失効の直前や直後に保存された ticket が残ってしまう。記録は接続経路で強い一貫性で読み、その両方を覆う。

## エラー正規化

`dynamodbclient.Normalize` — `ErrUnavailable`、呼び出し元の context の取り消しは `ErrCanceled`。ticket の item は、
`initial_cursor`・`expires_at`・`issued_at` を解釈できなければ `ErrInternal`。文字列の属性は、無いか型が違えば空文字として読む。
失効の item は、`revoked_until` を解釈できなければ `ErrUnavailable`。失効しているかが分からないため。

## テスト戦略

substrate が database ではなく DynamoDB なのでここで宣言します（[`internal/infrastructure/README.ja.md`](../README.ja.md)）:

- 各 method の `TestXxx` は DynamoDB Local（手元は共有の `dynamodb_local`、CI は `go-test` の service container）に
  対する contract test。各テストは一意な名前の table を作り cleanup で落とす。`REALTIME_TEST_*` で同じテストが AWS
  DynamoDB へ向く。
- 期限は境界の両側（`expires_at` の 1 秒前とちょうど）、reuse は `Find` の繰り返し、無効化は subject × destination
  だけに効き他の subject / destination の ticket が残ることで検証する。保存の後に待たずに確かめ、無効化の後に保存した
  ticket と、`revoked_until` の両側（ナノ秒単位）も見る。
- item の写像（`toItem` / `fromItem` / `toRevocationItem`）は接続無しの単体テスト。
