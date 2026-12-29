# driver

概要: **RDB（PostgreSQL / pgx）接続のための基盤ドライバレイヤー。接続管理・トランザクション境界・sqlc 実行アダプタを提供します。**

このパッケージは **Infrastructure 層の最下位に位置する DB アクセス基盤**です。

Repository 層はこの driver を通して DB にアクセスします。

## アーキテクチャ上の位置

```mermaid
flowchart TB
    Usecase --> Repo["Repository"] --> Driver["Driver (このパッケージ)"] --> DB["PostgreSQL"]
```

Driver は **RDB 接続の最下層アダプタ**です。

## 役割

このディレクトリは次の機能を提供します。

- `pgxpool.Pool` をラップした **DatabaseDriver 抽象化**
- **トランザクション管理 (`tx.Manager`)**
- **pgx ベースの DBTX インターフェース提供（sqlc 互換）**
- **接続プール設定**
- **DB 起動時の疎通確認 (fail fast)**

これにより Repository 層は

```mermaid
flowchart TB
    A["pgxpool.Pool"]
    B["トランザクション（Bridge 経由）"]
```

のどちらでも同じクエリコードを実行できます。

## DB 初期化

DB 接続を初期化するコンストラクタは 2 つあります。

```go
func NewDB(...) (DatabaseDriver, error)                         // クエリトレーサーなし
func NewTracedDB(..., tracer pgx.QueryTracer) (DatabaseDriver, error) // クエリトレーサーあり
```

`NewTracedDB` はアプリ本体（DI）が利用し、pgx クエリトレーサーを `poolCfg.ConnConfig.Tracer`
に結線します。`NewDB`（トレーサーなし）は、クエリ計装が不要なツール経路（seed コマンドと
テストキット）のために残しています。マイグレーションコマンドはこのプールを使いません。同じ接続 URL
（`DSNWithTimeZone`）から、golang-migrate の pgx v5 ドライバーで専用の接続を開きます。DSN の組み立ては
このパッケージが受け持ち、マイグレーション用の接続のライフサイクルはマイグレーションコマンドが受け持ちます。

処理内容:

1. `pgxpool.NewWithConfig()` による接続初期化
2. 接続プール設定
    - MaxConns
    - MinConns
    - ConnMaxLifetime
    - ConnMaxIdleTime
3. クエリトレーサーを `ConnConfig.Tracer` に結線（指定時のみ）
4. `Ping` による DB 疎通確認

Ping に失敗した場合は **起動時にエラーを返す (fail fast)** 設計です。

`DB_PING_TIMEOUT` は `Ping` 単体ではなく、この一連の処理全体に対する予算です（プール生成と `Ping` が同一の
context を共有します）。さらに `pgxpool` はプール生成の直後に `MinConns` 本の接続を並行して張るため、その
確立も同じ締切を `Ping` と奪い合います。1 つのデータベースに対して多数のプロセスが同時にプールを作る状況
（並列 `go test`、レプリカ群の同時コールドスタート、フェイルオーバー後の再接続）では、データベースが実際に
到達不能なのではなく順番待ちで予算を使い切ることがあります。この形の負荷では失敗を「DB が落ちている」と
読まず、`DBCONN_MIN_CONNS` / `DB_PING_TIMEOUT` を環境ごとに調整してください（`env/README.md` 参照）。

## DatabaseDriver

`DatabaseDriver` は `pgxpool.Pool` を抽象化したインターフェースです。

```go
 type DatabaseDriver interface {
     DBTX

     Begin(ctx context.Context) (pgx.Tx, error)
     Conn(ctx context.Context) (*sql.Conn, error)
     GormPool() GormPool
     Ping(ctx context.Context) error
     Close() error
     Stats() *pgxpool.Stat
 }
```

目的:

- `pgxpool.Pool` への直接依存を避ける
- テスト時に mock 化を可能にする
- トランザクション開始を抽象化する

実装は `dbDriver` が提供します。

`Conn` は、同じ pool の接続を 1 本、`*sql.Conn` として貸します。トランザクションマネージャは、この接続でトランザクションを
開きます。裏にある `*sql.DB` は空きの接続を持ちません。そのため、接続の数を制限し数えるのは pool だけで、pool の制限時間と
クエリトレーサーも効きます。`Close` は、先に新しい `Conn` を断り、貸した接続がすべて戻るのを待ちます。

`GormPool` は、pool に 1 つだけある `*gorm.DB` を持ちます。その `*gorm.DB` はトランザクションのことを知らないので、取り出せるのは
`Gorm(ctx, db)` だけです（「GORM」を参照）。

## DBTX

