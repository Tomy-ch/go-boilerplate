# Product — Domain Spec

> 公開商品一覧と同じ検索条件による一致件数取得の read source、および商品作成・部分更新・在庫増減の
> write target となる商品集約の spec。分類は `StatusRef` / `CategoryRef`（ID と名称の組）で保持し、
> 名称は作成・更新時に usecase が別集約（商品ステータス / 商品カテゴリのマスタ）から解決して埋める。

## Overview

商品集約は、商品の基本情報（名称・説明・価格・在庫）と分類の参照（`StatusRef` / `CategoryRef`。いずれも ID と名称の組）、および公開日時を保持するドメインエンティティ。`price` はサブセント精度を保持する価格スケール（Decimal）の値オブジェクト `money.Price` で保持する（非負であることと決済スケールの整数へ落とせることは VO が担保。2 スケールモデルは ADR-0041 (two-scale-quantity-model)）。生成時に必須・長さの不変条件を検証し、違反する `Product` は構築できない。

一覧取得と一致件数取得は、同じ意味の検索条件を適用する read-only な集約読み取りである。すべて products 自身の列への操作のため QueryService ではなく domain `product.Repository` に委譲する（ADR-0034 (lightweight-cqrs) / `docs/rules.md` の Repository 境界に準拠）。検索条件は再利用可能な domain 概念へ昇格させず、各 Repository 操作の引数型が必要な項目だけを保持する。一覧だけが keyset ページネーションと並び順を持ち、件数取得はページング条件を持たない。

**公開状態は検索条件ではなく取得メソッドの選択で表す。** 公開済みのみを返す `FindPublishedList` / `CountPublished` / `FindPublishedByID` と、公開状態を問わない `FindAllList` / `CountAll` / `FindByID` が対になっており、`SearchFilter` に可視範囲は含まれない。絞り込みの条件は対になるメソッドどうしで逐語的に同一に保ち、母集団の差が公開状態だけであることを保証する。

**keyset の軸は可視範囲によって変わる。** 公開済みのみの一覧は `(publishedAt, id)`、未公開を含む一覧は `(createdAt, id)` である。未公開の商品は `publishedAt` を持たないため、公開日時を並び順の第 1 キーにできない。

不透明カーソル（cursor）の符号化・復号は usecase 層の責務であり、domain の Repository は keyset 境界を primitive（`AfterPublishedAt` / `AfterCreatedAt` と `AfterID`）で受け取る。

## Entity

```yaml
package: internal/domain/product
struct: Product
fields:
  - name: id
    type: uuid.UUID
    required: true          # IsNil の場合は ErrInvalidID
  - name: name
    type: string
    required: true
    min_length: 1
    max_length: 255         # 違反時 ErrInvalidName
  - name: description
    type: "*string"
    required: false         # nil 許容（説明未設定）
  - name: price
    type: money.Price       # 価格スケール（サブセント可の Decimal）を内包する VO。DB は無指定 NUMERIC
    required: true          # 非負と決済スケールへの変換可能性は money.NewPrice が担保
                            # （負値は money.ErrNegativePrice / 幅超過は money.ErrPriceOutOfRange）
  - name: quantity
    type: int
    required: true
    min: 0                  # 範囲外（負数 / 32bit 整数幅の上限超過）は ErrInvalidQuantity
    max: 2147483647         # 在庫は 32bit 整数幅で表現する
  - name: stockWarningThreshold
    type: "*int"
    required: false         # nil 許容。非 nil の場合のみ 0 以上を検証（ErrInvalidStockWarningThreshold）
    min: 0
  - name: status
    type: StatusRef         # ID と名称の組。ID が nil の場合は ErrInvalidStatusID
    required: true
  - name: category
    type: CategoryRef       # ID と名称の組。ID が nil の場合は ErrInvalidCategoryID
    required: true
  - name: publishedAt
    type: "*time.Time"
    required: false         # nil 許容（未公開）。一覧取得は published_at 非 NULL のみを返すため一覧経由では常に非 nil
  - name: discontinuedAt
    type: "*time.Time"
    required: false         # nil 許容（廃番でない）。廃番は取り消せず、設定後に nil へ戻らない
  - name: images
    type: "[]Image"
    required: false         # 空許容（画像未設定）。表示順の昇順で保持し、構築時に並べ替える
  - name: createdAt
    type: time.Time
    required: true          # ゼロ値は ErrInvalidCreatedAt。未公開を含む一覧の keyset 第 1 キー
  - name: version
    type: int
    required: true          # initialVersion(=1) 未満は ErrInvalidVersion。生成時は initialVersion から始まる
```

