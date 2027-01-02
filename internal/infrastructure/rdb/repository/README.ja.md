# Repository 実装ガイド

## オニオンアーキテクチャにおける Repository の位置づけ

オニオンアーキテクチャにおいて、Repository は **依存性逆転の原則（DIP）を体現する中心的なパターン**です。

```mermaid
flowchart TB
    subgraph "Domain 層（内側）"
        RepoIF["Repository interface"]
        Entity["Domain Entity"]
    end
    subgraph "Infrastructure 層（外側）"
        RepoImpl["Repository 実装"]
        DAO["生成した DAO"]
        DB["PostgreSQL"]
    end

    RepoImpl -. implements .-> RepoIF
    RepoImpl --> DAO --> DB
    RepoImpl --> Entity
```

### Repository の核心的な役割

|原則|Repository での実現|
|---|---|
|依存性逆転|Domain が interface を定義し、Infrastructure が実装する|
|Aggregate 境界の保護|永続化の単位は Aggregate 単位で行う。各書き込みメソッドが何を保証すべきかは [data-access-pattern](../../../../docs/design/data-access-pattern.ja.md) § 書き側 が決める|
|Domain の純粋性維持|Domain は DB / SQL / フレームワークを知らない|
|不変条件の検証|Domain constructor 経由でのみ Entity を再構成する|

### QueryService との責務分担

Repository は **Aggregate の永続化（CRUD）** を担います。検索・一覧取得などの読み取り専用クエリは [QueryService](../query_service/README.ja.md) に分離します。

|観点|Repository|QueryService|
|---|---|---|
|目的|Aggregate の永続化|ユースケース固有の検索|
|interface 配置|Domain 層|Usecase 層|
|典型的な返却型|Domain エンティティまたは Domain の参照値|DTO（表示用の射影）|
|不変条件|集約の再構築時に Domain のコンストラクタで保証|関与しない|
|トランザクション|Usecase が制御（`tx.Manager`）|原則 読み取り専用|

この分離により、Repository は Aggregate の整合性に集中でき、検索パフォーマンスの最適化は QS に委ねることができます。

呼び出し元が候補を特定する、または集約を取得するか判断するだけの場合、Repository は担当集約の Domain の参照値を返せます。
参照値に持たせるのは、その判断に必要な識別子と状態だけです。型と振る舞いは集約の Domain パッケージに置き、
生成モデルは Infrastructure 内で使います。集約の振る舞いを実行したり状態を変えたりする場合は、
必要なトランザクションとロックのもとで集約全体を取得します。

> **参照マスタの例外（返却型 / JOIN）。** Repository の読み取りは、*固定の参照マスタ*（独立した書き込み
> ライフサイクルを持たない enum 相当の参照データで、必須かつ一意に定まる FK からたどれるもの）を JOIN し、
> Domain Entity そのものではなく解決済みの表示値を持つ小さな read model を返してよいものとします。
> <!-- 撤去後にこの箇所へ自分の例を置くための指針。
>      目的: 具体の JOIN と解決される表示値が無いと、どこまでが例外なのか読めない。
>      意義: 効くのは「参照マスタを必須 FK でたどること」で、返る型の小ささではない。
>      書き方: 集約の表が参照マスタを JOIN する形と、解決される表示値のフィールド名を挙げる。 -->
> <!-- sample-api:begin -->
> （サンプルでの例は `purchases` が `purchase_statuses` を JOIN し `StatusName` を返す形）
> <!-- sample-api:end -->
> これは依然として単一 Aggregate の Repository 読み取りであり、Aggregate をまたぐ QueryService では
> ありません。判断の基準は JOIN したデータの性質であって、Go 上のモデリングではありません。
> `docs/rules.md` の「Repository / QueryService Rules」節を参照してください。

## 役割

Repository は **Domain の永続化抽象（Repository Interface）を Infrastructure で実装する層**です。

この層の責務は次の 3 つに限定されます。

1. 生成した DAO を利用したクエリ実行
2. DB Row → Domain エンティティ変換
3. DB エラーの正規化

Repository は **ビジネスロジックを持ちません**。

```mermaid
flowchart TB
    Usecase["Usecase"]
    Repo["Repository (Infra)"]
    DAO["生成した DAO"]
    DB["Database"]

    Usecase --> Repo
    Repo --> DAO
    DAO --> DB
```

