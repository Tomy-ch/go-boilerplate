## `testkit` パッケージ

概要: **RDB を利用するテストのためのユーティリティを提供するパッケージです。**

主に次の用途で利用します。

- テスト用の `DatabaseDriver` を簡単に生成する
- トランザクション内でテストを実行し、必ずロールバックする

このパッケージは **Repository や Infrastructure のテストを簡単に書くための補助ツール**です。

## 目的

RDB を利用するテストでは次の問題が発生します。

- DB 初期化コードが毎回長くなる
- トランザクション管理が煩雑になる
- テスト後のデータクリーンアップが必要

`testkit` はこれらを解決するために次の機能を提供します。

- テスト用 DB 初期化
- 自動ロールバックトランザクション

## アーキテクチャ上の位置

```mermaid
flowchart TD
    A[Repository Test]
    B[testkit]
    C[driver]
    D[(PostgreSQL)]

    A --> B --> C --> D
```

`testkit` は **テスト専用の Infrastructure ヘルパー層**です。

## 提供 API

### NewTestDB

```go
func NewTestDB(t *testing.T) driver.DatabaseDriver
```

テスト用の `DatabaseDriver`（共有シングルトン）を生成します。Repository / QueryService の
コンストラクタへ直接渡してください。SQL のログ / トレースは driver の接続層で付与されます。

### NewTestTransactionRunner

```go
func NewTestTransactionRunner(t *testing.T) TransactionRunner
```

テスト用トランザクションマネージャーを生成します。

内部では

```mermaid
flowchart TD
    A[config.MockConfigForTest]
    B[driver.NewTransactionManager]

    A --> B
```

を利用します。

### HoldSuiteSerialization

```go
func HoldSuiteSerialization(t *testing.T, db driver.DatabaseDriver)
```

呼び出したテストが終わるまで、スイート全体の直列化を占有します。占有している間、他パッケージの
テスト（別プロセス）が張る `CASCADE TRUNCATE` は走りません。解放は `t.Cleanup` で行われます。

占有は専用のトランザクションで行い、テスト自身のトランザクションはこの直列化に**参加しません**。
参加させると自分の占有を待つことになり、進みません。

通常のテストは `WithinTx` が同じ直列化を内部で行うため、これを呼ぶ必要はありません。呼ぶのは、
トランザクションを 2 本同時に生かす検証（ロック競合の再現など）のように、`WithinTx` の
「1 本 + ロールバック」では表現できないテストに限られます。占有はシードする行の作成を含めて
テスト全体を覆ってください。一部しか守らないと、シードした行が競合の手前で truncate される窓が残ります。

直列化の取得には、ここでも `WithinTx` でも期限があります。期限が掛かるのは、トランザクションの開始と
ロックの待ちまでで、テストの本体には掛かりません。期限が過ぎると、直列化の取得で止まったことを示すエラーで
テストが失敗し、同じプロセスのその後の取得はすぐに失敗します。応答しなくなった DB が、`go test` の
時間切れとしてではなく、原因の分かる形で報告されます。

### SendBackendPID / WaitUntilBlocked

```go
func SendBackendPID(ctx context.Context, db driver.DatabaseDriver, pid chan<- int) error
func WaitUntilBlocked(ctx context.Context, db driver.DatabaseDriver, waiterPID <-chan int, waiterEnd <-chan struct{}) error
```

`HoldSuiteSerialization` の下でトランザクションを 2 本同時に生かすテストで、一方がもう一方のロックを
実際に待っていることを確かめます。待つ側は、待つはずの文の前に自分の接続の PID を送ります。ロックを持つ側は
`WaitUntilBlocked` を呼び、戻ってからコミットします。PostgreSQL（`pg_blocking_pids`）に問い合わせるため、
結果はテストが待った時間の長さに左右されません。

待つ側がロックを待たずに終わった場合と、期限までに待ち始めなかった場合は、エラーを返します。
`waiterEnd` は、失敗したときも含めて、待つ側が終わるときに閉じてください。閉じないと、ロックを持つ側が
期限いっぱいまで待ちます。

### SetLocal / TruncateCascade / Savepoint / TransactionTime / ColumnNames / TryKeyShareLock

```go
func SetLocal(ctx context.Context, db driver.DatabaseDriver, s LocalSetting) error
func TruncateCascade(ctx context.Context, db driver.DatabaseDriver, table string) error
func Savepoint(ctx context.Context, db driver.DatabaseDriver) (func() error, error)
func TransactionTime(ctx context.Context, db driver.DatabaseDriver) (time.Time, error)
func ColumnNames(ctx context.Context, db driver.DatabaseDriver, table string) ([]string, error)
func TryKeyShareLock(ctx context.Context, db driver.DatabaseDriver, table string, id uuid.UUID) error
```

テストに必要で、生成した DAO では書けない操作です。どれも SQL は受け取りません。行の読み書きには DAO を
使ってください。`SetLocal`・`TruncateCascade`・`Savepoint` は `ctx` のトランザクションが必要で、無いとエラーを返します。トランザクションの
無い `ctx` を渡しても、共有の表が空のまま確定することはありません。`TransactionTime` と `ColumnNames` は、トランザクションがあれば
その中で動きます。