> `version` は監査列ではなく並行制御のトークンであり、API 契約（`ProductResponse` / `ProductPatchRequest`）に
> 露出して部分更新の前提条件として往復するため、エンティティが保持する。
> `createdAt` は未公開を含む一覧の keyset 第 1 キーであり、その境界はエンティティから取り出す必要があるため
> 保持する。`updatedAt`（監査列）は本 read model のドメイン不変条件に不要なため保持しない。
> `createdAt` は不変であり、更新の入力である `Attributes` ではなく `New` / `Reconstruct` の引数として受け取る
> （`version` と同じ位置づけ）。
> DB カラム `published_at` は NULL 許容で、未公開商品を作成できる。公開済み限定のクエリは
> `published_at IS NOT NULL` で絞り込むため、その経路で再構築されるエンティティの `publishedAt` は常に値を持つ。

### Image（子エンティティ）

```yaml
package: internal/domain/product
struct: Image
fields:
  - name: id
    type: uuid.UUID
    required: true          # IsNil の場合は ErrInvalidID。採番は usecase が行う
                            # 更新をまたいで同じ画像を指す同一性。Update の同期はこの id を鍵にする
  - name: imagePath
    type: string
    required: true          # 空文字は ErrInvalidImagePath。無検証で保持（サニタイズは表示側の責務）
  - name: displaySort
    type: int
    required: true
    min: 1                  # 範囲外は ErrInvalidImageDisplaySort
    max: 32767              # 表示順は 16bit 整数幅で表現する
```

> `NewImage` は組み立てのみを行い検証しない。表示順の重複は兄弟を見なければ判定できず、
> 子 1 件では答えが出ないため、不変条件は集約の入口（`validateImages`）が集合として検証する。
>
> このサンプルでは `product_images` に `deleted_at` を持たせ、差し替えられた画像を論理削除として残している。
> 論理削除か物理削除か、`deleted_at` か `is_deleted` かといった選択は本 boilerplate が規定するものではない。

## Cross-field Invariants

- `discontinuedAt != nil` ならば `publishedAt == nil`（違反は `ErrDiscontinuedCannotBePublished` → 422、
  `details` に `publishedAt`）。廃番は商品が売られなくなったことを表すため、廃番でありながら公開されて
  いる状態は存在しない。`New` / `Reconstruct` / `Update` が共有する検証ゲートで課す。
  違反したフィールドとして `publishedAt` を報告するのは、廃番が取り消せず解消できるのが公開日時の側
  だけだからである。「廃番」の定義は `IsDiscontinued` が持つ（`IsPublished` と同じく値に対する形でも公開する）。

- 廃番は取り消せない。`discontinuedAt` が非 nil の商品を nil へ戻す更新は `ErrDiscontinuationIrreversible`
  → 422（`details` に `discontinuedAt`）。属性の一括置換は現在値を見ないため、この 1 つだけは
  レシーバの現在値と引数を突き合わせる形で `Update` が課す（`EnsureVersion` と同じ形）。
  未廃番から廃番への向きは拒まない。その向きの検証は `Discontinue` が持つ。

- `len(images) <= maxImages`（`maxImages = 20`。超過は `ErrTooManyImages` → 422）。
  `New` / `Reconstruct` / `Update` が共有する検証ゲートで課す。保存済みデータのための緩和経路はない
  （`internal/domain/README.md` の Aggregate Design / Why validate here）。
  DB 側のトリガによる多重防御は採らない。業務語彙で名前を持つ条件はドメインが述語として持ち、SQL は
  それを実行してよいが著作してはならない（`docs/rules.md` の Domain Layer Constraints /
  `internal/domain/README.md` の Query and Aggregate）。
  保存済みの違反行はロード時のエラーとして表面化する。
  `maxImages` は sample の placeholder で、実要件が立った時点で改める。

## Behavior Methods