Repository は Domain が定義する Repository Interface を **実装するだけ**の層です。

## アーキテクチャ上の位置

Repository 実装は次の場所に配置します。

`internal/infrastructure/rdb/repository/<aggregate>/`

例

```txt
repository/
 └ <aggregate>/
     └ <aggregate>_repository.go
```

Repository Interface は **Domain 層に配置**されます。

配置場所：`internal/domain/<aggregate>/<aggregate>_repository.go`

Infra はこのインターフェースを **実装するのみ**です。

## Repository メソッドの責務

Repository メソッドは次の処理だけを行います。

```mermaid
flowchart TB
    Query["Query"]
    DAO["生成した DAO"]
    Row["Row"]
    Domain["Domain Entity"]
    Ret["return"]

    Query --> DAO
    DAO --> Row
    Row --> Domain
    Domain --> Ret
```

Repository は次を行いません。

- ビジネスルール
- 集計処理
- DTO生成
- Usecaseロジック

これらは **Usecase / Domain の責務**です。

## 生成した DAO の利用

Repository は、**マイグレーション後のスキーマから生成した DAO** を使ってクエリを Go で書きます。

```go
q := query.Use(driver.Gorm(ctx, r.db))
rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>.find_by_<attribute>")).
    Where(q.<Entity>.<Attribute>.Eq(value)).
    Order(q.<Entity>.ID).
    Find()
```

`make gen-query` の後は、名前の変わった列も、Go の型が違う値も、コンパイルに失敗します。クエリに使える書き方と、
代わりに固定の SQL を書いてよい場合は、[`../README.ja.md`](../README.ja.md) § dao にあります。

生成コードは次の場所にあります。

`internal/infrastructure/rdb/dao/gen`

## Row → Domain 変換

DAO が返すモデルは **Infrastructure 専用型**です。

生成器は、次の型変換を適用します。

- nullable → pointer 型
- UUID → `pkg/uuid` 型
- NUMERIC → `pkg/decimal` 型

そのため Repository では、追加の変換処理をほとんど行わず、生成済みの型をそのまま Domain constructor に渡せます。

```go
entity, err := <aggregate>.New(
    row.ID,
    row.Field1,
    row.Field2,
    ...
)
```

重要ルール

- 生成したモデルをそのまま上位層へ返さない
- Domain constructor を利用する
- 行を Repository の契約で定めた Domain エンティティまたは Domain の参照値に変換する
- 変換がコンストラクタの直呼び以上になる場合、または複数のメソッドで再利用する場合は、非公開ヘルパーへ
  切り出し `rowToXxx`（単体）/ `rowsToXxx`（スライス）と命名する。名前を固定しておくことで、周囲にある
  取得系ヘルパーと変換処理を読み分けられる。

## keyset ページング

**並び順ごとに操作を 1 つ**書き、順序キーの組に対するカーソル述語は、カーソルがあるときだけ足す。GORM は、
先頭ページとカーソル以降とで別のステートメントを送る。空のカーソルで述語が無効になる 1 本のステートメントは
書かない。実行計画が入力に依存するためである。

## 従属コレクションを持つ集約の再構築

ルートが従属エンティティの集合を所有する集約は、単一の JOIN ではなく**2 本の固定クエリ**——ルート行用と
従属行用——から再構築し、Go 側で結合する。従属行が何件あってもクエリ数は固定なので N+1 が起きず、
ルート行が従属行ごとに繰り返されることもない。従属行のクエリは、その集約を再構築する全ての入口で
共有する。

## Domain constructor error

保存された行から Domain エンティティを再構築できなかった場合、そのエラーは
`pgerror.NormalizeReconstructError` で正規化し、`apperror.ErrInternal` にします。

```go
entity, err := <aggregate>.New(...)
if err != nil {
    return nil, pgerror.NormalizeReconstructError(err)
}
```

理由

- 保存されたデータが、不整合やマイグレーションのミスによって Domain の不変条件を破っている
- これはサーバー側の失敗なので、検証エラーとしてクライアントへ届けてはならない

[`../pgerror/README.ja.md`](../pgerror/README.ja.md) を参照してください。

## UUID について

本プロジェクトでは、DAO の生成器が `uuid` の列を Domain で利用する `pkg/uuid` の型に対応させています。

そのため Repository での明示的な UUID 変換は基本的に不要です。

```go
row.ID // そのまま Domain constructor に渡せる
```

