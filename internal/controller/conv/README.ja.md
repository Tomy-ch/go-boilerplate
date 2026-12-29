# conv

OpenAPI 生成型をドメイン型へ変換する境界ヘルパー。**controller 層のみ**が利用します。

## 目的

OpenAPI 生成型（`github.com/oapi-codegen/runtime/types`）を controller より下層へ漏らさないため、変換を本パッケージへ集約します。これにより生成型の import が境界に限定され、`usecase` / `domain` は生成型に依存しません。

## 注意点

- `UUID` は**エラーを返しません**。`openapi_types.UUID` は検証済みの 16 バイト配列という値型のため、`uuid.FromPrimitive` によるドメイン `pkg/uuid.UUID` への変換は無条件に成功し失敗しません（エラー分岐も panic もありません）。これによりハンドラに死んだエラー分岐を作りません。
- 任意指定の UUID は `ptr.Map(p, conv.UUID)` で、レスポンスの任意項目は `ptr.Map(id, uuid.UUID.ToPrimitive)` で変換します。どちらも `nil` は `nil` のままです。
- `Email` は `string` を、`EmailPtr` は `*string` を返します（`nil` 入力は `nil` を返す）。
- `Int16sPtr` は上記と異なり **エラーを返します**。int32 のクエリ配列を int16 へ絞り込みますが、
  変換先の DB 列が `SMALLINT` であるため、範囲外の値は黙って切り捨てず拒否します。
  nil と空配列はいずれも nil へ揃えるので、「絞り込みなし」は下流で 1 通りの表現になります。
