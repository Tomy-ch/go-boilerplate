// Package dbguard は、逆生成の接続先が照合済みの DB であることを確かめます。
package dbguard

import "go-boilerplate/pkg/xerrors"

// 接続先の照合が返すエラーです。
var (
	ErrTargetUnset    = xerrors.New("target database is not set")
	ErrTargetMismatch = xerrors.New("target database does not match")
)

// Target は、ホスト側で解決した接続先の DB 名の組です。
type Target struct {
	DBTest     string
	DBNameTest string
}

// Resolve は、2 つの値がどちらも空でなく一致するときにその DB 名を返します。
func (t Target) Resolve() (string, error) {
	if t.DBTest == "" || t.DBNameTest == "" {
		return "", ErrTargetUnset
	}
	if t.DBTest != t.DBNameTest {
		return "", xerrors.Wrap(ErrTargetMismatch, t.DBTest+" != "+t.DBNameTest)
	}
	return t.DBTest, nil
}

// VerifyConnected は、接続直後の current_database() が want と一致するかを確かめます。
func VerifyConnected(want, currentDatabase string) error {
	if want == "" {
		return ErrTargetUnset
	}
	if currentDatabase != want {
		return xerrors.Wrap(ErrTargetMismatch, "connected to "+currentDatabase+", want "+want)
	}
	return nil
}