- `SetLocal` は、`lock_timeout` や `TimeZone` などの PostgreSQL の設定を、トランザクションが終わるまで変えます。
- `TruncateCascade` は、表と、それを参照する表を空にします。`WithinTxE` の中で呼び、エラーを返してください。
- `Savepoint` は、呼んだ地点まで戻す関数を返します。文が失敗した後でも、テストが行を読めるようになります。
- `TransactionTime` は、同じトランザクションで既定値の `now()` が書く時刻を返します。
- `ColumnNames` は、表の列の名前を定義の順に返します。スキーマの名前は付けずに渡します。表は `search_path` で
  探すので、同じ名前の一時表があればそちらを使います。表が見つからなければエラーを返します。
- `TryKeyShareLock` は、1 行の `FOR KEY SHARE` のロックを待たずに取ってみて、ほかのトランザクションがその行を
  `FOR UPDATE` で押さえていることを確かめます。競合する相手は `FOR UPDATE` だけなので、`FOR SHARE` では気づけない、
  `FOR NO KEY UPDATE` への弱まりにも気づけます。そのトランザクションの外の `ctx` を渡してください。トランザクションのある
  `ctx` はエラーになります。そのトランザクションでは、行にほかの操作をしないでください。`DELETE` やキーの変更も、同じ
  ロックを取ります。待たないのは行のロックだけです。`TRUNCATE` などの表のロックは待ち、`lock_timeout` で切れると
  同じ `55P03` を返します。成功しても、行がロックされていないとは限りません。それを確かめるときも、そのトランザクションの
  外の `ctx` を渡し、DAO で `FOR UPDATE NOWAIT` のロックを取ってください。

2 つ以上のパッケージのテストが使う操作は、ここに足します。1 つのテストだけが使うものは、そのテストのそばに定数として置き、
DAO で書けない理由をコメントに書いてください。

### NewObservedTestDB

```go
func NewObservedTestDB(t *testing.T, observe func(ObservedQuery), edits ...func(*config.Loader)) driver.DatabaseDriver
```

専用の接続を持つ `DatabaseDriver` を作り、`BEGIN`・`COMMIT`・`ROLLBACK` を除く文が終わるたびに、終わった順に `observe` を呼びます。
`ObservedQuery` は、クエリの計測が記録する名前・結果・エラーの分類を持ちます。`query_name` の
無い文の名前は `unknown` で、試験が自分で送った文も含みます。メソッドがどの文を送るか、ある文が
失敗したあとに次の文を送らないかを確かめるときに使います。

`observe` は、メソッドが文の結果を受け取る前に動くので、2 つの文の間でコンテキストを取り消せます。`edits` は設定を
変えます。たとえば、接続を 1 本に絞れます。`WithinTx` は共有の接続を使うので、トランザクションは、返された driver に
`driver.NewTransactionManager` を使って始めてください。文を並行して実行すると、`observe` は複数の goroutine から
呼ばれます。受け取る側で同期し、順序には頼らないでください。

### NewIsolatedSchema

```go
func NewIsolatedSchema(t *testing.T, tables ...string) IsolatedSchema
func (s IsolatedSchema) Name() string
func (s IsolatedSchema) Open(t *testing.T, logger logging.Logger, observe func(StatementRecord), edits ...func(*config.Loader)) driver.DatabaseDriver
```

commit が要る試験のためのものです。`NewIsolatedSchema` は、渡した `public` の表の空の複製を持つスキーマを作り、試験が終わると
消します。commit した行は、共有の表に届きません。`Open` は、そのスキーマだけが見える専用の接続を持つ `DatabaseDriver` を
返します。もう一度呼ぶと、確定した行を確かめるための別の接続になります。`Name` はスキーマの名前を返します。試験が自分の表を
足すときと、`driver.NewMeasuredDB` で接続を作るときに使います。

- 制約の名前は元のままです。外部キーは、渡した表どうしのものだけを複製するので、一覧に無い表への参照は検査されません。
  トリガーは複製しません。
- 文をスキーマの中に留めるのは、検索経路だけです。`public` を名指しする SQL は、共有の表に届きます。
  複製した `serial` の既定値は、元の表のシーケンスを進めます。`IDENTITY` の列には、専用のシーケンスができます。
- スキーマを作るときも消すときも、`HoldSuiteSerialization` と同じロックを取ります。`HoldSuiteSerialization` より前に、
  `WithinTx` の外で呼び、親のテストでもこのロックを占有しないでください。守らないと、期限までそのロックを待ちます。
- `observe` は、`BEGIN`・`COMMIT`・`ROLLBACK` も含む文を、実行した接続の PID と一緒に受け取ります。文がトランザクションの
  外へ出ていないことを、PID で確かめられます。`observe` と `edits` の決まりは、`NewObservedTestDB` と同じです。
- トランザクションは、返された driver に `driver.NewTransactionManager` を使って始めてください。取り消してよい試験では、
  `WithinTx` を使ってください。

## トランザクション実行

### TransactionRunner