UUID の生成・比較・補助処理は `pkg/uuid` のラッパーを利用します。

## LIKE helper

LIKE検索などの補助処理は

`internal/infrastructure/rdb/like`

の helper を使用します。

例

```go
escaped := like.EscapeForLike(keyword, like.DefaultLikeEscapeChar)
pattern := like.WrapContainsLikePattern(escaped)
```

削除状態は Go 側で決めます。求められた状態の条件だけを足し、操作は 1 つに保ちます。

```go
if active != nil {
    if *active {
        out = append(out, q.<Entity>.DeletedAt.IsNull())
    } else {
        out = append(out, q.<Entity>.DeletedAt.IsNotNull())
    }
}
```

## LIKE検索について

LIKE 検索は Repository で実装して問題ありません。

ただし、次の条件を満たす必要があります。

- 単一フィールドの単純検索であること
- ドメインロジックを含まないこと
- LIKE helper を利用すること
- 集約の永続化責務の範囲に収まること

次のようなケースは QueryService に分離します。

- 複数フィールド検索
- AND / OR を組み合わせた検索
- relevance やスコアリングを伴う検索
- 複雑なフィルタ + ソート + ページング
- 一覧画面専用の読み取り最適化検索

## DB アクセス（driver）

Repository は `driver.DatabaseDriver` を通じて DB にアクセスします。

```go
q := query.Use(driver.Gorm(ctx, r.db))
```

`driver.Gorm(ctx, db)` は次を提供します。

- DB / Tx の透過切り替え（context に tx があればそれを採用）
- Context ベース接続取得

SQL のログ / トレースは driver の接続層に結線した pgx クエリトレーサーが透過的に付与します
（`driver/README.md` 参照）。そのため Repository は **DB 接続状態を意識しない設計**になります。

## エラー正規化

PostgreSQL エラーは

`internal/infrastructure/rdb/pgerror`

で `apperror` に変換します。

```go
return pgerror.NormalizeError(err)
```

主な変換

```mermaid
flowchart TB
    NoRows["gorm.ErrRecordNotFound"] --> NotFound["ErrNotFound"]
    Unique["unique violation"] --> Conflict["ErrConflict"]
    Conn["connection error"] --> Unavail["ErrUnavailable"]
    Others["others"] --> Internal["ErrInternal"]
```

## トランザクション

トランザクション境界は **Usecase** の責務です。

Repository は、DAO のクエリも固定の SQL も、すべて次から始めます。

```go
driver.Gorm(ctx, r.db)
```

`ctx` にトランザクションがあればそれを使い、無ければプールを使います。

## Observability（Tracing）

Infrastructure 層では

`observability.LayerTracer`

を利用します。

```go
ctx, endSpan := r.tracer.Start(ctx)
defer endSpan()
```

Repository は

- span開始
- span終了

のみを責務とします。

### span名について

span名は LayerTracer 側で統一的に付与されるため、Repository 側で明示的に指定する必要はありません。

### 設計意図

- トレーシングの一貫性確保
- 各レイヤーでの責務分離
- OpenTelemetry への直接依存排除

## DI（Dependency Injection）の仕組み（Repository）

Repository は **Uber Fx による DI** で生成されます。  
Infrastructure 層では **Domain の Repository Interface を実装し、DIコンテナに提供する**役割を持ちます。

### 全体構成

Repository は `fx.Provide` により登録され、Usecase に注入されます。

```mermaid
flowchart TB
    Module["InfrastructureModule"]
    Provide["fx.Provide(<aggregate>.New)"]
    Interface["<aggregate>.Repository (interface)"]
    Usecase["Usecase"]

    Module --> Provide
    Provide --> Interface
    Interface --> Usecase
```

### internal/di/module/persistence.go の役割

永続化系のプロバイダ（repository / query_service / system_cqrs）は `persistenceModule`
に登録され、`InfrastructureModule()` がこれを合成します。

```go
func persistenceModule() fx.Option {
    return fx.Module("persistence",
        fx.Module("repository",
            fx.Provide(
                <aggregate>.New,
            ),
        ),
    )
}
```

- `fx.Provide`
  - Repository のコンストラクタを登録
- 戻り値は **Domain の interface 型**
  - 例: `<aggregate>.Repository`

