# stream

generic な SSE endpoint `GET /v1/streams/{destination}` です。Realtime Delivery の transport 全体 — **レスポンスを
確定する前**に「この接続を始めてよいか」を決める handler と、確定後のすべて（admission、replay、catch-up、
heartbeat、control event、drain）を回す connection registry — を持ちます。

設計の正本: `docs/design/realtime-delivery.md` §2.3（接続の lifecycle）と §3.1（package の配置）、
ADR-0078 (query-ticket-stream-authentication)。

## 接続時に起きること

| 順 | 段 | 場所 | 拒否 |
| --- | --- | --- | --- |
| 1 | query の `ticket` を path の `destination` に対して検証し、束縛を `StreamGrant` context スロットへ置く | `auth/` — `StreamTicket` security scheme。OpenAPI validator がパラメータ検証より先に呼ぶ | 401（`UNAUTHORIZED`）— 未知・期限切れ・失効・destination 違いは区別しない。ticket かその失効を読めなければ 503 + `Retry-After` |
| 2 | `after` / `Last-Event-ID` を spec の pattern で検査する | OpenAPI validator | 400（`BAD_REQUEST`） |
| 3 | cursor を解決する: `Last-Event-ID` → `after` → ticket の初期位置 | `cursor.go` | 負数・範囲外は 400（`INVALID_STREAM_CURSOR`） |
| 4 | cursor を replay floor と突き合わせる | `usecase/realtime.CursorValidator` | そこから replay を始められなければ 410（`STREAM_CURSOR_EXPIRED`）、EventLog を読めなければ 503 |
| 5 | 検証済みの `StreamRequest` を `Streamer` へ渡す。`Streamer` は接続を索引へ載せ、そのうえで ticket を**もう一度**検証する | `registry.go` | instance が接続上限に達している・有限の待ち時間内に初回 replay の枠が取れない・drain 中・fan-out の通知を受け取れていない、のいずれか、または 2 回目の検証で store を読めなければ 503（`SERVICE_UNAVAILABLE`）+ `Retry-After`。その検証が ticket を拒否すれば 401 |

段 5 の 2 度目の検証があるのは、段 1 と段 4 の間に外部 I/O が挟まるからです。その隙間に届いた失効通知は、
閉じるべき相手を見つけられません — 接続はまだ registry の索引に無いためです。`AccessRevoker` は通知より先に
ticket を無効化するので、索引へ載せた後に検証し直せばどちらに転んでも決着します: 無効化より後に検証したなら
接続は拒否され、前に検証したなら登録も無効化より前なので、後続の失効通知がその接続を拾えます。これが無いと、
アクセスを取り上げられた subject が接続の寿命が尽きるまで event を受け取り続けます。
[ADR-0078](../../../docs/adr/0078-query-ticket-stream-authentication.md) はそれを、代替案を却下した理由として
名指ししています。

拒否はすべて共有のエラーハンドラが返す通常の HTTP エラーで、ここはレスポンス本文を書きません。ticket の生値は
エラー・ログのフィールド・span の属性のどこにも出ません — `httpstack/redaction` がログに出す前にリクエスト URI と
query から取り除きます。

## strict-server を使わない理由

ADR-0014 (oapi-codegen-strict-server) は他のすべての handler を `strict-server` で生成し、その glue が呼び出しごとに
1 つの型付きレスポンスを marshal します。SSE のレスポンスは、明示的な flush・deadline・in-band の切断を伴って
event を書き続ける長寿命の stream で、1 つの返り値を持ちません。そのため `v1/streams` tag だけは `echo5-server` のみで
生成し、handler が `echo.Context` を受け取ります。設計の正本が名指しする唯一の例外です。

## 配置

この package は `handler/` の下ではなく隣に置きます。feature のリソースではなく機構の transport であり、
`internal/architest/realtime_isolation_test.go` が `internal/domain/<feature>` と `internal/usecase/<feature>` の import を
禁じています。`BindHandler` は Realtime の DI module（`internal/di/module/realtime.go`）が登録し、`di/module/controller.go` には載せません。
その module は `module.ServeRealtimeModule()` を通じて serve プロファイルへ結線され、呼び出し行は
`sample-api:line` マーカーを持ちます — sample feature の realtime adapter を消すと runtime ごと外れます。

## 実行時: 確定後に 1 本の接続がすること

`Registry` は instance が持つ live な接続の index です。1 つの値が 4 つの呼び出し側に応えます。4 つとも同じ index を
読むからで、分けると別々のロックを同期させ続けることになるためです: handler が呼ぶ `Streamer`、consumer エンジン
（`controller/realtime`）が通知を渡す `Waker` と `Revoker`、そして serve lifecycle が HTTP shutdown の前に走らせる
`hook.Drainer`。index は 2 つ持ちます — wakeup は stream を名指すので stream 単位、revocation は subject を名指すので
subject 単位。どちらも feature の語ではありません。機構はどの subject が user でどれが operator かを学びません。

