# pgerror パッケージ

概要: **PostgreSQL 固有のエラーをアプリケーション共通エラーへ正規化し、接続エラーを判定するための Infrastructure レイヤーコンポーネント。DB 固有のエラー仕様を上位レイヤーから隠蔽するための変換レイヤーです。**

## アーキテクチャ上の位置

```mermaid
flowchart TB
    Repo["Repository"] --> PgErr["pgerror"] --> Driver["PostgreSQL driver (pgx / pgconn)"]
```

pgerror は **DB driver が返すエラーをアプリケーション共通エラーへ変換するレイヤー**です。

このレイヤーを挟むことで、

- Usecase
- Domain
- Handler

などの上位レイヤーが **PostgreSQL 固有のエラー仕様を意識する必要がなくなります。**

## 役割

このパッケージは PostgreSQL 固有のエラー処理をアプリケーション共通形式へ正規化します。

主な責務:

- PostgreSQL SQLSTATE を `apperror` へ変換
- DB 接続不可エラーの判定
- pgx・`database/sql`・GORM の「行がない」エラーを `NotFound` へ変換
- Infrastructure → Usecase 間のエラー仕様を統一

これにより **DB 実装依存のエラー判定をアプリケーションコードから分離**できます。

## エラー正規化

`NormalizeError` は PostgreSQL エラーをアプリケーション共通エラーへ変換します。

```go
func NormalizeError(err error) error
```

処理の流れ:

```mermaid
flowchart TB
    DBErr["DB error"] --> Norm["NormalizeError"] --> App["AppError (apperror)"]
```

この関数は **Infrastructure 層から Usecase 層へ返すエラーの唯一の正規化ポイント**として使用することが推奨されます。

影響行数 0 が対象の不在を意味する書き込みでは、その `RowsAffected` を `NormalizeExecResult` へ渡します。これは `NormalizeError` をエラーに適用したうえで、**影響行数 0 を `apperror.ErrNotFound` として扱い**、存在しない行への `UPDATE` / `DELETE` がサイレント成功せずに NotFound で失敗するようにします。この「0 件判定」は各 repository に inline せず、`NormalizeError` と同じここに集約し、全書き込み経路で共有します。

```go
func NormalizeExecResult(affected int64, err error) error
```

**保存済み行からのエンティティ再構築**（`rowToXxx` → `New(...)`）でドメインコンストラクタが返したエラーには `NormalizeReconstructError` を使います。保存済みデータがドメイン不変条件に違反するのはデータ不整合（サーバ側障害）であり、クライアントへ `422` + フィールド `details` として露出させないため、エラーを意図的に **`apperror.ErrInternal` へ平坦化**します（load-bearing flatten: 検証センチネルと `apperror.Meta` をチェーンから消す）。理由文はメッセージに残るためログには届きます。

```go
func NormalizeReconstructError(err error) error
```

## SQLSTATE マッピング

以下の PostgreSQL SQLSTATE がアプリケーションエラーへ変換されます。

|SQLSTATE|意味|AppError|
|--------|------|----------|
|23505|unique violation|Conflict|
|23503|foreign key violation|InvalidArgument|
|23502|not null violation|InvalidArgument|
|23514|check violation|InvalidArgument|
|22001|string too long|InvalidArgument|
|22021|符号化できない文字（`text` 引数の NUL バイト等）|InvalidArgument|
|22P02|invalid text representation|InvalidArgument|
|42501|insufficient privilege（アプリケーションが接続に使うロールの権限不足）|Internal|
|40001|serialization failure|Unavailable|
|40P01|deadlock detected|Unavailable|
|55P03|lock not available（`lock_timeout` 失効）|Unavailable|
|57014|query canceled|Unavailable|
|57P01|admin shutdown|Unavailable|
|57P02|crash shutdown|Unavailable|
|57P03|cannot connect now（起動中または停止中）|Unavailable|
|53300|too many connections|Unavailable|

これらに該当しない PostgreSQL エラーは `Internal` エラーへ変換されます。

## 特別処理

### 行がない

`pgx.ErrNoRows`・`sql.ErrNoRows`・`gorm.ErrRecordNotFound` は PostgreSQL SQLSTATE ではないため特別扱いされます。
`IsNoRows` も、同じ 3 つに一致します。

```mermaid
flowchart TB
    NoRows["pgx.ErrNoRows / sql.ErrNoRows / gorm.ErrRecordNotFound"] --> NotFound["NotFound"]
```

これにより Repository 層は

```go
return NormalizeError(err)
```

のみで `NotFound` エラーを扱えます。

GORM でこのエラーを返すのは `Take`・`First`・`Last` だけです。`Find` と `Scan` は行が無くても成功するので、1 行を読むときは `Take` を
使ってください。

## 接続不可エラー判定

`IsUnavailable` はデータベース接続不可エラーを判定します。

```go
func IsUnavailable(err error) bool
```

以下のエラーが接続不可として扱われます。

- context.DeadlineExceeded
- driver.ErrBadConn（`database/sql/driver`: その接続はもう使えない）
- net.Error（タイムアウト・接続拒否・DNS 失敗など）
- io.ErrUnexpectedEOF / pgconn.ErrConnClosed（サーバが接続を閉じた）
- PostgreSQL SQLSTATE 08XXX（接続例外）・57P01・57P02・57P03・53300

なお context.Canceled（クライアントのキャンセル/切断）は接続不可ではなく、クライアント起因エラー（`apperror.ErrCanceled`、HTTP 499 Client Closed Request）として分類されます。