### Repository のコンストラクタ設計

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:       db,
        tracer:   tf.Infra(),
    }
}
```

ポイント：

- 戻り値は **interface（Domain定義）**
- 依存はすべて引数で受け取る（new禁止）
- DB / Tracer などの外部依存は Infrastructure に閉じ込める

### DI の流れ

```mermaid
flowchart TB
    Provide["fx.Provide(<aggregate>.New)"]
    Interface["<aggregate>.Repository (interface)"]
    Usecase["Usecase (依存)"]

    Provide --> Interface
    Interface --> Usecase
```

Usecase 側では

```go
type service struct {
    repo <aggregate>.Repository
}
```

のように interface で受け取ります。

### なぜ interface を返すのか

- Domain が依存するのは interface のみ
- Infrastructure の差し替えが可能（mock / 別DB）
- Onion Architecture の依存逆転を守る

### AI / 開発者向けルール

- Repository の constructor は必ず `New` で定義すること
- 戻り値は interface（Domain定義）にすること
- 例外: `useridentity` は、Usecase の Boundary（`internal/usecase/boundary/auth`）にある認証の interface を実装する。そのクエリがデータアクセスの分類では `repository` に入り、DAO を使えるのが `rdb/` の下だけのため <!-- sample-api:line -->
- Repository 内で依存を new しないこと
- DI登録は `internal/di/module/persistence.go`（`persistenceModule`）に追加すること

## Repository構造体

Repository 実装は次の依存を持ちます。

- driver.DatabaseDriver は、Repository が通常利用する DB アクセス入口です。
  - SQL ログ出力
  - トレース連携
  - DB / Tx の透過切り替え
  を提供します。

- observability.TracerFactory は、LayerTracer を生成するためのファクトリです。
  - Repository では Infra レイヤー用 tracer を使用します

```go
type repository struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}
```

constructor

```go
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:       db,
        tracer:   tf.Infra(),
    }
}
```

## テスト戦略

Repository のテストは **Infrastructure Integration Test** として実装します。

Repository は SQL 実行の正しさも責務に含むため、
**mock を使用せず実際の DB を利用して検証します。**

テスト対象の構造は次の通りです。

```mermaid
flowchart TB
    Repo["Repository"]
    DAO["生成した DAO"]
    Driver["driver"]
    PG["PostgreSQL"]

    Repo --> DAO
    DAO --> Driver
    Driver --> PG
```

このレイヤー全体を **実 DB でテスト**します。

### テストの目的

Repository テストでは次を検証します。

- SQL クエリが正しく実行される
- Row → Domain 変換が正しい
- 保存された行の再構築で起きた Domain constructor のエラーが `apperror.ErrInternal` になる
- PostgreSQL エラーが `pgerror.NormalizeError` により正規化される
- Pagination（limit / offset）が正しく機能する

Repository テストは **Domain ロジックの検証を目的としません**。

### テスト実行環境

Repository テストは `testkit` を使用して DB を初期化します。

```go
db := testkit.NewTestDB(t)
```

この関数は次を提供します。

- `NewTestDB`: 共有テスト用 DB 接続（`driver.DatabaseDriver`）。Repository コンストラクタへ直接渡す

### トランザクションテスト

各テストは **トランザクション内で実行されます**。

```go
txm := testkit.NewTestTransactionRunner(t)

txm.WithinTx(func(ctx context.Context) {
    // test logic
})
```

内部動作

```mermaid
flowchart TB
    Begin["BEGIN"]
    Test["test"]
    Rollback["ROLLBACK"]

    Begin --> Test
    Test --> Rollback
```

これにより

- DB 状態が汚れない
- テストの独立性が保たれる

### テストに必要な行

テストが前提にする行は、SQL の文字列ではなく、生成した DAO で作ります。2 つ以上のパッケージのテストが同じ表の行を作る場合は、
関数を `repository/<aggregate>/<aggregate>fixture` に置きます。

```go
id := <aggregate>fixture.Insert<Aggregate>(ctx, t, testDB, <aggregate>fixture.<Aggregate>{Name: "the value this test is about"})
```

- 渡すのは、そのテストが確かめたい項目だけです。残りの項目は、関数が制約を満たす値で埋めます。`created_at` と `updated_at` には、
  トランザクションの時刻を入れます。
- 金額のように 0 も正しい値の項目は、0 のまま入れます。
- 関数ごとに、すべての列に違う値を渡し、できた行を決まった値と比べるテストを置きます。Repository も同じ生成モデルを使うので、
  このテストが無いと、関数が 2 つの列を取り違えても気づけません。
- わざと不正にした行は、そのテストの主題です。そのテストの中で、DAO を使って作ります。

設定の変更やセーブポイントのように DAO で書けないものは、[testkit](../testkit/README.md) を使います。

### 並列実行

Repository テストでは `t.Parallel()` を使用してテスト自体は並列実行できます。

ただし、`testkit.NewTestTransactionRunner(t)` が提供するトランザクションマネージャは
内部でトランザクション実行を **直列化**します。

そのため実行モデルは次のようになります。

```mermaid
flowchart TB
    Parallel["テスト実行（並列）"]
    Serial["トランザクション（直列）"]

    Parallel --> Serial