`RevocationReconciler` は、consumer エンジンのために同じ index を読みます。ある時点で開いている接続を失効の記録と
照合し、自分の ticket が失効に当たる接続を `STOP` で閉じます。subject × destination の組ではなく接続ごとに判定するのは、
権利を得直した subject が、失効した接続と新しい接続を並べて持ち得るためです。

commit された接続はそれぞれ、channel 以外は何も共有しない 2 つの goroutine を走らせます:

| goroutine | 持つもの | すること |
| --- | --- | --- |
| **fetcher** | どこまで読んだかの位置 | 初回 replay、その後は wakeup か jitter 付き 30 秒の catch-up での再読み込み。そのたびに共有の replay semaphore から枠を取る |
| **pump**（handler 自身の goroutine） | wire | event・control event・15 秒の heartbeat を書く。書き込みの前に毎回 write deadline を張り直す |

手を入れる前に知っておく価値のある帰結が 5 つあります:

- **初回 replay の枠はレスポンスを確定する前に取り**、fetcher は最初の読み取りが終わるまでそれを持ち続ける。
  確定した後に待つと、開いたのに黙ったままの接続ができ、client には backpressure ではなくハングに見える。
- **その枠を待つのが終わる理由は 4 つあり、枠不足に当たるのは時間切れだけ。**
  `realtime.replay.admission_timeouts` と `rejected{reason=admission}` が数えるのはこの場合だけになる。drain ならその場で
  `draining` として 503 で断り、失効なら 401 で断る。要求が終わった場合は `apperror.ErrCanceled` とし、
  拒否には数えない。2 つが重なったときは、先に接続を閉じたほうが、応答と `closed` の理由の両方を決める。
- **送信バッファが埋まったら event を捨てずに接続を閉じる。** バッファは replay 1 ページ分
  （`ucrealtime.ReplayPageLimit`）で、event は EventLog に残っているので、再接続すれば client 自身の
  `Last-Event-ID` から replay できる。捨てる側にすると、順序の連鎖全体が乗っている「連続した prefix」の不変条件が
  壊れる。
- **読み取りの失敗では接続を閉じない。** EventLog に届かないとき fetcher はログを出して次の catch-up を待つ
  （設計 §2.6）。依存先の一時的な不調で全接続を閉じると、復旧が再接続の嵐に化ける。
- **再読み込みは位置を飛ばさない。** fetcher は最後の event から続く分だけをバッファに入れ、次が欠けている・重なっている・
  順が違うときは、代わりに `RESYNC` で閉じる（先にバッファが埋まれば、上のとおりに閉じる）。何も返らなかった読み取りからは欠番の有無が分からないので、これが
  成り立つのは返ってきた event についてである。

`pump` はバッファ済みの event より先に queue された control event を取るので、`STOP` が満杯のバッファの後ろで待つ
ことはありません。control event は SSE の `id` を持ちません。これが `Last-Event-ID` を業務 event の stream だけの
関数に保っています。

### 停止時の予算

`Drain` は新規接続を拒否し、開いている全接続へ `RECONNECT` / `SERVER_DRAINING` を送り、それらを閉じて待ちます —
停止 context と固定の **10 秒**の短いほうまで。待つ対象は 1 接続あたり control frame 1 つと close 1 つで、どちらも
すでに 10 秒の write deadline で抑えられているので、この予算は覆う範囲に対して十分です。設定可能にせず固定なのは、
`SHUTDOWN_TIMEOUT` の残りが後続の段の持ち分だからです: consumer の停止、instance queue と subscription の teardown、
そして HTTP shutdown。drain が予算を使い切ると queue と lease が orphan cleanup job へ残され、それこそ停止順が
避けるために存在する結末になります（設計 §2.5）。これは #1414 から引き継いだ未決の論点への答えです。

### この package が送る reason code

`SERVER_DRAINING`（`RECONNECT`）、`TEMPORARILY_OVERLOADED`（`RETRY_LATER`。バッファが溢れる際の best effort）、
`AUTH_REFRESH_REQUIRED`（`REAUTHENTICATE`。1 時間の寿命で）、`AUTHORIZATION_REVOKED`（`STOP`）、
`CURSOR_TOO_OLD`（`RESYNC`。再読み込みが不連続で返ってきたとき）。

`STREAM_RECOVERY_FAILED` は契約には宣言されていますが**予約**で、この package は送りません。走っている接続は
EventLog に届かなくても失敗せずに生き延びますし、先頭行が死んで詰まった stream は接続ではなく relay から見えるものです。

## チューニングと計装

`Settings.MaxConnections` と `Settings.ReplayConcurrency` は `REALTIME_MAX_CONNECTIONS` /
`REALTIME_REPLAY_CONCURRENCY` から来ます。どちらも Code default で、`env` ファイルには書きません
（`env/README.md`）。0 以下の値は既定値へ落ちるので、`Settings` を自前で組む graph でも上限は必ず有界です。

このパッケージは `otelmetrics.RealtimeMetrics` の接続・replay・配送の面を記録します
（`realtime.connections.*` / `realtime.replay.*` / `realtime.delivery.latency_ms`）。似て見える 2 つの数は
意図して分けてあります: `active` は索引の在籍、`accepted` は**レスポンスを確定した接続だけ**です — 索引に載った
直後に replay の枠が空かず断られる経路があるので、まとめるとどちらかの数が嘘になります。識別子は決して label に
しません。相関は構造化ログの `stream_id` と trace が担います。

