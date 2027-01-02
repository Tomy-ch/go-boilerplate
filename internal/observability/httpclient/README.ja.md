# observability/httpclient

> このファイルは [README.md](README.md) の日本語訳です。直接編集せず、英語の正本を更新してから同期してください。

このアプリケーションの、計装済みの**外向き HTTP トランスポート**です。SSRF ガードを内蔵し、外部 SDK へ渡すクライアントも提供します。

親の `observability` を import するのは propagator のためだけで、親はこのパッケージを import しません。リトライ、circuit breaker、budget、タイムアウトはここにはありません。それらは、このトランスポートを通して送信する [`internal/infrastructure/httpclient`](../../infrastructure/httpclient/README.ja.md) が持ちます。

このディレクトリの外のコードは、`otelhttpclient` という別名で import します。`httpclient` が、すでにそのパッケージの名前だからです。

## 構成

|ファイル|役割|
|---|---|
|`transport.go`|`HTTPClientTransport` と、トランスポートのチェーンの順序|
|`propagation.go`|trace context を注入するかの、呼び出し単位の切り替え|
|`url_redaction.go`|クエリとフラグメントを span に、それらと userinfo をエラーに残さない（リクエストからは落とさない）|
|`safe_error.go`|外へ出してよい文だけを見せ、`errors.Is` と `errors.As` は元のエラーに委ねるエラー|
|`transport_error.go`|トランスポートと応答の本文のエラーを、その形に替える|
|`egress_guard.go`|dial 時に行う宛先の検査と、それに合わせて分けた接続プール|
|`outbound.go`|外部 SDK 向けのクライアント `OutboundHTTPClient`|
|`test_kit.go`|テスト用のトランスポート|

## トランスポート

- `NewHTTPClientTransport(tp, propagator)` — base `http.Transport` を `otelhttp`（自動 client
  span）と dial 時の SSRF ガードで包みます。`RoundTripper()` が内側の `http.RoundTripper` を
  公開します。`otelhttp` 自身のメトリクスは止めています。RED メトリクスは
  [`metrics/`](../metrics/README.ja.md) の `NewHTTPClientMetrics` が出します。
- **SSRF ガード** — dial 時に *名前解決後の* 宛先 IP を検査します（DNS rebinding も捕捉）。
  link-local / メタデータ、unspecified、reserved / bogon 帯は **常時ブロック**。loopback /
  private / CGNAT（`100.64.0.0/10`）は明示的に許可されない限りブロックします。理由は
  [ADR-0025](../../../docs/adr/0025-egress-ssrf-guard.ja.md) にあります。
- **2 つの接続プール** — 検査は接続を張るときにしか行われないため、private 宛てを許可する
  リクエストと許可しないリクエストは、同じ接続を使いません。
- `IsDestinationBlocked(err)` — エラーがガードによる拒否かを返します。このエラーは、AWS SDK にも
  呼び出しの中で再試行しないよう伝えます。
- **エラーの文** — 送信と、応答の本文の読み取りのエラーには、固定の語、数字の IP とポート、OS の文だけが
  残ります（`SafeTransportError`）。種類の分からないエラーは、型の名前にします。
  どの場合も、AWS SDK が再試行の判断に使う語は残します。DNS で引けなかった名前と、
  証明書の中の名前は出しません。`errors.Is` と `errors.As` は、`pkg/xerrors` の規則で元のエラーに
  尋ねます。span の `error.type` は、元のエラーと同じです。
  元のエラーは `Unwrap` ではたどれません。TLS の相手が平文の HTTP で答えたことを示すエラーは、送信の
  失敗では同じ値のまま返すので、`net/http` が `http.ErrSchemeMismatch` に替えられます。本文の読み取りでは
  固定の文にします。`101` の応答の本文は、そのまま返します。
- `ContextWithTracePropagation(ctx, enabled)` — この呼び出しで `traceparent` / `baggage` を
  outgoing リクエストへ注入するかの呼び出し単位トグル（`false` で信頼できない downstream への
  伝搬を抑止）。
- `ContextWithAllowPrivateNetwork(ctx, allowed)` — private / loopback 宛てを許可する呼び出し
  単位トグル（既定は拒否）。

## 外部 SDK 向けのクライアント

`NewOutboundHTTPClient(transport, allowPrivateNetwork)` は、`internal/infrastructure/httpclient` を通せない SDK のための `OutboundHTTPClient` を返します。リトライとタイムアウトは SDK 自身のものを使います。

- `allowPrivateNetwork` は、このクライアントの全リクエストに適用されます。値の異なるクライアントで、1 つのトランスポートを共有できます。
- 追従するのは、メソッドと本文を保つ `307` と `308` だけです。ほかの `3xx` と、続けて 10 回目になる転送は、そのまま返します。転送先にも同じ宛先の検査が効きます。
- 別のホストへの転送では、AWS SDK が既定で使うクライアントと同じヘッダを外します。SDK の一覧が変わると `Test_sensitiveRedirectHeaders` が失敗します。
- 送信の口は `Do` だけです。返す `*url.Error` の URL には、クエリ・userinfo・フラグメントがありません（`RedactURLError`）。部分の境目が決まらない URL と、host の無い URL は、全体を `upstream` にします。原因は `SafeTransportError` を通すので、SDK の再試行の判断は変わりません。設定や応答からそのまま取った URL には、`RedactURL` を使います。
- `NewDisabledOutboundHTTPClient(allowPrivateNetwork)` は span を出しません。DI グラフを組まない CLI 用です。ガードは有効なままです。

## テストサポート

|関数|説明|
|---|---|
|`NewNoopHTTPClientTransport`|SSRF ガードを無効化した `HTTPClientTransport`（loopback / httptest 宛てを許可）|
|`NewGuardedHTTPClientTransport`|SSRF ガードを**有効のまま**残した `HTTPClientTransport`（ガード自体を検証するテスト用）|

## テスト戦略

全般の規則は[親の README](../README.ja.md#テスト戦略) にあります。次は、このパッケージに固有のものです。

- **秘匿化と伝播** — 外向き HTTP トランスポートはスパンから秘匿情報を落としつつ、実リクエストは変更しない。同一テストで **両方** を検証すること。秘匿化だけを見てもリクエストを壊した場合と区別できない。
- **エラーの文と判定** — 文に相手の印が無いこと、**かつ**判定が変わらないことを検証する。文を変えない約束のものは、実際のエラーの文と比べる。
- **条件付き propagator** — 2 方向は対称ではなく、その非対称性こそが契約である。`Inject` はフラグで分岐し（明示的に false のときだけ抑止）両側の検証が要る。抑止される分岐がトレースの連続性を黙って落とす経路だからである。`Extract` は無条件に委譲するため、存在しない 2 つ目の分岐を作らず委譲そのものを検証する。
- **プールの分離** — private 宛てを許可するリクエストで接続を張ってから、許可しないリクエストが拒否されること、**かつ**サーバーに 2 つ目のリクエストが届かないことを検証する。HTTP/2 は使用中の接続も共有するため、HTTP/1.1 の再利用と HTTP/2 の相乗りを分けて確かめる。
- **ガードを弱めた状態でパッケージ全体を走らせない** — 外部のアドレスや link-local を宛先に書き、接続をガードが止めることに頼るテストがある。テストが失敗することを見たいときは、`checkDestination` を直接呼ぶものだけを走らせる。