```yaml
- name: Update
  signature: Update(attrs Attributes) error
  behavior: |
    商品属性を更新する。生成・再構築と同じ Attributes を受け取る。渡す値は部分更新を解決した後の
    確定値であり、据え置く属性には現在値が入る
    （未送信と null 明示の区別は usecase が解決する。domain は 3 状態を知らない）。
    生成時と同一の不変条件を課し、違反時はエンティティを変更せず ErrValidation 系（422）を返す。
    version はここでは進めない（採番は Repository.Update の条件付き UPDATE が行う）。

- name: AdjustStock
  signature: AdjustStock(delta int) error
  behavior: |
    在庫数を delta の分だけ増減する（正で補充、負で差し引き）。
    増減後の在庫が保持できる範囲（0 以上、32bit 整数幅の上限以下）を外れる場合は、
    エンティティを変更せず ErrInvalidQuantity（422）を返す。生成・更新と同一の検証を共有する。
    version はここでは進めない（採番は Repository.UpdateStock の条件付き UPDATE が行う）。
    在庫の増減は取得から更新までを直列化したうえで行う前提であり、直列化は Repository.LockByID が担う。

- name: PrimaryImage
  signature: PrimaryImage() (Image, bool)
  behavior: |
    商品を 1 枚で表すときに使う代表画像と、それを持つかどうかを返す。
    表示順の先頭を代表とする（出品者が並べた順の先頭がその商品を最もよく表す、という業務上の取り決め）。
    画像を持たない商品は代表画像を持たないため false を返す。
    表示順の昇順は生成・再構築の時点で確定しているため、ここでは並べ替えを行わない。

- name: EnsureVersion
  signature: EnsureVersion(expected int) error
  behavior: |
    更新要求が指すバージョンが現在のバージョンと一致することを確認し、不一致なら ErrVersionConflict（409）を返す。
    読み込み後に他者が更新した状態を、書き込みに至る前に明示的な衝突として弾く。
    並行更新に対する最終的なガードは Repository.Update の条件付き UPDATE（WHERE version = ...）であり、
    本メソッドはそこへ到達する前の早期失敗を担う。
```

## Value Objects

```yaml
# price は money.Price VO（internal/domain/lexicon/money）で保持する。非負の価格スケール（サブセント可の Decimal）を
# 内包し、決済スケール（最小単位整数）への変換 policy（ToMinorUnit）を所有する。器の正確な十進量は
# pkg/decimal.Decimal（ADR-0041 (two-scale-quantity-model)）。
# 決済スケールへ落とせない大きさは構築時に拒む。変換できない単価は金額として成立せず、構築を許すと
# 変換を試みる時点まで不正が持ち越されて、その時点の呼び出し元（取得や集計）は拒否する術を持たない。
# 単価 1 件の上限は合算の溢れまでは防がないため、合算する側がそれぞれ自分の合計を守る。
# StatusRef / CategoryRef は分類の ID と名称の組を保持する VO。名称は作成・更新時に usecase が
# マスタ集約から解決して埋め、商品エンティティ自身は再解決しない。
```

## Repository Methods