```

各テストは `WithinTx` 内で

```mermaid
flowchart TB
    Begin["BEGIN"]
    Test["test"]
    Rollback["ROLLBACK"]

    Begin --> Test
    Test --> Rollback
```

の形で実行されます。

トランザクションを直列化することで、複数テストが同時に走っても
DB状態の競合やテスト間の干渉が発生しないようにしています。

### Domain エラーの検証

Repository は Domain constructor を利用して
Row → Domain 変換を行います。

そのため DB 内に **不正データが存在する場合**、
constructor が失敗し、`pgerror.NormalizeReconstructError` がそのエラーを `ErrInternal` にします。

テストではこれも検証します。

```go
require.ErrorIs(t, err, apperror.ErrInternal)
require.NotErrorIs(t, err, <aggregate>.ErrInvalid<Field>)
```

これは次のケースを検証します。

```mermaid
flowchart TB
    A["DBデータ不整合"]
    B["migrationミス"]
    C["Domain invariant violation"]
```

### テストのエラー正規化

DB エラーは `pgerror.NormalizeError` により `apperror` に変換されます。

例

```mermaid
flowchart TB
    NoRows["gorm.ErrRecordNotFound"] --> NotFound["ErrNotFound"]
    Unique["unique violation"] --> Conflict["ErrConflict"]
    Conn["connection error"] --> Unavail["ErrUnavailable"]
    Others["others"] --> Internal["ErrInternal"]
```

Repository テストでは

- `ErrConflict`
- `ErrNotFound`

などの **正規化結果**を検証します。

## Repository Anti-Patterns

Repository 層では **よくある誤った実装パターン**があります。  
これらはアーキテクチャ境界を壊す原因になるため **実装してはいけません。**

### 1. ビジネスロジックを書く

Repository は **永続化層**です。  
ビジネスルールを書いてはいけません。

NG例

```go
func (r *repository) Create(ctx context.Context, entity *<aggregate>.<Aggregate>) error {
    if entity.IsPremium() {
        // ❌ ビジネスルール
    }
}
```

正しい責務

```mermaid
flowchart TB
    Repo["Repository"]
    Query["Query 実行"]
    Map["Row → Domain 変換"]
    Err["エラー正規化"]

    Repo --> Query
    Repo --> Map
    Repo --> Err
