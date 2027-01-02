# インフラ層のRDB（`internal/infrastructure/rdb`）ガイド

## 役割

`internal/infrastructure/rdb` は **RDB（PostgreSQL）を利用するための Infrastructure サブシステム**です。

このディレクトリは次の責務を持ちます。

- PostgreSQL への接続管理
- SQL 実行（GORM Gen の DAO）
- Repository / QueryService 実装
- SQL 実行ログとトレース（Observability）
- PostgreSQL エラーの正規化
- DB nullable 型と Go 型の変換

Domain / Usecase は **RDB の実装詳細を意識せずにデータ永続化・検索を利用できます。**

## RDB アーキテクチャ

このディレクトリは次のレイヤー構造で構成されています。

```mermaid
flowchart TB
    Usecase --> Repo["Repository / QueryService"] --> Driver["driver (+ pgx query tracer)"] --> DB["PostgreSQL"]
```

各レイヤーの責務は次の通りです。

|Layer|役割|
|---|---|
|Repository|Aggregate 永続化（Domain Repository Interface の実装）|
|QueryService|検索専用クエリーの提供（Usecase Interface の実装）|
|CommandService|複数集約への原子的な書き込み（QueryService の write 側対称物）|
|driver|DB 接続 / トランザクション管理、および pgx クエリトレーサーによる SQL ログ / トレース|
|PostgreSQL|実際の DB|

補助コンポーネントとして以下が存在します。

|Component|役割|
|---|---|
|dao|表から生成した GORM Gen の model と DAO|
|daoexpr|DAO に無い PostgreSQL の式|
|like|LIKE / ILIKE 検索のエスケープとパターン|
|pgerror|PostgreSQL エラー → アプリケーションエラー変換|
|metrics|コネクションプール統計とクエリ duration / error の Prometheus メトリクス|
|system_cqrs|システム運用クエリ（ヘルスチェック等）|
|testkit|RDB テストユーティリティ（実DB + rollback）|

## ディレクトリ構成