```yaml
- name: FindPublishedList
  signature: FindPublishedList(ctx context.Context, params ListParams) (Products, error)
  behavior: |
    公開済み（published_at 非 NULL）の商品を (published_at, id) の keyset ページネーションで取得する。
    params.Ascending により昇順（publishedAt ASC, id ASC）／降順（publishedAt DESC, id DESC）を切り替える。
    params.CategoryID / StatusID が非 nil の場合は該当 ID で絞り込む。
    params.Keyword が非 nil の場合は name / description への部分一致（ILIKE）で絞り込む。
    params.MinPrice / MaxPrice が非 nil の場合は、それぞれ価格の包含下限／包含上限として絞り込む。
    params.MinQuantity / MaxQuantity が非 nil の場合は、それぞれ在庫数の包含下限／包含上限として絞り込む。
    params.AfterPublishedAt / AfterID が非 nil の場合、その keyset 境界より次ページ側の行のみを返す。
    取得件数は params.Limit で上限を課す（hasNext 判定のため usecase は limit+1 を渡す）。

- name: CountPublished
  signature: CountPublished(ctx context.Context, filter SearchFilter) (int64, error)
  behavior: |
    公開済み（published_at 非 NULL）の商品のうち、params に一致する件数を返す。
    CategoryID / StatusID / Keyword / 価格・在庫数の包含上下限は FindPublishedList と同じ意味で適用する。
    対象がない場合は 0 を返す。ページング境界・取得上限・並び順は受け取らない。

- name: FindAllList
  signature: FindAllList(ctx context.Context, params AllListParams) (Products, error)
  behavior: |
    公開状態を問わない商品を (created_at, id) の keyset ページネーションで取得する。
    params.Ascending により昇順（createdAt ASC, id ASC）／降順（createdAt DESC, id DESC）を切り替える。
    絞り込み条件（CategoryID / StatusID / CategoryCodes / StatusCodes / Keyword / 価格・在庫数の包含上下限）は
    FindPublishedList と逐語的に同一で、母集団の差は公開状態だけである。
    params.AfterCreatedAt / AfterID が非 nil の場合、その keyset 境界より次ページ側の行のみを返す。
    取得件数は params.Limit で上限を課す（hasNext 判定のため usecase は limit+1 を渡す）。
    並び順に公開日時を使えないのは、未公開の商品が published_at を持たないためである。

- name: CountAll
  signature: CountAll(ctx context.Context, filter SearchFilter) (int64, error)
  behavior: |
    公開状態を問わない商品のうち、filter に一致する件数を返す。
    絞り込み条件は CountPublished と逐語的に同一で、母集団の差は公開状態だけである。
    対象がない場合は 0 を返す。ページング境界・取得上限・並び順は受け取らない。

- name: FindAllLowStock
  signature: FindAllLowStock(ctx context.Context, limit int32) (Products, error)
  behavior: |
    在庫が在庫警告閾値以下（quantity <= stock_warning_threshold）まで減った商品を、
    在庫の少ない順（quantity ASC / 同数は id ASC）で最大 limit 件返す。
    在庫警告閾値が未設定（NULL）の商品は警告対象を持たないため WHERE で明示的に除外する
    （3 値論理による暗黙除外に頼らない）。
    補充の要否は公開状態に依存しないため published_at で絞らず、未公開商品も返す。
    在庫僅少の判定は FindPublishedList の公開判定と同じく SQL に閉じ、domain の述語メソッドも
    usecase / controller の分岐も置かない（ADR-0034 (lightweight-cqrs): 単一集約の自属性フィルタは Repository）。
    cursor ページングを持たない top-N で、limit の既定値適用とクランプは usecase が担う。

- name: FindPublishedByID
  signature: FindPublishedByID(ctx context.Context, id uuid.UUID) (*Product, error)
  behavior: |
    ID から公開中（published_at 非 NULL）の単一商品を取得する。
    公開述語は FindPublishedList と同一（published_at 非 NULL）で、一覧と詳細の可視範囲を一致させる。
    未存在・非公開はいずれも取得失敗を NotFound として返し、未ログイン経路へ商品の存在を秘匿する。
    可視性判断は SQL に閉じ、usecase / controller には分岐を置かない（ADR-0034 (lightweight-cqrs): 単一集約の ID fetch は Repository）。

- name: FindByID
  signature: FindByID(ctx context.Context, id uuid.UUID) (*Product, error)
  behavior: |
    ID から公開状態を問わない単一商品を取得する。未存在は NotFound を返す。
    公開日時の設定そのものを更新対象とするため、FindPublishedByID と異なり未公開商品も返す。
    admin の read-modify-write（部分更新）の read に用いる経路であり、存在秘匿は認可（403）が担う。

- name: LockByID
  signature: LockByID(ctx context.Context, id uuid.UUID) (*Product, error)
  behavior: |
    更新のために、ID から公開状態を問わない単一商品を悲観ロック（SELECT ... FOR UPDATE）して取得する。
    未存在は NotFound を返す。同一商品を対象とする他の書き込み（購入の在庫減算・在庫の増減）は、
    先行トランザクションの commit まで待たされるため、取得〜更新の read-modify-write が直列化される
    （ADR-0039 (ordered-pessimistic-row-locks): 購入と在庫補充は同じ行を同じロック規律で扱う）。
    固定参照マスタ（ステータス / カテゴリ）はロック対象に含めず、商品の行をロックした後の別の文で結合する。
    ロックを待つ間に商品のステータスやカテゴリが変わっても、変わった後の商品を返す。

- name: LockByIDs
  signature: LockByIDs(ctx context.Context, ids []uuid.UUID) (Products, error)
  behavior: |
    更新のために、ID の集合から公開状態を問わない商品群を悲観ロック（SELECT ... FOR UPDATE）して
    ID 昇順で取得する。順序を id 昇順に固定するのは、複数商品を同時にロックする処理同士が
    デッドロックしないためである（ADR-0039 (ordered-pessimistic-row-locks): ロック順序を単一の全域順序に固定する規律）。
    不存在の ID はロックできず結果に現れないため、要素数は ids より少なくなり得る（不存在の検証は
    呼び出し側の責務であり、ここでは NotFound を返さない）。
    固定参照マスタ（ステータス / カテゴリ）はロック対象に含めず、商品の行をロックした後の別の文で結合する。
    ロックを待つ間に商品のステータスやカテゴリが変わっても、変わった後の商品を返す。

- name: Create
  signature: Create(ctx context.Context, p *Product) error
  behavior: |
    商品を新規登録する。products の行に加え、保持する画像を product_images へ INSERT する。
    マスタ存在は usecase が作成前に確認し、不在は整合性異常として ErrInternal（500）に落とす（正典の 500 経路）。
    テーブルの status_id / category_id の FK 制約は多層防御の保険であり、通常経路では到達しない。

- name: Update
  signature: Update(ctx context.Context, p *Product) (int, error)
  behavior: |
    p が保持するバージョンを条件に商品を更新し（WHERE id = ... AND version = ...）、採番後のバージョンを返す。
    画像も p が保持する集合へ ID を鍵に一致させる。集合から外れた行は論理削除として残り（履歴）、集合に
    あってまだ無い行を INSERT する。同じ ID の画像はそのまま生存し続けるため、内容の差し替えは新しい ID の
    画像として表現する。生存行の (product_id, display_sort) は部分 UNIQUE のため、論理削除 → INSERT の順序が
    メソッド内部の不変条件になる。バージョンが一致しない場合は画像に触れない。
    version の加算は SQL 側（version = version + 1）で行い、採番の権威を DB に一本化する。
    条件に一致する行が無い場合は、読み込み後に他トランザクションが更新したものとして ErrVersionConflict（409）を返す
    （存在は同一トランザクション内の FindByID で確認済みのため、0 行はバージョン不一致のみを意味する）。
    この衝突は tx.Manager が透過リトライする serialization_failure（ADR-0036 (commandservice-atomicity-criterion)）と異なり、同じ内容の再送では解消しない。

- name: UpdateStock
  signature: UpdateStock(ctx context.Context, p *Product) (int, error)
  behavior: |
    p が保持するバージョンを条件に在庫数のみを更新し（WHERE id = ... AND version = ...）、採番後のバージョンを返す。
    在庫の更新でも version を進めるため、更新前のバージョンを条件とする部分更新（Update）は在庫の変化を
    上書きできず 0 行で弾かれる（悲観ロックと楽観ロックが同じ行で噛み合う）。
    LockByID で取得した行に対して呼ぶ前提であり、その経路では条件が外れることはない。
    ロックを取らずに呼ばれた場合の 0 行は ErrVersionConflict（409）として返し、在庫の上書きを防ぐ。

# SearchFilter（一覧と一致件数が共有する検索条件。ページング・並び順は持たない）
- struct: SearchFilter
  fields:
    - CategoryID *uuid.UUID    # nil=絞り込まない
    - StatusID *uuid.UUID      # nil=絞り込まない
    - Keyword *string          # nil=絞り込まない（name / description への ILIKE）
    - MinPrice *money.Price    # nil=下限なし。指定値以上を対象とする
    - MaxPrice *money.Price    # nil=上限なし。指定値以下を対象とする
    - MinQuantity *int32       # nil=下限なし。指定値以上を対象とする
    - MaxQuantity *int32       # nil=上限なし。指定値以下を対象とする

# ListParams（一覧取得の検索条件とページング・並び順条件）
- struct: ListParams
  fields:
    - SearchFilter             # 埋め込み。一致件数と共有する検索条件
    - Limit int32              # 取得件数の上限
    - Ascending bool           # true=公開日時昇順 / false=降順
    - AfterPublishedAt *time.Time  # keyset 境界（先頭ページは nil）
    - AfterID *uuid.UUID           # keyset 境界（先頭ページは nil）

# AllListParams（未公開を含む一覧取得の検索条件とページング・並び順条件）
- struct: AllListParams
  fields:
    - SearchFilter             # 埋め込み。ListParams と同一の検索条件
    - Limit int32              # 取得件数の上限
    - Ascending bool           # true=登録日時昇順 / false=降順
    - AfterCreatedAt *time.Time    # keyset 境界（先頭ページは nil）。未公開は公開日時を持たないため登録日時を用いる
    - AfterID *uuid.UUID           # keyset 境界（先頭ページは nil）
```
