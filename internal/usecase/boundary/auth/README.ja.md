# auth

> このファイルは canonical な [README.md](README.md) の日本語訳です。直接編集せず、更新は README.md 側から反映してください。

認証に関するインターフェースと値オブジェクトを提供します。

## Credential の詳細

`Credential` は、受信した認証情報をスキームに依存しない形で表現します。

- `Scheme()` — 認証スキームを返します（例: `"Bearer"`。`SchemeBearer` を参照）
- `Token()` — トークンを返します

## Authn の詳細

アイデンティティの中核は Subject（token `sub`）・Issuer（token の発行者）・UserID（内部ユーザー ID）です。

- `Subject()` — 認証された subject（token `sub`）を返します
- `WithUserID()` — 内部 UserID を解決した複製を返します（アイデンティティ解決は認証とは分離されます）。ゼロ値 UUID の場合は `ErrUserIDZero` を返します
- `HasUserID()` — 内部 UserID が解決済みかどうかを返します
- `UserID()` — 内部ユーザーの UUID を返します（未解決の場合は `ErrUserIDUnresolved`）
- `Issuer()` — token の発行者を返します（例: `"mock"`、IdP の issuer）
- `Scopes()` — スコープ一覧を返します（任意）
- `Claims()` — クレームのマップを返します（任意。認可 / UI 制御用）

`New()` は、UserID が**未解決**の状態で認証結果（subject + issuer）を生成します。内部ユーザーの解決は別の関心事（`IdentityResolver`）であり、`WithUserID()` を通じて適用されます。

`WithUserID()` はゼロ値 UUID を拒否するため、解決済みの UserID は非ゼロであることが保証されます。ゼロ値はどのユーザーも指さず、これを通すと「呼出元 ID を保存済みデータと突き合わせる」消費側（とりわけ所有権判定）が各自でゼロ値を弾く責務を負うことになります。

## IdentityResolver の詳細

`IdentityResolver` は、認証済みの外部アイデンティティ（`Issuer` + `Subject`）を内部ユーザーへ解決し、UserID を解決した `Authn` の複製を返します。

- `Resolve(ctx, *Authn) (*Authn, error)` — `Issuer` + `Subject` でアイデンティティを検索し、`WithUserID()` を適用した `Authn` を返します
- 該当するアイデンティティが無い場合は `ErrIdentityNotFound`、解決したユーザーが利用不可（例: 論理削除済み）の場合は `ErrUserUnavailable`（いずれも fail-closed）
- 認証成功後に適用されるため、トークン検証の関心事（`Authenticator`）はユーザー検索から独立したままになります

## SubjectFinder の詳細

`SubjectFinder` は逆向きで、内部ユーザーから、結び付いた subject を引きます。仕組みの側が subject をキーにしていて、呼び出し側が内部ユーザーしか知らないとき（ユーザーの stream の購読の権利を失効させるときなど）に usecase が使います。

- `FindSubjectsByUserID(ctx, uuid.UUID) ([]string, error)` — すべての issuer の subject を重複なしで返す。結び付きが無ければ空
- ユーザーが利用可能かどうかは見ないので、退会の後も答える

## エラー

|エラー|説明|
|---|---|
|`ErrUnauthenticatedSubjectMissing`|Subject が空（`apperror.ErrUnauthenticated` をラップ）|
|`ErrUserIDUnresolved`|内部 UserID が未解決（`apperror.ErrUnauthenticated` をラップ）|
|`ErrUserIDZero`|`WithUserID()` にゼロ値 UUID が渡された（`apperror.ErrUnauthenticated` をラップ）|
|`ErrTokenMissing`|トークンが空（`apperror.ErrUnauthenticated` をラップ）|
|`ErrIdentityNotFound`|issuer + subject に一致する内部ユーザーが存在しない（`apperror.ErrUnauthenticated` をラップ）|
|`ErrUserUnavailable`|解決したユーザーが利用不可（例: 論理削除済み）（`apperror.ErrUnauthenticated` をラップ）|

## 設計意図

- 「認証済み」の状態を型で表現する
- トークンのパースロジックは外側の層（Infrastructure）へ押し出す
- 認証（subject/issuer の抽出）と内部ユーザーの解決（`IdentityResolver` / `WithUserID`）を分離する
- 「解決済み UserID は非ゼロ」という不変条件を、消費側ごとではなく値を生成する境界で保証する

## 実装

`internal/infrastructure/auth/` が、`Credential` から `Authn` を生成する `Authenticator` インターフェースの環境別実装を提供します。既定の `IdentityResolver`（`internal/infrastructure/auth/identity/`）は UserID を未解決のまま通す passthrough で、内部ユーザーの解決はプロジェクト固有の実装を差し替えて提供します。