データアクセスのディレクトリは 4 つで閉じた集合（`repository/` / `query_service/` / `command_service/` /
`system_cqrs/`）で、[data-access-pattern](../../../docs/design/data-access-pattern.ja.md#2-4-つの構築物) の構築物
1 つにつき 1 つある。5 つ目を足すのは設計の決定であり、その文書から始める。

残りはこの 4 つが必要とするものである。`driver/` は接続・トランザクション・pgx のトレーサ、
`dao/gen/` は生成コード、`dao/generator/` はその生成器、`daoexpr/` は DAO に無い式、`like/` は LIKE 検索のパターン、`pgerror/` は PostgreSQL エラーの正規化、`metrics/` はプールとクエリの計装、
`testkit/` はテスト用の足場を担う。

## Repository

Repository は **Domain の Repository Interface を実装する層**です。

主な責務

- DAO のクエリ実行
- 行を Domain エンティティまたは Domain の参照値へ変換
- DB エラー正規化

重要: **Repository はビジネスロジックを持たない**

詳細は以下を参照してください。

[repository ディレクトリの README](repository/README.ja.md)

## QueryService

QueryService は **検索・一覧取得などの読み取り専用クエリーを提供する層**です。

Repository が Aggregate 永続化を扱うのに対し、
QueryService は検索用途に特化します。

主な責務

- 検索クエリ実行
- Row → Domain / DTO 変換
- DB エラー正規化

重要: **検索は Repository ではなく QueryService に実装する**

詳細は以下を参照してください。

[query_service ディレクトリの README](query_service/README.ja.md)

## like

`like` は `LIKE` / `ILIKE` 検索のパターンを作ります。先にキーワードをエスケープし、その後にパターンを作ります。

```go
escaped := like.EscapeForLike(keyword, like.DefaultLikeEscapeChar)
pattern := like.WrapContainsLikePattern(escaped)
```

`EscapeForLike` は `%`・`_`・エスケープ文字自身をエスケープします。これらを含むキーワードは、ただの文字として一致します。

|関数|一致|結果|
|---|---|---|
|`WrapPrefixLikePattern`|前方一致|`token%`|
|`WrapSuffixLikePattern`|後方一致|`%token`|
|`WrapContainsLikePattern`|部分一致|`%token%`|

## dao

`dao/gen/` には、Repository・QueryService・CommandService・`system_cqrs` がクエリを書くのに使う GORM Gen の model と DAO が
あります。

|ディレクトリ|表|
|---|---|
|`dao/gen/system/`|基盤が使う表（`idempotency_keys`・`outbox`・`realtime_stream_sequences`）|
|`dao/gen/app/`|それ以外のすべての表。migration で足した表は、ほかに何もしなくてもここに入る|

分けているのは、アプリの表をすべて消しても `dao/gen/system/` がそのままビルドできるようにするためです。

`make gen-dao` は、両方を migration から作り直します。対象は、既定のスキーマ（`public`）の、`schema_migrations` を除く
すべての表です。すべて生成し終えてから `dao/gen/` を丸ごと入れ替えるので、生成に失敗したときは前の生成物がそのまま残ります。
入れ替えの途中で強制終了したときは、`git restore` で `dao/gen/` を戻し、残った `dao/tmp-*` を消してください。
`dao/gen/` に、手で書いたファイルを置かないでください。

`dao/generator/` がまだ対応付けていない型の列があると失敗します。その型を `checkTypes` に足し、生成器に任せると値が落ちる型なら `pgDataTypes` にも足して
ください。`item` と `items` のように、Go の名前が同じになる表があるときも失敗します。

書き込みで気を付ける性質が 2 つあります。

- DB の列の既定値は、`Omit` で列を外したときだけ使われます。外さなければ Go のゼロ値を書きます。明示したゼロが、既定値に
  置き換わらないようにするためです。採番の列だけは別で、ゼロなら列が外れ、DB が値を決めます。
- `created_at` と `updated_at` を、GORM は埋めません。

DAO の使い方は `make go-dao-typecheck-ci` が検査します。GORM と DAO を import できるのは `internal/infrastructure/rdb/` の
下だけで、こちらは golangci-lint が検査します。DAO を使うコードは、検査が許す形に加えて、次の規則に従います。

- `WithContext` には、`driver.WithQueryName` と定数の名前でその場で名付けた ctx を渡す。副問い合わせには要らない。
- `Create` の前に、DB に既定値のある列を、列ごとに、行のリテラルに書くか、1 つの `Omit` で外す。
  行を変数に入れたら、宣言のときのリテラルのまま使う。代入し直したり、ほかの変数や複合リテラルに入れたりしない。行の並びで
  そうした列に値を書くときは、`rows := make([]*model.X, n)` と書き、`Create` の前の 1 か所だけで、
  全部の要素に同じようなリテラルを入れる（`rows[i] = &model.X{...}`）。`rows` はほかに使わない。書かないなら、すべて `Omit` で外す。全部の要素に入れたかは、道具は検査しない。
- **Repository は、どの段でも担当する Domain の集約境界を守る。** 絞り込み、結合、戻り値に現れない関連にも適用する。
  各段を Domain モデルと照合して確認する。集約の境界を越えられるのは QueryService、CommandService、`system_cqrs` の
  [それぞれの責務](../../../docs/design/data-access-pattern.md)の範囲に限る。
  [ADR-0027](../../../docs/adr/0027-gorm-gen-dao.md) はスキーマ上の関連と集約の所属を分けている。
- 生成した読み取り専用の関連には `Preload` を使う。各段が単数の経路には `Joins` も使える。
  多段の経路では関連を順に `daoexpr.RelationPath` に渡す。`On` と、`Preload` の `Order` には経路の末端の表の列を使う。
  `Find` または `Take` で終える。検査器は表がつながることを確かめる。集約の所属は Domain モデルで判断する。
- **行や関連をまとまりとして読む場合は、生成モデルを使う。** 取得負荷が小さい行は、使う項目が少なくても生成モデルで読み、
  呼び出し元へ渡す項目を境界で変換する。関連はその処理に必要なものだけを取得する。
- **独自の Scan 用構造体は、結果の形か取得負荷に理由がある場合に限る。** 件数や集計値など、対応する生成行がない結果には
  専用の型を使う。生成行の一部を取る場合は、処理に不要な大きい値や多数の行など、全列を読む具体的な負荷を示す。
  転送量とメモリに保持する量を確認する。使う列が少ないことだけで生成行を再定義しない。
- 業務上の複数集約にまたがる投影は、QueryService と CommandService の責務の範囲でのみ使う。
  結果の形が要求するか、関連を含めて行を読むと取得量やメモリに保持する量が大きく増える場合に使う。
  取得負荷が小さい場合は生成モデルを使う。
- `Join` には条件を付け、書き込みの前には使わない。
- 列は、同じ問い合わせの表（元の表と、結合した表）のものだけを使う。`Join` の条件で使えるのは、そこまでに結合した表だけで、
  副問い合わせでは、外側の問い合わせの表も使える。行のロックで表を絞るときは、`clause.CurrentTable` でなく、同じ問い合わせの
  表の名前だけを、引用符の無い定数で書く。`Omit` と `UpdateSimple` で値を入れる列は、その操作の表のものだけにする。
- 1 つの問い合わせの中でも、副問い合わせとその外側の間でも、同じ表の名前を 2 回使わない。名前は、別名があれば別名、無ければ
  DB の表の名前になる。内側の表にも同じ列があると、PostgreSQL はエラーを出さずに内側を読む。別名は、英字・数字・`_` で 63 文字
  まで。
- 列を `NULL` にするのは、`NULL` を入れられる列だけにする。いつも `NULL` なら `Null()`、値が nil のことがあるなら `daoexpr.ValueOrNull` を
  使う。代入は、`UpdateSimple` の呼び出しの中に 1 つずつ書く。ほかの表の値を入れるときは、DB の型が同じ列を 1 つだけ選び、条件をその場に
  書いた `Where` のある副問い合わせを、`Columns(列).Set(...)` に渡す。行が無ければ `NULL` を入れることになり、
  `NOT NULL` の列では失敗する。2 行以上あっても失敗する。
- 列を副問い合わせの結果と比べるときは、DB の型が同じ列を 1 つだけ選び、条件をその場に書いた `Where` のある副問い合わせを、
  `Columns(列).In(...)` に渡す。外側の表の列を使えるのは、`Where` と `Join` の条件の中だけにする。選ぶ列は、`NULL` を入れられない列にする。副問い合わせには `Order`・行のロックと、`Order` があれば `Limit` も書けるので、
  1 つの `Delete` で、順にロックしてから消すことも、件数を限って消すこともできる。条件を作る関数は、外側が読み取りのときだけ、副問い合わせに展開できる。
  条件が 1 つも無いと全部の行を選ぶため。`gen.Exists` でも同じ。書き込みの前の `gen.Exists` では、`Where` か `Join` の条件で外側の表の列を使う。並びは関数で作らない。外側と同じ表を使うなら、内側に別名を付ける。
- `UpdateSimple` の表には、入れる値によらず別名を付けない。GORM Gen が `SET` にも別名を書き、PostgreSQL がエラーにする。別名を付けた表から始めてほかの表を結合する問い合わせと副問い合わせには、`Select` か `Distinct` を書く（`Count` の前は要らない）。書かないと、GORM が別名でなく表の名前で列を読み、PostgreSQL がエラーにする。
- `NotIn` に一覧を渡すのは、`if len(list) > 0` の中だけにし、ほかから書き換えられないローカル変数で渡す。
  関数リテラルの中で使うときは、その中に `if` を書き、外の一覧はどこでも代入し直さない。一覧が空か nil だと、GORM Gen は `IS NOT NULL` を書き、
  値のある全行に当たる。
- 負の値は、`Limit` と `Offset` に渡す前に弾く。GORM は負の値だとその句を書かないので、`Limit` では全部の行を返す。道具はこれを検査しない。
- `Offset` は、`Order` と `Limit` があり、`Find` か `Scan` で終わる問い合わせで、1 回だけ使い、副問い合わせには書かない。
  並びを関数で作るときは、列を 1 つ以上返す。道具はこれを検査しない。
- DAO に無い条件は、条件を書く位置で [`daoexpr`](#daoexpr) の関数を呼び、生成された列をそのまま渡す。
- 結合した列に独自の投影が必要なときは、`Select` で選び（必要なら英字・数字・`_` で 63 文字までの定数の `As` で名付け）、同じ列と型だけを持ち、タグが `gorm:"column:..."` だけの構造体へ
  `Scan(&rows)` の形で読む。
  `ALL` を受け取るには、生成されたモデルを、公開された名前のまま埋め込む。
- ID だけを取得するときは、NULL にならない UUID 列を 1 つ `Select` または `Distinct` し、
  `[]uuid.UUID` に `Scan(&ids)` で受ける。両側の列が `Union` の条件を満たせば、`Union` でも使える。
- 重複を除いて読むときは、`Select` の代わりに 1 つの `Distinct` に列を書き、`Scan` で終える。ほかには `Join` と `Where` だけを使い、
  副問い合わせでは使わない。
- 件数と合計は、`列.Count().As(名前)`・`列.Distinct().Count().As(名前)`・`列.Sum().As(名前)` を `Select` で選び、`Scan` で、
  その名前のタグ `gorm:"column:<名前>"` が付いた `int64` の項目を持つ構造体に読む。行の数は、主キーの件数で数える。`Sum` に使えるのは、`NULL` を入れられず、`LeftJoin` した表の物でもない `smallint` か `integer` の
  列だけで、`Group` も要る（0 行の合計は `NULL` になる）。
  ほかの合計は、[daoexpr](#daoexpr) の `SumBigint` か `SumProduct` に、同じように名前を付ける。`NULL` の代わりに 0 を返すので、`Group` は要らない。
  副問い合わせと条件の中では使わない。`Join` で行が重なると、件数と合計にも重なって入る。検査では見つけない。
- これらか `Group` のある操作では、ほかに選ぶ列と並べる列は、その列か、その表の主キーを `Group` に書く。`Order` の列はその場に書き、
  部品の関数にしない。行はロックしない。`Group` のある操作は `Scan` で終え、結果を並びで受け取る。副問い合わせにしない。
- `LeftJoin` で結合した表の列は、ポインタの項目で受け取る（その列の `Count` は `int64`）。`Scan` で終える。その表の条件は `LeftJoin` の中に書く。`Where`・`Not`・後の
  `Join` にその表の列を書くと、相手の無い行が消え得るので、検査が断る。副問い合わせと、行のロックとは使わない。
- 外側の行ごとに、その行に応じた副問い合わせの行（子の先頭など）を結合するときは、`daoexpr.JoinLateral(rows, alias)` を `Clauses` に
  渡す。`rows` は、`alias` と同じ表の `ALL` だけを選び、`Limit` があれば `Order` も書く。1 行までにするなら `Limit(1)` を書く。
  条件では、それより前に結合した外側の表も使える（`LeftJoin` した表を除く）。`rows` とその中の副問い合わせでは、行をロックせず、
  条件を作る関数も展開しない。
- `JoinLateral` の行は、後の結合の中でも `alias` を通して読む。`Group` があるときは、件数と合計の外で選ぶか並べる `alias` の列も、
  それぞれ `Group` に書く。主キーだけでは、ほかの列は決まらない。行のロックとは使わず、書き込みの前にも使わない。
- 2 つの問い合わせの 1 つの列の値を、重なりを除いて読むには、`Where` の後の `Clauses` に `daoexpr.Union(rows)` を渡す。
  どちらの側も、DB の型が同じ列 1 つの `Select` と `Where` だけにし、その `Where` には条件を作る関数を展開しない。
  どちらの側も、中の副問い合わせで行をロックしない。`rows` では外側の表の列を使わず、`NULL` を許さない列を選ぶ。
  `Union` は 1 つの問い合わせで 1 回だけ使う。副問い合わせの中と、`Count` で終える問い合わせのあるファイルか、
  条件や並びを作る関数のあるファイルか、それを使うファイルでは使わない。手前の側の `Select` の列名をタグに持つ構造体のスライスに `Scan` する。
  両側が NULL にならない UUID 列なら `[]uuid.UUID` にも受け取れる。並び順は決まらない。
- 問い合わせで選んだ値を入れて 1 行を登録するには、`Clauses` に `daoexpr.ValueFrom(column, rows)` を渡す。`rows` は、DB の型が
  同じ列 1 つの 1 回の `Select` と、多くても 1 行に絞る `Where` だけにし、登録する表の列を使わない。`Create` の中に、
  項目の名前を付けた行のリテラルを 1 つだけ書く。`column` は書かず、外しもしないので、既定値のある列には使えない。ほかの句や、`Omit` のほかのメソッドとは使わない。行が無いと `NULL` になるので、それを `NOT NULL` の制約で
  止めたいときは、`column` にその制約が要る。
- 数に上限の無い行を 1 つの文で登録するには、`Clauses` に `daoexpr.InsertByColumn()` を渡し、すべての行を 1 回の `Create` に渡す。
  引数は列ごとに 1 つになる。使わないと値ごとに 1 つ使い、65,535 個を超えると失敗する。ほかの句や、`Omit` のほかのメソッドとは使わない。
- トランザクションは `driver` に任せる。`gorm` パッケージの関数も呼ばない。
- 表のモデルには、生成された型だけを使う。
- 1 つのファイルで使う DAO は、`system` か `app` のどちらか 1 つにする。

### daoexpr

`daoexpr/` は、公式の型付き DAO API の範囲外にある PostgreSQL の式と句を提供します。
拡張を追加する基準は
[ADR-0028 (typed-postgresql-dao-extensions)](../../../docs/adr/0028-typed-postgresql-dao-extensions.ja.md) にあります。

|関数|SQL|
|---|---|
|`ILikeAny(column, patterns)`|`column ILIKE ANY(patterns)`。一覧は、長さによらず 1 つの引数で送る。空か nil なら、どの行にも当たらない|
|`EqAny(column, values)`|`column = ANY(values)`。列の型は問わず、値はその型の一覧にする。一覧は 1 つの引数で送るので、長さに上限の無い一覧では `In` の代わりに使う（PostgreSQL の引数は 65,535 個まで）。空か nil なら、どの行にも当たらない|
|`EqConst(column, value)`、`NotEqConst(column, value)`|`column = 'value'` と `column <> 'value'`。値を引数にせず SQL に直接書くので、同じ条件の部分索引を、引数の値によらない計画でも使える。値は英小文字と `_` だけの定数にする。検査が許す列は `outbox.status` だけ|
|`NotEqAll(column, values)`|`column <> ALL(values)`。一覧の送り方は `EqAny` と同じ。空なら、`NULL` の行も含めてすべての行に当たる。nil なら、どの行にも当たらない。値が 1 つでもあれば、列が `NULL` の行には当たらない|
|`SumBigint(column)`|`COALESCE(SUM(column), 0)::BIGINT`。`bigint` の列に使い、`int64` の項目で受け取る。行が無ければ 0。`int64` に収まらない合計はエラーになる|
|`SumProduct(amount, quantity)`|`COALESCE(SUM(amount * quantity), 0)::NUMERIC`。丸めない。`decimal.Decimal` の項目で受け取る。行が無ければ 0|
|`InsertByColumn()`|`Create` の前の `Clauses` の中で、`VALUES` の代わりに `SELECT ... FROM UNNEST(...)` を書き、列ごとに 1 つの配列を渡す。列の型は `uuid`・`smallint`・`bigint`・`numeric`・`timestamp with time zone` で、ほかの型はエラーになる|
|`JoinLateral(rows, alias)`|`Clauses` の中の `INNER JOIN LATERAL (rows) AS alias ON TRUE`。`rows` が何も返さない行は消える|
|`Union(rows)`|`Clauses` の中の、`WHERE` の後の `UNION rows`。同じ行は、片側の中の重なりも含めて 1 つになる|
|`ValueFrom(column, rows)`|`Create` の前の `Clauses` の中で、`VALUES` の `column` の値を `(rows)` にする。行が無ければ `NULL`。2 行以上ならエラーになる|
|`ValueOrNull(column, value)`|`UpdateSimple` の中の `column = value`。`value` が nil なら `column = NULL`|

関数は、最初に使う問い合わせと一緒に足します。`ValueOrNull` のほかの、式を返す関数の中身は 1 文だけで、定数の SQL の文字列、列の引数の `RawExpr()`、
ほかの引数を渡した `field.NewUnsafeFieldRaw` を返します。SQL の文字列は受け取らず、SQL の中に表や列の名前も書きません。
列はどれも、`field.String` のような決まった型か、`field.Expr` を埋め込んで `Eq(T) field.Expr` だけを持つ interface の引数で受け取ります。
`T` は、値の型にも使う型引数です。道具が SQL の中の名前に気づくのは、表の名前が付いているときだけです。
SQL の中の文字列は、`'pending'` のような、英小文字と `_` だけの定数にします。
その文字列を使う側から受け取るときは、このパッケージの `inlined` 型の引数にし、`"? = '"+string(value)+"'"` と書きます。
合計の関数は `field.Field` を返します。合計に使える SQL と列の型は、道具の中に並べてあります。
句を返す関数は、このパッケージの型を返します。その型と、中に書ける文字列、呼べる GORM のメソッドも、道具の中に並べてあります。
GORM は、ふつうのスライスを要素ごとの引数に開くので、一覧はこのパッケージの `array` 型に変えて渡します。
このパッケージには、このシステムの表・列・業務の語を書きません。関数の試験は、`sample.Find`（合計なら `sample.Pick`、代入なら `sample.Update`、結合なら `sample.Next`、2 つの問い合わせを合わせるなら `sample.Unite`、登録する値を選ぶなら `sample.InsertFrom`、列ごとに送るなら `sample.InsertColumns`）の引数に関数をそのまま書いて、
`daoexpr/internal/sample` の表で行います。その関数を使う問い合わせの試験は、本物の表で行います。

### PostgreSQL の構文を DAO で書き換える

固定の SQL は最後の手段です。まず、書きたい構文を次の表で探します。次に、書き換えても、行・重なり・順序・すべてのロックが
変わらないことを確かめます。それぞれの形の決まりは [dao](#dao) に在ります。

|構文|書き換え|
|---|---|
|どの行が当たるかを決めるだけの `WITH`|`Columns(key).In(...)` の副問い合わせか、外側の行と結ぶ条件を持つ `gen.Exists` の副問い合わせ。副問い合わせの順序は、結果の順序にならない|
|列や、重なった行が要る `WITH`|外側の行ごとに当たる行の数が前と同じなら、結合にする。当たる行の無い外側の行を残すときは `LeftJoin` を使い、結合する表の条件は結合の中に書く|
|更新や削除をする行を選ぶ `WITH`|`UpdateSimple` か `Delete` の `Where` に書く、同じ `In`。元の順序・件数の上限・行のロックは、外側の行の列を使わない副問い合わせの中に書く。その順序が決めるのは、どの行を選んで先にロックするかで、書き込みの順序ではない。元に無いロックは足さない|
|`INNER JOIN LATERAL ... ON TRUE`|`Clauses(daoexpr.JoinLateral(rows, alias))`。読むときだけ、行のロックなしで使う。当たる行の無い外側の行は消えるので、`LEFT JOIN LATERAL` の代わりにはならない|
|組ごとに最初の行を読む `DISTINCT ON`|組ごとに 1 行を持つ表から、同じ条件と、同順位も決まる `Order` と、`Limit(1)` を付けた `daoexpr.JoinLateral` を使う。結果の順序は外側の問い合わせで付ける。`DISTINCT ON` は `NULL` のキーを 1 つの組にまとめるが、`=` の結合はどれにも当たらない|
|最初の行を数えるか選ぶ `DISTINCT ON`|同じ組のより前の行を探す副問い合わせを付けた `.Not(gen.Exists(...))`。両側に同じ条件を書き、組と順序の中の同順位と `NULL` を確かめる。残った行を数えるときは `Count()` を使う。組み合わせられるのは `Where`、`Join`、引数が `gen.Exists(...)` 1 件の `Not`。`Count()` を使うか、条件や順序を組み立てる関数を定義または呼び出すファイルでは、最上位の読み取りでのみこの形の `Not` を使える|
|`= ANY(list)`|`daoexpr.EqAny`。一覧が空か nil なら、どの行にも当たらない|
|`<> ALL(list)`|`daoexpr.NotEqAll`。一覧が空なら、`NULL` の行も含めてすべての行に当たるので、書き込みには使わない。道具はこれを確かめない。nil なら、どの行にも当たらない|
|`COUNT(*) FILTER (WHERE column IS NOT NULL)`|`column.Count()`|
|ほかの条件の `COUNT(*) FILTER`|その条件を `Where` に書いた別の問い合わせ。当たる行の無い組は結果に出ないので、件数を使う絞り込み・順序・件数の上限より前に、Go で 0 を補う。2 つの問い合わせは、違う行を見ることがある|
|1 つの列の `UNION`|データベースの型が同じ列を 1 つずつ選ぶ 2 つの問い合わせの `daoexpr.Union`。順序は決まらない|
|`INSERT` の 1 つの列の値にする副問い合わせ|1 行の `Create` に使う `daoexpr.ValueFrom`。行が無ければ `NULL`、2 行以上ならエラーになる|
|`UNNEST` からの `INSERT ... SELECT`|`SELECT` が返すはずの行を Go で作り、全部を 1 回の `Create` に `daoexpr.InsertByColumn` と一緒に渡す。使えるのは、それが対応する列の型だけ。`ON CONFLICT` や `RETURNING` とは使えない|
|`SET LOCAL lock_timeout`|トランザクションの中で使う、[`driver`](#driver) の `SetLocalLockTimeout` と `ResetLocalLockTimeout`。接続を設定する文は `driver` に書き、ほかには書かない|

次の構文は、書き換えではなく判断が要ります。

- `WITH RECURSIVE` と、データを変える `WITH` は、置き換える前に相談する。1 つのトランザクションの中の複数の文とは同じにならない。
  後の文は前の文が書いた物を見るし、`READ COMMITTED` では、その間にほかがコミットした物も見る。
- `MATERIALIZED` と、何度も使う集計は、速さに関わることがある。親ごとに最初の N 行を読む方法も同じ。ある部分を 1 回だけ評価することに
  結果が依存しないなら、まずそれらを使わずに書き、現実に近い量のデータで測る。PostgreSQL は、`column = (subquery)` の結合の副問い合わせを、
  1 行につき 2 回以上実行することがある。
- GORM Gen と `daoexpr` に、ウィンドウ関数は無い。
- GORM Gen の行のロックは `FOR UPDATE` と `FOR SHARE` だけ。`FOR NO KEY UPDATE` と `FOR KEY SHARE` は断る。

表に答えが無ければ、次の順に進みます。

1. 元の意味を保ち、発行 SQL の読みやすさと実行時間の要件を満たせるなら、標準の GORM Gen で書く。
2. `daoexpr` に在る関数を使う。
3. GORM か GORM Gen が公開している拡張の口を使って、小さな汎用の関数を `daoexpr` に足す。
4. 最後の手段として、[固定の SQL](#固定の-sql) を書く。

調べる所は、生成した DAO の公開された型、GORM Gen が断る句とその `WithClauseChecker`、GORM の `clause` パッケージと `StatementModifier`、
GORM と GORM Gen の公式の文書と issue です。ほかの人が `WITH` をどう書いているかは、ライブラリ `gorm-extra-clause-plugin` を見ます。
SQL を文字列で受け取るので、このリポジトリでは使いません。細かい所はバージョンで変わるので、`go.mod` のバージョンを確かめます。

書き換えると、次の所で結果が変わることがあります。それを含むデータで、両方の問い合わせを比べます。

- 空の一覧と nil の一覧
- 行を重ねる結合
- 問い合わせ全体に効いていたのに、外側の行ごとに効くようになる件数の上限・組・`DISTINCT`
- 2 つに分けた問い合わせの片方だけに要る条件
- 行が無い場合と、`NULL` を持つ行がある場合

### 固定の SQL

SQL を手で書くのは、上の形の DAO で書けない文と、DAO にすると保ちたいもの（使う索引など）が変わる文だけです。`driver.Gorm` から始め、
操作の全体を 1 つの式で書き、次の 3 つのどれかで終えます。

|結果|形|
|---|---|
|何行でも|`.Raw(sql, args...).Scan(&rows)`|
|1 行、または無し（`RETURNING` を含む）|`.Raw(sql, args...).Take(&row)`|
|行を返さない|`.Exec(sql, args...)`|

```go
const countByScopeSQL = `SELECT count(*) FROM idempotency_keys WHERE scope = ANY($1)`

err := driver.Gorm(driver.WithQueryName(ctx, "idempotency.count_by_scope"), s.db).Raw(countByScopeSQL, scopes).Scan(&n).Error
```

- `Error` をその場で読むか、結果を `:=` で新しい変数に入れて、その `Error` と `RowsAffected` だけを読む。先に `Error` を
  読む。`RowsAffected` に意味があるのは、`Error` が nil のときだけのため。検査が見るのはファイルの中の順番で、分岐までは追わない。
- `Scan` は、行が無くてもエラーを返さず、受け取る変数も変えない。区別が要るときは `RowsAffected` を見る。`Take` は
  `gorm.ErrRecordNotFound` を返すが、`LIMIT 1` は足さない。2 行以上になり得る文では、SQL の中で絞る。
- `Take` で列を 1 つだけ受け取るときは、`int64` や `string` などの組み込みの型か構造体で受け、自分の型へは後で変換する。
  `type ID int64` のような型では、GORM が行を読めずに失敗する。
- SQL は、パッケージの文字列の定数にして、名前で渡す。引数の番号は `$1` から付け、同じ番号を何度使ってもよい。`?`・`@`・`;`・`--`・`/*`・
  `$$`・バックスラッシュは、文字列の中でも書けない。要る値は引数で渡す。
- 引数は `args...` で展開せず、1 つずつ渡す。型が interface のものと、GORM・pgx の型、`sql.Named` は渡せない。一覧は `= ANY($1)` のように 1 つの引数で渡す。
- 文と、それを送る関数の組ごとに、コードの隣の `fixed_sql.yaml` に 1 行書く。台帳とコードが合わないとき、どこかの 2 つの行の名前が同じとき、試験が同じパッケージに
  無いときは、検査が失敗する。試験がその文を実行するかまでは見ないので、実際の DB で実行し、結果を確かめる試験を書く。試験のファイルの
  SQL は台帳に書かない。
- 台帳のすべての文を、マイグレーション済みの DB で、実行せずに PREPARE する試験がある。無い表や列、合わない型があるとき、返す列が受ける構造体と
  合わないときに失敗する。引数の Go の型と、返る行は確かめないので、文ごとの試験は引き続き要る。

```yaml
- name: idempotency.count_by_scope # WithQueryName に渡す名前
  sql: countByScopeSQL             # 定数の名前
  function: store.CountByScope     # 送る関数。メソッドなら型の名前も付ける
  owner: idempotency               # 持ち主の機能
  purpose: DAO で書けない理由
  test: Test_store_CountByScope
```

## driver

`driver` は **DB 接続とトランザクション管理を提供する最下位レイヤー**です。

主な機能

- DatabaseDriver 抽象
- DB 接続プール管理
- トランザクション管理（tx.Manager）
- pgx で SQL を実行するための最小のインターフェース（DBTX）
- pgx クエリトレーサーによる SQL ログ / トレース（後述）

重要: **トランザクション境界は Usecase 層が管理する**

詳細は以下を参照してください。

[driver ディレクトリの README](driver/README.ja.md)

## SQL ログ / トレース（pgx クエリトレーサー）

SQL のログとトレースは、専用のラッパー層ではなく **pgx の接続レベル**（`ConnConfig.Tracer`）で
`driver.NewQueryTracer` により結線します。Repository / QueryService は `driver.Gorm(ctx, db)` で
driver を直接利用し、計装は透過的で、トランザクション内のクエリも対象になります。

```mermaid
flowchart TB
    Repo["Repository / QueryService"] --> Driver["driver (ConnConfig.Tracer)"] --> DB["PostgreSQL"]
```

クエリトレーサーは OpenTelemetry span（semconv の DB 属性付き）のために `otelpgx` を埋め込み、
クエリログを出力します：**正常終了は Info（latency 付き）、スローは Warn、失敗は Error**。

主な機能

- クエリごとの OpenTelemetry span（`otelpgx` 経由、batch / copy も対象）
- 正常終了時の Info ログ（latency 付き）
- クエリ失敗時のエラーログ（`span.RecordError` に加えて）。エラーの文は [`pgerror.SafeError`](pgerror/README.ja.md) で組み直す
- スロークエリ警告ログ（しきい値: `DB_SLOW_QUERY_WARN_THRESHOLD`）
- クエリログの引数の数の省略（`OBS_MASKED_DB_QUERY_ARGS`）

## PostgreSQL エラー正規化

`pgerror` は **PostgreSQL 固有エラーをアプリケーションエラーへ変換するレイヤー**です。

Repository / QueryService は

```go
pgerror.NormalizeError(err)
```

を利用して DB エラーを正規化します。

主な変換

```mermaid
flowchart TB
    A["gorm.ErrRecordNotFound"] -->|→| B["ErrNotFound"]
    C["unique violation"] -->|→| D["ErrConflict"]
    E["connection error"] -->|→| F["ErrUnavailable"]
    G["others"] -->|→| H["ErrInternal"]
```

詳細は以下を参照してください。

[pgerror ディレクトリの README](pgerror/README.ja.md)

## metrics

`metrics` は **pgxpool コネクションプールの統計情報と、クエリ単位の duration / error を Prometheus メトリクスとして公開する**パッケージです。

Gauge（接続数）と Counter（取得回数・破棄回数等）を提供します。

詳細は以下を参照してください。

[metrics ディレクトリの README](metrics/README.ja.md)

## system_cqrs

`system_cqrs` は **システム運用向けの DB クエリ**（ヘルスチェック等）を提供する層です。

Repository / QueryService とは異なり、ビジネスドメインに属さない運用・監視目的のクエリを担当します。

詳細は以下を参照してください。

[system_cqrs ディレクトリの README](system_cqrs/README.ja.md)

## command_service

`command_service` は **CommandService** を実装します。QueryService の書き込み側の対称物で、
インターフェースは QueryService と並んで Usecase 層に、実装はここに置きます。集約ごとの保存へ分解
できない書き込み —— 集約を跨いで原子的でなければならないか、対象行が述語でしか名指しできないため ——
のために予約されています
（[ADR-0034 (lightweight-cqrs)](../../../docs/adr/0034-lightweight-cqrs.md) /
[ADR-0036 (commandservice-atomicity-criterion)](../../../docs/adr/0036-commandservice-atomicity-criterion.md) /
[ADR-0037 (predicate-defined-set-writes-on-commandservice)](../../../docs/adr/0037-predicate-defined-set-writes-on-commandservice.md)）。
書き込み順序は
[ADR-0039 (ordered-pessimistic-row-locks)](../../../docs/adr/0039-ordered-pessimistic-row-locks.md) に従います。

<!-- sample-api:replace-begin -->
このカテゴリには 3 つの実装があり、初めの 2 つによって基準が読み取れるようになっています。対象行を
identity で名指しできる書き込みはロックできるため Repository 呼び出しで構成した usecase へ分解でき、
購入の経路が CommandService を使わないのはこの理由です。

`command_service/product` は商品が廃番になったとき代償のクーポンを発行します。受給者はカート行に
対する述語で決まり、書き込みの前に列挙できず、件数にも上限がありません。それとは独立に、この発行は
商品自身の書き込みとコミットを共にしなければなりません。
[ADR-0036 (commandservice-atomicity-criterion)](../../../docs/adr/0036-commandservice-atomicity-criterion.md)
の分岐 3a の実例です。

`command_service/coupon` は退会していない全ユーザーへ 1 枚ずつクーポンを発行します。書き込むのは
`coupons` だけなので、原子性を理由にここへ来るわけではありません。受給者は同じく述語でしか決まらず、
分解できない理由はそれだけです。
[ADR-0037 (predicate-defined-set-writes-on-commandservice)](../../../docs/adr/0037-predicate-defined-set-writes-on-commandservice.md)
の分岐 3b の実例です。
**この 2 つを併せて読んでください。** このカテゴリは「集約を跨ぐ書き込み」ではなく、2 つ目の実装が
それを示しています。どちらも同じ関数 `InsertCoupons` で書き込みます。書き込む表も列も同じである以上、
発行の事由ごとに文を複製すると、次に列が足されたとき片方が取り残されます。

どちらのメソッドも、共有する列は渡された素のパラメータではなく、直前に組み立てた検証済みの集約から
取ります。パラメータを集約の不変条件を満たすものへ変えたのはコンストラクタなので、そこから列を読み戻せば、
書き込む値と検証した値が「同じもの」であり続けます。乖離しうる 2 つの写しにはなりません。

どちらのメソッドも、パラメータは決定済みの集約ではなく発行条件です。受給者を読むまで集約が存在し
得ないためです。この形が守る規則は変わりません —— 各メソッドは受給者を読んでから、すべての行を
Domain のコンストラクタ経由で組み立てるため、集約の不変条件を満たさない行はデータベースに届きません。
往復は 2 回のままで、クーポンの件数に応じて増えません。

`command_service/user` は、退会したユーザーを、それを参照する行と一緒に物理削除します。1 人のユーザーは
クーポンと受け取り記録を何件でも持て、どの行を消すかは持ち主でしか決まらないため、集合として消します
（分岐 3b）。行を組み立てないので、集約ではなくユーザーの ID を受け取ります。
<!-- sample-api:replace-with -->
<!-- = 基準を満たす書き込みが現れるまで、このカテゴリに実装はありません。 -->
<!-- sample-api:replace-end -->

CommandService は `ctx` で渡されたトランザクション上で書き込みを実行し（自前では開かない。境界は
Usecase が所有し、冪等キーを持つ HTTP リクエストから始まる書き込みでは `idempotency.Run` の内側に
入る）、outbox イベントは発行しません（Usecase の責務で
`system_cqrs` カテゴリ）。メソッドは決定済みの Domain 集約を受け取り、DB のエラーは
`pgerror.NormalizeError` で正規化します。

**行を足すか更新するメソッドでの、「決定済みの集約を受け取る」の例外は 1 つだけです。** 書き込む行が
上限の無い述語で決まるとき、どの集約を組み立てるかを読むまで集約は存在し得ません。そこでメソッドは代わりに
発行条件を受け取り、読んだ後にすべての集約を Domain のコンストラクタ経由で組み立てます。この形の規則が
守るのは、検証されていない行がデータベースに届かないことで、それを保つのはコンストラクタの呼び出しです。
集約を受け取るのは、そのための普段の方法であって、守る性質そのものではありません。行を identity で名指し
できるメソッドは当たりません。Repository 呼び出しへ分解でき、このパッケージには来ません。

**ここに置いてよいもの。** 集約を読み込んで保存する形では表現できない書き込みだけです。相対更新、
集合演算、ロックを取らずに原子性を得る操作。読んで変更して保存できるものは Repository に属します。
この線引きが無いと、このパッケージは「SQL を直接書きたいときの置き場」になります。

**条件は導出であって独立の著作ではない。** ここで SQL に書くガードは、既に存在するドメインの不変条件を
言い換えたものでなければなりません。相対更新の文の中のガードはドメインが既に検査した条件を言い換えたもので、返す
sentinel も同じものです。つまり下流であり、ドメインの規則が変わればこちらも変わりますが、逆はありません。
1 つの規則を独立に 2 度書くと、片方だけが動いた瞬間に黙って乖離します。
[ADR-0034 (lightweight-cqrs)](../../../docs/adr/0034-lightweight-cqrs.md) § Derivation を参照。

## testkit

`testkit` は **RDB を利用するテストのためのユーティリティ**です。

主な機能

- テスト用 DB 初期化
- 共有テスト DB ドライバの提供
- トランザクション内テスト（自動 rollback）

テスト特性

- 実DB
- トランザクション rollback
- 並列実行（Tx は直列）

詳細は以下を参照してください。

[testkit ディレクトリの README](testkit/README.ja.md)

## 設計方針

この RDB サブシステムは次の設計原則に基づいています。

### 1. DB 実装の隠蔽

Domain / Usecase は

- sql
- pgx
- sql.DB

などの DB 実装に依存しません。

### 2. 責務分離（Repository / QueryService）

- 書き込み / 永続化 → Repository
- 検索 / 読み取り   → QueryService

### 3. トランザクション境界の集中管理

Usecase が Tx を管理し、Infra は Tx を開始しません。

### 4. DB エラーの正規化

PostgreSQL 固有エラーは`pgerror`でアプリケーション共通エラーへ変換します。

### 5. SQL 型安全

データアクセスはすべて、DAO か、検査が台帳と照らし合わせる[固定の SQL](#固定の-sql) を使います。

### 6. 可観測性

SQL 実行トレースは driver の接続層に結線した pgx クエリトレーサー（`otelpgx` の span）が提供し、
ログは正常終了（Info・latency 付き）・スロー（Warn）・失敗（Error）で出力します。

### 7. テスト戦略（Integration 前提）

Repository / QueryService / CommandService テストは

実DB + rollback

で実行します。

`testkit`を利用して安全に実現します。

各 Repository / QueryService テストが検証する観点:

- SQL 実行経路 — メソッドが dispatch する各クエリ / 分岐
- DAO が返すすべてのエラーへの `pgerror.NormalizeError` 適用（生 `pg` / 接続エラー → `apperror`）
- row → entity 変換（カラム → フィールド対応、NULL 処理）

CommandService テストは加えて次を検証します:

<!-- sample-api:replace-begin -->
- 触れた全テーブルへの atomic な書き込み効果（例: 在庫の減算、purchase / detail 行の挿入、
  業務コードから解決された `status_id`）を書き込み後の `SELECT` で確認する
<!-- sample-api:replace-with -->
<!-- = - 触れた全テーブルへの atomic な書き込み効果（業務コードから解決された id を含む）を -->
<!-- =   書き込み後の `SELECT` で確認する -->
<!-- sample-api:replace-end -->
- fail-closed のガード（例: 防御的な `WHERE quantity >= :qty` → 0 行 → `ErrConflict`）を、
  ドメイン検査は通るが DB 述語が弾くよう stale なロック値を使って確認する
- 制約違反の正規化（`pgerror.NormalizeError`: FK `23503` → `ErrInvalidArgument`、
  unique `23505` → `ErrConflict`）

並行 / ロック競合は既定の `testkit` ヘルパでは再現できません: `WithinTx` はトランザクションを直列化します（最後に rollback する単一 tx）。真に並行なコネクションでしか発火しない分岐 — 例: `Claim` の `lock_timeout` `55P03`（lock_not_available）— は、独立した `TransactionManager.Do` を 2 本（2 コネクション / トランザクション）走らせ、片方が行ロックを保持しもう片方をタイムアウトさせる専用の統合テストが要ります。

#### カバレッジ例外（到達不能な防御分岐）

ドメインの値は `pkg/safecast` を通して、生成したモデルの列の幅へ絞り込むため、各書き込み箇所には
`if err != nil` が付きます。ドメインが範囲を保証している以上、呼び出し側からこの分岐へは到達
できません。範囲チェック本体は `pkg/safecast` にあり全分岐がテスト済みで、呼び出し側に残るのは
エラープラミングだけなので、[`testing-conventions.md` §9](../../../docs/testing-conventions.md)
に従い作為的なテストで色を付けるのではなくここに記録します。

<!-- sample-api:replace-begin -->
|ファイル|関数|未被覆の分岐|到達不能な理由|
|---|---|---|---|
|`repository/product/product_repository.go`|`Create`|`safecast.IntToInt32(p.Quantity())` のエラー|`product` が `quantity` を `[0, math.MaxInt32]` に検証済み|
|`repository/product/product_repository.go`|`Create`|`safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())` のエラー|`product` が閾値を `[0, math.MaxInt32]` に検証済み|
|`repository/product/product_repository.go`|`Update`|`safecast.IntToInt32(p.Quantity())` のエラー|同上|
|`repository/product/product_repository.go`|`Update`|`safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())` のエラー|同上|
|`repository/product/product_repository.go`|`UpdateStock`|`safecast.IntToInt32(p.Quantity())` のエラー|同上|
|`repository/product/product_repository.go`|`insertImages`|`safecast.IntToInt16(img.DisplaySort())` のエラー|`product` が `displaySort` を `[1, math.MaxInt16]` に検証済み|
|`repository/product/product_repository.go`|`syncImages`|`safecast.IntToInt16(img.DisplaySort())` のエラー|同上|
|`repository/cart/cart_repository.go`|`Create`|`safecast.IntToInt32(item.Quantity())` のエラー|`cart` が各明細の `quantity` を `[1, 99]` に検証済み|
|`repository/cart/cart_repository.go`|`Update`|`safecast.IntToInt32(item.Quantity())` のエラー|同上|
|`repository/campaign/campaign_repository.go`|`Create`|`c.PerUserLimit()` / `c.IssuedCount()` の `safecast.IntToInt32` のエラー|`campaign` がどちらも `totalLimit` 以下に保ち、`totalLimit` の変換が先に失敗する|
|`repository/coupon/coupon_repository.go`|`Create`|`safecast.IntToInt16(...Kind().Code())` のエラー|`DiscountKind` / `ScopeKind` は決まった値だけの集合で、コードは 1 桁|
|`command_service/product/product_discontinue_command_service.go`|`IssueDiscontinuationCoupons`|`uuid.New()` のエラー|`crypto/rand` が失敗したときだけ|
|`command_service/coupon/coupon_bulk_issue_command_service.go`|`IssuePromotionalCoupons`|`uuid.New()` のエラー|`crypto/rand` が失敗したときだけ|
|`command_service/coupon/insert_coupons.go`|`InsertCoupons`|`safecast.IntToInt16(...Kind().Code())` のエラー|`DiscountKind` / `ScopeKind` は決まった値だけの集合で、コードは 1 桁|
<!-- sample-api:replace-with -->
<!-- = |ファイル|関数|未被覆の分岐|到達不能な理由| -->
<!-- = |---|---|---|---| -->
<!-- = |（まだ記録なし）|||| -->
<!-- sample-api:replace-end -->

そうした呼び出し箇所の `version` 変換は例外ではありません。ドメインが課すのは `version >= 1` だけで
<!-- sample-api:replace-begin -->
範囲外の version は到達可能なため、テストで被覆しています。purchase の `statusCode` / 明細数量の
変換も同様です。
<!-- sample-api:replace-with -->
<!-- = 範囲外の version は到達可能なため、テストで被覆しています。ドメイン型が列より狭い範囲しか許さない -->
<!-- = 変換も同様です。 -->
<!-- sample-api:replace-end -->