この判定は

- リトライ
- サーキットブレーカー
- フェイルオーバー

などの復旧処理に利用できます。

## リトライ / ロック判定述語

`pgerror` は正規化に加えて、driver のリトライ / メトリクス経路で使う判定述語を提供します。これらは正規化後の sentinel ではなく **生の** `pgconn.PgError` の SQLSTATE で判定するため、無関係な `Unavailable` エラー（接続断など）をリトライ対象に巻き込みません。

```go
func IsRetryableTxError(err error) bool // 40001 serialization_failure / 40P01 deadlock_detected
func IsLockNotAvailable(err error) bool // 55P03 lock_not_available（lock_timeout 失効）
```

`IsRetryableTxError` は `driver.NewTransactionManager` がトランザクション全体を再試行するか判断する際に利用します。`55P03` は `Unavailable` へ正規化されます（マッピング表を参照）が、この述語からは意図的に**除外**しています: 他トランザクションが保持し続けているロックは即時リトライでは解消しないためです。

`IsLockNotAvailable` を独立した述語として残しているのは、呼び出し側が `55P03` に「一時的に利用不可」より狭い意味を与えたい場合があるためです。`system_cqrs/idempotency` は `NormalizeError` の**前に**この述語を判定し、claim の競合を専用の `ErrLockTimeout` として露出させます。それ以外の呼び出し側は、自前のロック判定を書かずともマッピング表により `Unavailable` を得ます。原則はマッピング側での対処です — ロック待ちは `FOR UPDATE` と書いたクエリに限らず発生する（他トランザクションが保持する行への `UPDATE` / `DELETE` も待つ）ため、呼び出し箇所ごとの判定では漏れが避けられません。

## エラーラッピング

`NormalizeError` は `apperror` の sentinel と `SafeError(err)` を `xerrors.Join` で結合します。元のエラーには `xerrors.Is` / `xerrors.As` で届きますが、その文は表示されません。

これにより `xerrors.Is` は

- アプリケーションエラー種別（例: `apperror.ErrConflict`）
- 元の DB エラー（例: 下層の `pgconn.PgError` / `pgx.ErrNoRows` / `gorm.ErrRecordNotFound`）

の両方に一致します。

（`NormalizeExecResult` の 0 件ケースは例外で、結合すべき下層の DB エラーが無いため `xerrors.Wrap(apperror.ErrNotFound, ...)` を使います。）

## エラーの文

DB のエラーの説明には、SQL に渡した値が入ることがあります。`SafeError` は、どの環境でも、決まった項目だけで文を組み直し、判定は元のエラーに委ねます。

```go
func SafeError(err error) error
```

|失敗|文|
|---|---|
|PostgreSQL のエラー|深刻度、SQLSTATE、表・列・型・制約の名前、SQL の中の位置|
|引数の変換|何番目の引数か|
|列の読み取り|何番目の列か|
|接続|接続先と原因をそのまま。接続中にサーバーが返した説明も含む|
|行なし、取り消し、期限切れ、閉じた接続、終わったトランザクション、引数の数の誤り、GORM の条件なしの更新・削除、GORM の無いフィールド|そのエラーの固定の文。切れた接続が取り消しや期限切れと重なったときは、取り消し・期限切れの文|
|そのほかの通信の失敗|失敗の種類|
|それ以外|`database driver error` と型の名前|

値を文に出さないための決まり:

- DB のエラーは、`apperror` の sentinel を付ける前に `NormalizeError` へ渡すこと。`NormalizeError` は分類済みのエラーをそのまま返すため、先に分類を付けた生の DB エラーは、元の文のまま残ります。
- DB の関数は、自分で起こすエラーの名前の欄（`TABLE` / `COLUMN` / `DATATYPE` / `CONSTRAINT`）に値を入れないこと。この名前は表示されます。
- 接続中に呼ばれる処理（`pgconn` の `AfterConnect` / `ValidateConnect`）で、引数つきの SQL を実行しないこと。その失敗は接続の失敗として扱われ、原因の文がそのまま表示されます。
- `SafeError` が返すエラーに、`Unwrap`・`Cause`・独自の書式を足さないこと。

driver のクエリトレーサーもエラーを `SafeError` に通すため、span とクエリログも同じ決まりに従います。トランザクションマネージャがログに残す
エラーと、結果の分からない `COMMIT` に付ける原因も同じです。

## 必要度

### 本番運用

必須

理由:

- DB 制約違反を正しい HTTP ステータスへ変換
- DB 接続断の検知
- セキュリティ上の raw error 隠蔽

を行うため、アプリケーションとして必須のレイヤーです。

### 開発 / テスト

必須

理由:

- DB エラー仕様をテストから隠蔽
- CI でのエラーハンドリング安定化
- repository テストの可読性向上

## 注意点

### NormalizeError を一箇所で使用する

`NormalizeError` は **Infrastructure → Usecase の境界で一度だけ適用する**ことが推奨されます。

複数箇所で変換するとエラー構造が崩れる可能性があります。

### PostgreSQL 固有仕様

SQLSTATE `08XXX` は PostgreSQL 固有の接続エラーです。

他 DB (MySQL / TiDB など) に移行する場合は`pgerror`の実装を差し替える必要があります。

### 上位レイヤーで DB 判定をしない

Usecase / Domain 層で`SQLSTATE` / `pgconn` / `pgx`などの DB 依存ロジックを書かないようにしてください。