```

ビジネスルールは **Domain / Usecase 層の責務**です。

### 2. DTO を生成する

Repository は **DTO を生成しません。**

NG例

```go
return <Aggregate>DTO{
    Name: row.Name,
}
```

Repository は、集約の読み取りでは Domain エンティティを、候補確認では Domain の参照値を返します。

```go
return <aggregate>.New(...)
```

DTO 変換は **Usecase / Presenter 層の責務**です。

### 3. 生成したモデルをそのまま返す

生成したモデルは **Infrastructure 専用型**です。

NG例

```go
return rows
```

必ず Domain へ変換します。

```go
entity, err := <aggregate>.New(...)
```

理由：**生成したモデルを上位層に漏らさない**

### 4. QueryService を書く

Repository は **集約単位の永続化抽象**です。

そのため、以下のような処理は Repository に含めて問題ありません。

- 単純な条件フィルタ
- 件数取得（COUNT）
- ID / 外部キーによる取得
- 集約の責務に収まる単純な絞り込み

例

```go
CountByActive(ctx context.Context, active *bool)
```

一方で、以下のような **検索専用 API** は Repository に実装してはいけません。

- フルテキスト検索
- 複数条件を横断する複雑な検索
- 集計・ランキング
- UI依存の検索
- 一覧画面専用の読み取り最適化検索

これらは `QueryService` として別レイヤーに分離します。

### 5. トランザクションを開始する

Repository は **トランザクション境界を管理しません。**

NG例

```go
tx, _ := db.Begin()
```

トランザクション管理は **Usecase** の責務です。

Repository は、DAO のクエリも固定の SQL も、すべて次から始めます。

```go
driver.Gorm(ctx, r.db)
```

`ctx` にトランザクションがあれば、それを使います。

### 6. Controller 型を参照する

Repository は **HTTP 層に依存しません。**

NG例

```go
func (r *repository) Create(ctx *echo.Context)
```

Repository は **純粋な Go インターフェース**で実装します。

```go
func (r *repository) Create(ctx context.Context, entity *<aggregate>.<Aggregate>)
```

### 7. Domain interface を Infra に定義する

Repository Interface は **Domain 層に定義します。**

NG例

`internal/infrastructure/repository/<aggregate>_repository_interface.go`

正しい配置

`internal/domain/<aggregate>/<aggregate>_repository.go`

Infra は **Domain Interface の実装のみ**を行います。

## Do / Don't

### Do

- 生成した DAO を使用
- Row → Domain 変換
- nullable → pointer 変換は生成したモデルに任せる
- pgerror.NormalizeError を利用（INSERT/UPDATE の影響行数 0 → NotFound は NormalizeExecResult）
- LIKE helper を利用

### Don't

- Domain interface を Infra に定義
- 生成したモデルを上位に返す
- ビジネスロジックを書く
- Controller 型を参照
- QueryService を書く

## 実装例

```go
package <aggregate>

type repository struct {
    db     driver.DatabaseDriver
    tracer observability.LayerTracer
}

// New は Repository のコンストラクタです。
// 依存はすべて外から注入します。
func New(
    db driver.DatabaseDriver,
    tf observability.TracerFactory,
) <aggregate>.Repository {
    return &repository{
        db:     db,
        tracer: tf.Infra(),
    }
}

// FindByActive は、アクティブ状態に基づいてエンティティを取得します。
// 条件は Go で組み立てるので、1 つの操作ですべての状態を扱えます。
func (r *repository) FindByActive(ctx context.Context, active *bool, limit, offset int32) (<aggregate>.<Aggregate>s, error) {
    ctx, endSpan := r.tracer.Start(ctx)
    defer endSpan()

    // GORM は負の値だと LIMIT / OFFSET を付けないので、先に弾く。
    if err := checkPage(ctx, limit, offset); err != nil {
        return nil, err
    }

    q := query.Use(driver.Gorm(ctx, r.db))
    rows, err := q.<Entity>.WithContext(driver.WithQueryName(ctx, "<aggregate>.find_by_active")).
        Where(activeConditions(q, active)...).
        Order(q.<Entity>.CreatedAt.Desc(), q.<Entity>.ID.Desc()).
        Limit(int(limit)).
        Offset(int(offset)).
        Find()
    if err != nil {
        return nil, pgerror.NormalizeError(err)
    }

    return rowsTo<Aggregate>s(rows)
}

// activeConditions は、active が nil のとき条件を返しません。
func activeConditions(q *query.Query, active *bool) []gen.Condition {
    var out []gen.Condition
    if active != nil {
        if *active {
            out = append(out, q.<Entity>.DeletedAt.IsNull())
        } else {
            out = append(out, q.<Entity>.DeletedAt.IsNotNull())
        }
    }
    return out
}

// rowTo<Aggregate> は、Domain エンティティを 1 つ再構築します。行を読むメソッドはすべてこれを使います。
// nullable → pointer と UUID → pkg/uuid の変換は、生成したモデルで済んでいます。
func rowTo<Aggregate>(row *model.<Entity>) (*<aggregate>.<Aggregate>, error) {
    entity, err := <aggregate>.New(
        row.ID,
        row.Field1,
        // ...
    )
    if err != nil {
        return nil, pgerror.NormalizeReconstructError(err)
    }
    return entity, nil
}

func rowsTo<Aggregate>s(rows []*model.<Entity>) (<aggregate>.<Aggregate>s, error) {
    entities := make(<aggregate>.<Aggregate>s, len(rows))
    for i, row := range rows {
        entity, err := rowTo<Aggregate>(row)
        if err != nil {
            return nil, err
        }
        entities[i] = entity
    }
    return entities, nil
}
```
