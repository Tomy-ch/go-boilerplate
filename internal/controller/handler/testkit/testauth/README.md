# testauth

Provides utilities for setting authentication context inside test code that is normally populated by middleware.

## Usage

Choose the function by how the test needs the internal UserID to be set.

|Function|Internal UserID|
|---|---|
|`MakeAvailableAuthn`|Derived from the subject: resolved when the subject is a non-zero UUID, unresolved when it is not a UUID|
|`MakeResolvedAuthn`|Always the `userID` you pass, whatever the subject is|

Both fail the test when the subject is blank.

### MakeAvailableAuthn

```go
  ctx := context.Background()
  ctx = testauth.MakeAvailableAuthn(ctx, t, userID.String()) // set auth context here
  ctrl := gomock.NewController(t)
```

The subject doubles as the internal UserID: when it parses as a UUID the returned `Authn` has its UserID resolved, and otherwise it stays unresolved — which is how a test reaches the "authenticated but no internal user" path. A zero-value UUID subject fails the test, because `auth.Authn` refuses to resolve one (`ErrUserIDZero`).

### MakeResolvedAuthn

```go
  ctx := testauth.MakeResolvedAuthn(context.Background(), t, "subject", userID)
```

Use it when the test checks the internal UserID handed to the usecase, or needs a subject that is not a UUID together with a resolved user. A zero-value `userID` fails the test.