`DBTX` は **sqlc が要求する最小インターフェース**です。

```go
 type DBTX interface {
     Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error)
     Query(ctx context.Context, query string, args ...any) (pgx.Rows, error)
     QueryRow(ctx context.Context, query string, args ...any) pgx.Row
 }
```

このインターフェースにより sqlc は

```mermaid
flowchart TB
    A["pgxpool.Pool"]
    B["トランザクション（Bridge 経由）"]
```

のどちらでも同じクエリコードを実行できます。

## トランザクション透過レイヤ

`connection.go` の `New()` は **トランザクション透過アダプタ**です。

```go
func New(ctx context.Context, db DatabaseDriver) DBTX
```

挙動:

```mermaid
flowchart TB
    HasTx["context に Bridge がある"] --> ReturnBridge["Bridge を返す（移行の間だけ）"]
    NoTx["Bridge がない"] --> ReturnDB["pgxpool.Pool（DatabaseDriver）を返す"]
```

これにより Repository 層は`DB`と`Tx`の違いを意識せずクエリを実行できます。

## GORM

`gorm.go` の `Gorm()` は、sqlc にとっての `New()` に当たります。GORM の DAO に、`ctx` のトランザクションに従う接続を渡します。

```go
func Gorm(ctx context.Context, db DatabaseDriver) *gorm.DB
```

- `tx.Manager.Do` の中では、いまの試行の `*sql.Tx` で文を実行します。橋渡しを使う sqlc の DAO と、同じ接続・同じトランザクションです。
  外では、文ごとに pool の接続を借り、文が終わると返します。
- トランザクションが終わった後の文は、`sql.ErrTxDone` で失敗します。`ctx` も終わっていれば、`ctx` のエラーになります。pool の別の接続で実行し直すことはありません。
- DAO のメソッドごとに呼び、結果を取っておかないでください。作ったときのトランザクションと context に結び付いています。
- `*gorm.DB` は pool に 1 つで、すべての要求が共有します。`Gorm` がトランザクションを結び付けるのは写しです。
- GORM は、書き込みのためのトランザクションも savepoint も作らず、自分では文を準備せず、エラーも変換しません。エラーは
  `pgerror.NormalizeError` に渡してください。GORM のセッションが出す SQL のログは、引数を含むので捨てています。これらの文は、pool の
  クエリトレーサーがログに残します。
- 文を送る直前に `ctx` が終わると、pgx の `database/sql` 用ドライバーは `driver.ErrBadConn` を返します。これに `ctx` のエラーを重ねるので、
  取り消された要求は「使えない」ではなく「取り消し」に分類されます。同時に接続が切れていた場合も同じです。
- これらは既定の設定で、呼び出し側は GORM の API で外せます。次のものは呼ばないでください。`Begin`・`Transaction`・`Commit`・
  `Rollback` は、トランザクションの開始と終了を `tx.Manager` が受け持つためです。`SavePoint`・`RollbackTo` は、savepoint を使わないためです。
  `Connection` と `DB` は別の接続に届きます。`Session` は設定を上書き
  できます。
- 1 行を読むときは `Take` を使います。`Find` と `Scan` は、行が無くてもエラーを返しません。例外は、生成した DAO の `Select` に、
  別の名前を付けた列（`As`）か、表の全部の列（`ALL`）があるときです。結合した表の列も一緒に読む場合などです。DAO の検査が `Take` と
  `Find` を拒むので、`Scan` で並び（slice）に受け取り、空なら行が無いものとして扱ってください。
  `Scan` は、`Take` と違って `LIMIT 1` を付けません。条件に合う行が 2 つ以上あり得るときは、並び順と `Limit(1)` を付けてください。
- `Row` と `Rows` は使わないでください。開いたままの行が接続を持ち続け、同じトランザクションの次の文が失敗します。
- トランザクションの中の問い合わせで、行を返す前に動く処理（引数の `driver.Valuer` やクエリトレーサーなど）が panic するか、
  その goroutine を終わらせると、`*sql.Tx` が自分のロックを持ったままになります。ロールバックは待ち続け、接続も返りません。
