# testauth

通常 MW で設定される認証情報を、テストコード内で設定するためのユーティリティを提供します。

## 使い方

テストで内部 UserID をどう決めたいかで、関数を選びます。

|関数|内部 UserID|
|---|---|
|`MakeAvailableAuthn`|subject から決まる。subject がゼロ値でない UUID なら解決済み、UUID でなければ未解決|
|`MakeResolvedAuthn`|subject によらず、常に渡した `userID` になる|

どちらも、subject が空白だけのときはテストが失敗します。

### MakeAvailableAuthn

```go
  ctx := context.Background()
  ctx = testauth.MakeAvailableAuthn(ctx, t, userID.String()) // ここで認証情報を設定
  ctrl := gomock.NewController(t)
```

subject は内部 UserID を兼ねます。UUID として解釈できる場合は返される `Authn` の UserID が解決済みになり、そうでない場合は未解決のままです（「認証済みだが内部ユーザー未解決」の経路はこれで作ります）。ゼロ値 UUID の subject は `auth.Authn` が解決を拒否する（`ErrUserIDZero`）ため、テストが失敗します。

### MakeResolvedAuthn

```go
  ctx := testauth.MakeResolvedAuthn(context.Background(), t, "subject", userID)
```

usecase に渡る内部 UserID を確かめるときや、UUID でない subject と解決済みのユーザーを同時に使いたいときに使います。ゼロ値の `userID` は、テストが失敗します。
