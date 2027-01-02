# datetime

この層が外へ出す時刻のワイヤ表現と、受け取った時刻を使う前に揃える精度を提供する。

## 役割

`FormatUTC` は、ワイヤ上で瞬間をどう綴るかという唯一の規則を持つ — UTC、RFC 3339、ナノ秒精度。
ここへ集約することで、1 つの配送フレームに載る封筒とすべての event payload が同じ読み方になる。
builder ごとに決めさせない。

この規則があるのは、代替が安定しないからである。`time.Time` はロケーションを持ち、素の `Format` が
書き出すオフセットはデプロイ先の `TZ` の関数になる — 同じ瞬間が、ある環境では
`2026-09-01T10:00:00Z`、別の環境では `2026-09-01T19:00:00+09:00` と綴られる。公開された契約が
持ってよい性質ではない。`Z` しか受け付けない schema を書いた購読側は、API がどこで動くかによって
通ったり落ちたりする。

`TruncateToMicrosecond` は、クライアントから受け取った時刻の精度という唯一の規則を持つ。timestamp の列は
マイクロ秒までを保ち、それより細かい端数を書き込みで捨てる。端数が落ちる前に期間を検証すると、同じマイクロ秒に
収まる 2 つの時刻が前後のある値として通り、読み戻すと等しくなるため、受理した行を組み立て直せない。先に入力を
切り捨てれば、検証した値がそのまま保存される値になる。サーバー自身の時計はこの関数の対象ではない — usecase は
クライアントの入力にだけ適用する。

このパッケージは解決も解析もしない。時刻を読み戻すのは、その形式を所有する側の関心である — ページングカーソルが
自分のトークンを解析するのは、そのトークンが opaque で、発行したデプロイが自分で読み戻すからだ。

## 振る舞い

- どのロケーションでも → 同じ瞬間を UTC で綴る
- `time.Time` のゼロ値 → 同じ規則で綴る（`0001-01-01T00:00:00Z`）。値が無いことの判定は
  呼び出し側の責務であって、このパッケージのものではない
- `TruncateToMicrosecond` → マイクロ秒未満の端数を、常に過去の側へ切り捨てる。端数を持たない時刻は
  そのまま返す

## 使い方

```go
payload := created{
    OrderedAt: datetime.FormatUTC(p.OrderedAt()),
}

expiresAt := datetime.TruncateToMicrosecond(params.ExpiresAt)
usableFrom := ptr.Map(params.UsableFrom, datetime.TruncateToMicrosecond)
```

`<集約>/event/` のパッケージが自分で時刻を整形した場合、`internal/architest` が落とす —
`internal/usecase/README.md` の `event/payload_parity.yaml` 節を参照。