client へ書き出す 1 件ごとに short span を開き、親はこの接続、**link** は封筒の不透明な `Origin` が指す
起点 command の trace にします。向きが要点で、配送を起点 command の子にすると、その trace が接続の寿命だけ
開いたままになります（[設計 §3.4](../../../docs/design/realtime-delivery.ja.md)）。

## 縮退時の動作

通知が届いているかを答えるのが `FanoutHealth` で、届いていない間 registry は新規接続を `ErrDegraded` で
断ります。既存の接続には手を触れません — 一斉に閉じると回復が再接続の嵐になります — し、依存が戻れば
周期の catch-up が配信を再開します（[設計 §2.6](../../../docs/design/realtime-delivery.ja.md)）。
判定そのものは `usecase/realtime.Health` が持ち、このパッケージは読むだけです。

## まだ別の場所にあるもの

- **`OBS_TARGET_STATUS_CODES`。** 410 は `.env.prd` にありません。つまり `STREAM_CURSOR_EXPIRED` の拒否は
  production ではログに出ません。これは取りこぼしではなく宣言済みのポリシーで、
  `internal/architest/env_consistency_test.go` の `targetStatusCodesPolicy` が「production は 1 つ上の段から
  403 / 404 / 405 / 410 を落とす」と宣言し、環境が宣言と食い違えばテストが落ちます。変えるなら env の
  ポリシー判断（`env/README.md`）として、この宣言も併せて動かすことになります。

## サブパッケージ

| Package | 役割 |
| --- | --- |
| `auth/` | `StreamTicket` security scheme の `SchemeAuthenticator`。scheme が宣言したパラメータを読み、`TicketVerifier.Verify` を呼び、`ctxhelper.SetStreamGrant` へ書く |
| `gen/` | `v1/streams` tag の oapi-codegen 生成物（型 + 非 strict の echo server） |

## テスト戦略

- `stream_handler_test.go` は mock の `CursorValidator` と stub の `Streamer` で確定前の契約を固定する: cursor の優先順位、
  各拒否のエラー分類と `code`、拒否後に `Streamer` へ到達しないこと。
- `cursor_test.go` は 10 進のパースを端で固定する（`0`、`MaxInt64`、overflow、符号、先頭ゼロ）— spec の pattern は 19 桁を
  許すので overflow に到達できる。
- `auth/stream_ticket_test.go` は scheme 名が `openapi.yaml` と一致すること、verifier がリクエストの context と path の
  destination を受け取ること、拒否された ticket がスロットを空のまま残すことを固定する。
- `commit` が失敗したときに枠を解放する分岐は path ではなく guard: `echo.Response.Flush` は flush できない writer に
  対して panic し、それ以外のあらゆる失敗を握り潰すので、Echo 経由では `commit` がエラーを返すことはなく、本物の
  `ResponseWriter` は必ず flush できる。この振る舞いは `Stream` 越しに到達して確かめるのではなく、1 段下の
  `sseWriter.commit` を素の flush できない writer に対して当てて固定している。
- `sse_test.go`・`registry_test.go`・`connection_test.go`・`fetcher_test.go`・`pump_test.go`・`control_test.go` は確定後の半分を覆う。これらを形づくる規則が 2 つある。
  **どのテストも実時間を待たない**: heartbeat も寿命も catch-up もすべて `clock.Sleeper` を通し、テストは「どの tick を
  解放するか」をテスト側が指名するまでブロックする Sleeper を渡す。時間を測るのではなくスケジュールの判断を検証する
  ため。`context` で区切る待ち（初回 replay の枠）と catch-up の遅れの計測は、時計が仮想の `testing/synctest` の中で
  走らせる。**flush と write deadline に触れるものは `httptest.Server` の上で走らせる**: `httptest.ResponseRecorder` には
  write deadline が無いので、recorder ベースで writer をテストしても、本番経路が使わない writer を検証することになる。
- `internal/integration` は本物の validator → scheme → handler → registry の連鎖を HTTP 越しに通す: 確定前の拒否は
  401 / 400 / 410 / 200、接続そのものについては接続上限、初回 replay の飽和、`after` と `Last-Event-ID` 双方での再開、
  wakeup 無しの catch-up による配送、失効、drain。`sse_client_test.go` は設計が求める Go の reference client —
  テスト専用で、出荷する SDK ではない — であり、client 側の契約を固定するのはこれ: control event は `Last-Event-ID` を
  動かさないこと、`STOP` / `REAUTHENTICATE` / `RESYNC` では server の EOF より先に client 側が閉じること。
- 受け入れ基準 9 は意図的に 2 つに分けている。飽和した接続が**閉じる**ことはバッファを決定的に満たせる
  `fetcher_test.go` で、**event が失われない**ことは再接続して最初の接続が読めなかった分を受け取る
  `internal/integration` で固定する。loopback 越しに実ソケットのバッファを満たそうとすると、前者がタイミング頼みの
  テストになるため。