```go
type TransactionRunner interface {
    WithinTx(fn func(ctx context.Context))
    WithinTxE(fn func(ctx context.Context) error)
}
```

### WithinTx

```go
func (t *testTxRunner) WithinTx(fn func(ctx context.Context))
```

指定された関数を **トランザクション内で実行**します。

処理の流れ

```mermaid
flowchart TD
    A[Transaction Begin]
    B["fn(ctx) 実行"]
    C[errRollbackForTest を返す]
    D[Rollback]

    A --> B --> C --> D
```

内部では `tx.Manager.Do` を利用しています。

```mermaid
flowchart TD
    A["Do(fn)"]
    B[error を返すことで rollback]

    A --> B
```

### WithinTxE

```go
func (t *testTxRunner) WithinTxE(fn func(ctx context.Context) error)
```

`WithinTx` と同じですが、`fn` がエラーを返せます。これで得られるのは **リトライ** です。
`pgerror.IsRetryableTxError` が宣言しているとおり、deadlock（`40P01`）と serialization failure
（`40001`）はトランザクションマネージャーが tx ごと再試行します。

`WithinTx` はそのリトライへ到達できません。`fn` の中で `require` が失敗すると `FailNow` が
`runtime.Goexit` で巻き戻すため、トランザクションマネージャーは戻り値を受け取れず、
リトライ可能かどうかを評価する機会がありません。リポジトリが復帰可能と宣言済みの一時障害が、
恒久的なテスト失敗として露出することになります。

失敗が契約違反ではなくインフラ由来の雑音である文に使ってください。`CASCADE TRUNCATE` が該当します
（依存表ごと `ACCESS EXCLUSIVE` を取るため、スイート直列化の外側で走るトランザクションと
deadlock しうる）。

```go
txm.WithinTxE(func(ctx context.Context) error {
    if err := testkit.TruncateCascade(ctx, testDB, "some_table"); err != nil {
        return err // ここでの 40P01 は再試行される。テストは赤くならない
    }

    actual, err := repo.FindAll(ctx)
    require.NoError(t, err)
    assert.Empty(t, actual)

    return nil
})
```

`nil` を返してもトランザクションはロールバックされます。戻り値が運ぶのは commit の意思ではなく
失敗です。通常の検証は `require` / `assert` のままにし、再試行させたい文だけを戻り値へ回してください。

## ロールバックの仕組み

`WithinTx` は次の仕組みでロールバックを実現しています。

```mermaid
flowchart TD
    A[fn 実行]
    B[errRollbackForTest を返す]
    C[tx.Manager が rollback]

    A --> B --> C
```

この特殊エラーは

```go
var errRollbackForTest = xerrors.New("rollback for test")
```

として定義されています。

このエラーは **テストでは成功扱い**として扱われます。

## 並列実行

Repository テストは `t.Parallel()` を使用して並列実行できます。

ただし、トランザクションは内部で直列化されます。

```mermaid
flowchart LR
    A[テスト実行] -->|並列| B
    C[トランザクション] -->|直列| D
```

これは次の実装によって保証されています。

```go
txLock sync.Mutex
```

```go
if err := t.suite.lock(); err != nil {
    return err
}
defer t.suite.txLock.Unlock()
```

これにより

- DB状態の競合を防止
- テスト間の干渉を防止

が保証されます。

## DB インスタンス

テスト用 DB はシングルトンで管理されます。

```go
var (
    testDB driver.DatabaseDriver
    dbOnce sync.Once
)
```

**プロセス内で1つのDBインスタンスを共有** することで

- 接続コスト削減
- テスト高速化

が実現されています。

## 使用例

### トランザクションを利用したテスト

```go
txm := testkit.NewTestTransactionRunner(t)

txm.WithinTx(func(ctx context.Context) {
    repo.Create(ctx, ...)
})
```

### Repository テスト

```go
db := testkit.NewTestDB(t)

repo := repository.NewRepository(db)
```

## テスト設計ポリシー

`testkit` を使うことで次の設計が可能になります。

```mermaid
flowchart TD
    A[Repository Test]
    B[Real DB]
    C[Transaction Rollback]

    A --> B --> C
```

つまり

```mermaid
flowchart TD
    A[実DBを使う]
    B[テスト後に状態を戻す]

    A --> B
```

という **安全な Integration Test** を実現できます。

## 注意点

### 実際の DB に接続する

このパッケージは **実際の PostgreSQL に接続します。**

そのため

- テスト用 DB
- CI 用 DB

の設定が必要です。

### WithinTx の設計

`WithinTx` は fn の戻り値を受け取りません。

```go
fn(ctx)
return errRollbackForTest
```

そのためテスト内の検証は

```go
require / assert
```

を使用してください。

この選択はリトライを失わせます。`require` は `runtime.Goexit` で巻き戻すため、リトライ可能な
DB エラーがトランザクションマネージャーへ届きません。テストを落とすのではなく再試行させたい文には
`WithinTxE` を使い、エラーを返してください。

### トランザクションは必ずロールバックされる

`WithinTx` を使用した場合、トランザクションは **必ず rollback されます。**

そのため、次のようなテストには使用できません。

```txt
永続データを残すテスト
```