- 最後に渡した context が使われるので、問い合わせの名前はそこに付けます。生成した DAO では
  `WithContext(driver.WithQueryName(ctx, "..."))` です。手で書いた SQL では、`Gorm` に渡す context に名前を
  付けます。製品の DAO が `Raw` と `Exec` を呼べるのは、[固定の SQL](../README.ja.md#固定の-sql) の形だけで、ほかは DAO の検査が拒みます。

### ロックを待つ時間の上限

```go
func SetLocalLockTimeout(db *gorm.DB, d time.Duration) error
func ResetLocalLockTimeout(db *gorm.DB) error
```

- `SetLocalLockTimeout` は、文がロックを待つ時間の上限を、トランザクションが終わるまで変えます。`ResetLocalLockTimeout` は、それより前に、
  接続を開いたときの値へ戻します。`DB_LOCK_TIMEOUT` の値で、0 ならサーバーの既定値です。
- `Gorm` の結果を渡します。トランザクションの外では設定が効かないので、どちらも文を送らずにエラーを返します。
- `d` は 1 から 2147483647 までの整数のミリ秒です。0 は、PostgreSQL では上限なしの意味になるので断ります。
- `SET` は引数を受け取れないので、数は `set_config` の引数で送ります。3 番目の引数の `true` は、`SET LOCAL` と同じ意味です。
  接続の設定を変える文はこのパッケージにだけ置き、設定の名前を受け取る関数ではなく、設定ごとの関数を足してください。

## Bridge（移行の間だけ）

`Bridge` は、`*sql.Conn` で開いたトランザクションの中で、sqlc が生成した DAO を動かすための橋渡しです。GORM の DAO と同じ接続・同じ
トランザクションになります。DAO を GORM へ移している間だけのもので、sqlc の DAO が無くなったら消します。新しいものをこの上に作らないで
ください。トランザクションマネージャが、試行ごとに 1 つ作ります。

```go
b := driver.NewBridge(conn, cancelTx) // cancelTx cancels the ctx given to this transaction's BeginTx
err := func() error {
    defer b.End() // waits for running calls, as COMMIT and ROLLBACK do
    return fn(driver.WithBridge(ctx, b))
}()
// COMMIT / ROLLBACK
```

- トランザクションが終わっているとき、接続を返した後、同じ接続に開いたままの行があるときは、SQL を送らずにエラーを返します。pool の
  別の接続で実行し直すことはありません。
- 橋渡しは 1 つのトランザクションに 1 つだけ作り、goroutine の間でも同じものを使います。呼び出しは 1 つずつ実行し、`End` は実行中の
  呼び出しを待ちます。順番を待っている呼び出しは断ります。`COMMIT` と `ROLLBACK` も同じ文の終わりを待ちます。
  `fn` が戻ったときに実行中の文があれば、その文が終わるまでトランザクションは開いたままです。待たないと、`fn` が戻った後に終わる書き込みが、確定に入ることがあります。
- `Query` と `QueryRow` は、全部の行を読んでから返します。結果は全部メモリに載ります。
- 結果が 0 行だった `*sql.Rows` は、開いていても「開いたままの行」に数えません。`Columns()` を読む前に別の文を実行すると、`Columns()` は後の
  文の列を返します。pgx が列の説明の置き場を使い回すためで、橋渡しを使わない `*sql.Tx` だけでも起きます。先に行を閉じるか、列を
  読んでください。
- `Rows.Conn()` は nil を返します。
- 行の変換は、文が終わった後に行います。そのため、変換のエラーは、SQL の trace にもクエリのメトリクスにも
  残らず、pgx の文と列の説明のキャッシュも無効にしません。
- **文を実行している間、橋渡しは自分のロックと接続のロックを持っています。** 引数の `driver.Valuer` やクエリトレーサーから、同じトランザクションを使うか
  `End` を呼ぶと、待ち続けて戻りません。

## トランザクション管理

`tx.Manager` は Usecase 層のトランザクション境界を提供します。

```go
err := tx.Do(ctx, func(ctx context.Context) error {
    ...
})
```

内部では次の処理を行います。

1. context に Tx が存在するか確認
2. 存在すれば **既存 Tx を再利用**
3. 存在しなければ **新規 Tx を開始**
4. fn 実行
5. 成功 → commit
6. error → rollback

- トランザクションは `*sql.Tx` です。試行ごとに借りた 1 本の接続で開き、試行の終わりに接続を返します。
- 1 つのトランザクションは、同時に 1 つの goroutine からだけ使ってください。次の文の前に行を閉じ、`fn` が戻る前にすべての文を
  終えてください。

これにより **ネストトランザクションを安全に扱うことができます。**

## 注意点

### トランザクション cleanup タイムアウト

rollback は、リクエストの `context` がキャンセルされていても必ず試行する必要があります。

そのため、トランザクションは `context.WithoutCancel(ctx)` で開き、rollback が `cleanupTimeout` を超えたら、タイマーが
トランザクションを取り消します。

#### なぜ `context.WithoutCancel(ctx)` を使うのか

cleanup は **リクエストライフサイクルに依存してはいけません**。

- リクエストがキャンセル（timeout / client 切断）された場合、元の `ctx` をそのまま使うと次が起きます:
  - rollback がキャンセルされる
  - トランザクションが開いたまま残る
  - connection が pool へ返らない

`context.WithoutCancel(ctx)` を使うことで:

- cleanup は必ず実行される
- trace / logger / correlation ID は維持される

> cleanup は「成功させること」ではなく「安全に試みること」が重要です。

### キャンセルと COMMIT

トランザクションは、リクエストのキャンセルを引き継ぎません。リクエストに従うのは次の時点だけです。

|リクエストが終わった時点|結果|
|---|---|
|接続か `BEGIN` を待つ間|`fn` を実行せず、リクエストの側の理由を返す|
|`fn` の実行中|その文は止まり、`COMMIT` を送らずに rollback する|
|`fn` の後の確認より後|`COMMIT` は中断されず、実際の結果を返す|

`Do` は、確定したかを判定できないとき `apperror.ErrOutcomeUnknown` を返します。`COMMIT` の応答が `commitTimeout` までに届かない、
応答の前に接続が切れた、`COMMIT` が下に挙げるもの以外のエラーを返した、のいずれかです。再試行はしません。次のものは、確定していないと
分かるので、結果不明ではありません。

- `COMMIT` が返した `40001` と `40P01`。PostgreSQL は競合を、確定を記録する前に知らせるので、前の文が返した競合と同じように
  再試行します
- PostgreSQL が知らせた rollback（`pgx.ErrTxCommitRollback`）
- 送っていないことが確かな `COMMIT`

#### cleanupTimeout と commitTimeout について

- `ROLLBACK` / `COMMIT` にかける最大時間。呼び出しの直前から数える
- サーバーを待つ間に超えたときは、trace・ログ・クエリのメトリクスに、取り消しではなく期限切れとして残る
- 現在はどちらも `5秒` に固定
- `fn` が戻ったときに実行中だった文を待つ時間は含まない

この値は **ビジネス設定ではなくインフラ保護のためのセーフティ値** です。

- 長すぎると:
  - goroutine 詰まり
  - connection pool 枯渇
- 短すぎると:
  - cleanup 未完了
  - 結果不明で終わる commit が増える

そのため、環境変数ではなく driver 内の定数として管理しています。

### Context を必ず伝搬する

トランザクションは`context.Context`に格納されます。そのため`ctx`を必ず下位レイヤに伝搬してください。

### Repository は driver.New() を使用する

Repository 層では

```go
driver.New(ctx, db)
```

を利用して `DBTX` を取得します。GORM を使う DAO は、代わりに `driver.Gorm(ctx, db)` を呼びます。

これにより`Tx`と`DB`を透過的に切り替えることができます。

## DSN ヘルパー（config.go）

DB 接続用の DSN を組み立てるユーティリティです。設定の値は、URL のそれぞれの部分で必要な文字をエスケープし、IPv6 のホストは括弧で囲みます。単独のホスト名でも IP アドレスでもない `DB_HOST` は、`internal/config` が断ります。

|関数|説明|
|---|---|
|`DSN(dbCfg)`|基本の接続 URL を生成|
|`DSNWithTimeZone(dbCfg, osCfg)`|タイムゾーン付き接続 URL を生成|
|`DSNString(dbCfg)`|`DSN` の文字列版|
|`DSNStringWithoutPassword(dbCfg)`|パスワードを含まない `DSN` の文字列版（パスワードは `PGPASSWORD` などで別途渡す）|
|`DSNWithTimeZoneString(dbCfg, osCfg)`|`DSNWithTimeZone` の文字列版|

## NewTransactionManager

```go
func NewTransactionManager(db DatabaseDriver, dbCfg config.DatabaseConfig, logger logging.Logger, sleeper clock.Sleeper) tx.Manager
```

Usecase 層の `tx.Manager`（`internal/usecase/boundary/tx`）を実装するコンストラクタです。
`Do` は `serialization_failure`(40001) / `deadlock_detected`(40P01) を検出するとトランザクション全体を
有限回まで再試行します（`sleeper` で指数 backoff + full jitter, `pkg/retry`）。再試行回数と backoff は
config（`DB_TX_MAX_RETRIES` / `DB_TX_RETRY_BASE_BACKOFF` / `DB_TX_RETRY_MAX_BACKOFF`）から取得し、
0 以下の場合は組み込み既定値にフォールバックします。`fn` の冪等性契約は `tx` 境界 README を参照してください。
この 2 つのコードは、`COMMIT` が返したときも再試行します。`COMMIT` のほかのエラーは再試行しません（「キャンセルと COMMIT」を参照）。

## クエリトレーサー（query_tracer.go）

`NewQueryTracer` は `ConnConfig.Tracer` に結線する `pgx.QueryTracer` を生成します。OpenTelemetry
span のために `otelpgx` を埋め込み、クエリログ（正常終了 Info / スロー Warn / 失敗 Error）を上乗せします。

|型 / 関数|説明|
|---|---|
|`NewQueryTracer`|`pgx.QueryTracer` を生成（DB / Observability 設定、otelpgx トレーサー、`QueryRecorder`、Logger、LogFieldBuilder を受け取る）|
|`queryTracer`|`*otelpgx.Tracer` を埋め込み、`TraceQueryStart` / `TraceQueryEnd` を上書きしてログとクエリメトリクスを付加し、エラーを受け取るすべての口を上書きして文を組み直す|

特徴：

- `otelpgx` によるクエリごとの OpenTelemetry span（semconv の DB 属性付き、batch / copy も対象）
- 正常終了時の**Info ログ**（latency 付き）
- クエリ失敗時の**エラーログ**（`span.RecordError` に加えて）
- span とログに出す前に、エラーの文を [`pgerror.SafeError`](../pgerror/README.ja.md) で組み直す（SQL の引数は入らない）
- `DB_SLOW_QUERY_WARN_THRESHOLD` 超過時の**スロークエリ Warn ログ**
- `OBS_MASKED_DB_QUERY_ARGS` による、クエリログの引数の数の省略（引数の値は常に出さない）
- `args_count` は、文の引数だけを数えます。`database/sql` が引数の前に付ける結果の形式の指定は除くので、sqlc と GORM で同じ数に
  なります
- `TraceQueryEnd` ごとに、注入された `QueryRecorder`（実装は `metrics` パッケージ）で**クエリメトリクス**を記録

## クエリメトリクス（query_metric.go）

`TraceQueryEnd` は `QueryRecorder` を通じて DB クエリの duration / error を記録します。interface と
値 `QueryAttrs` は消費側である本パッケージに置き、`metrics` パッケージが循環 import なしに実装できる
ようにしています（`metrics` は既に `driver` を import しているため）。

|型 / 関数|説明|
|---|---|
|`QueryRecorder`|クエリ終了ごとに、組み立てた `QueryAttrs` を 1 回受け取る interface|
|`QueryAttrs`|低カーディナリティな観測属性（query name / operation / status / error class / duration）。SQL 本文・bind 値は持たない。`QueryName` は渡された名前をそのまま持つため、秘匿情報や実行時の値を入れないことは名前を付ける側の責務|
|`WithQueryName(ctx, name)`|`query_name` ラベルを明示する（例: `"user.find_by_id"`）。sqlc を通らない SQL と、自動の名前の上書きに使う|

属性の導出方法：

- `query_name`: `WithQueryName` の名前 → sqlc が生成 SQL の 1 行目に書くクエリ名（`-- name: ListActiveUsers :many` → `ListActiveUsers`）→ `unknown` の順に決める。1 行目を使うのは、行全体がこの形で、名前が 64 文字以内の英数字とアンダースコアのときだけ。`WithQueryName` の空文字は未設定として扱う。`BEGIN` / `COMMIT` など、この行が無い文は、context に明示名が無ければ `unknown` のまま
- `operation`: SQL の先頭トークンのみから分類 → `select` / `insert` / `update` / `delete` / `begin` / `commit` / `rollback` / `copy` / `other`（先頭コメントは読み飛ばし、`WITH` は `select` とする）
- `status`: `success` / `error`。`pgx.ErrNoRows` は `success` 扱いで error には数えない
- `error_class`: `pgerror` を用いて導出 → `constraint` / `timeout` / `retryable` / `connection` / `unknown`（`retryable` は `serialization_failure` (40001) / `deadlock_detected` (40P01)、すなわちリトライ可能なトランザクション競合）。`pgx.ErrNoRows` は `success` 扱いのため、ここには現れない

Prometheus メトリクス定義（`rdb_query_duration_seconds` / `rdb_query_errors_total`）は
`internal/infrastructure/rdb/metrics` にあります。sqlc の生成クエリには名前が自動で付くため、呼び出し側の設定は
要りません。sqlc を通らない SQL には `driver.WithQueryName(ctx, "...")` で名前を付けます。渡すのは固定の文字列
だけです。名前はそのままラベルになるため、この名前にも `-- name:` の行にも、実行時の値を入れません。batch と copy は、このメトリクスには記録されません。

名前の決め方は単体テストで、Prometheus まで届くことは生成クエリを流す実 DB のテストで確かめます。
