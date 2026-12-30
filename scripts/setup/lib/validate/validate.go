// Package validate は、初期設定の道具に渡された値の形を確かめる。
package validate

import (
	"fmt"
	"regexp"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/space"
)

var (
	// ErrRepository は、リポジトリの参照の形が違うことを表す。
	ErrRepository = xerrors.New("リポジトリ参照は <owner>/<repo> 形式で指定してください。")
	// ErrYear は、年が 4 桁の西暦でないことを表す。
	ErrYear = xerrors.New("--year は 4 桁の西暦で指定してください。")
	// ErrNoOwners は、所有者が 1 つも無いことを表す。
	ErrNoOwners = xerrors.New("--owners には 1 つ以上の所有者を指定してください。")
	// ErrOwner は、所有者の形が違うことを表す。
	ErrOwner = xerrors.New("所有者は @user / @org/team / user@example.com のいずれかで指定してください。")
)

var (
	repository  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	year        = regexp.MustCompile(`^[0-9]{4}$`)
	ownerHandle = regexp.MustCompile(`^@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:/[A-Za-z0-9._-]+)?$`)
	ownerEmail  = regexp.MustCompile(`^[^@#` + space.Chars + `][^@` + space.Chars + `]*@[^@.` + space.Chars + `]+(?:\.[^@.` + space.Chars + `]+)+$`)
)

// Repository は、value が `<owner>/<repo>` の形かを確かめる。
func Repository(value string) error {
	if !repository.MatchString(value) {
		return ErrRepository
	}

	return nil
}

// Year は、value が 4 桁の西暦かを確かめる。
func Year(value string) error {
	if !year.MatchString(value) {
		return ErrYear
	}

	return nil
}

// CodeOwners は、values が CODEOWNERS の所有者として書ける形かを確かめる。
// 組織そのもの（@org）は所有者になれないが、利用者名と同じ形なので見分けられない。
func CodeOwners(values []string) error {
	if len(values) == 0 {
		return ErrNoOwners
	}

	for _, value := range values {
		if !ownerEmail.MatchString(value) && !ownerHandle.MatchString(value) {
			return xerrors.Wrap(ErrOwner, fmt.Sprintf("所有者 %q が不正です", value))
		}
	}

	return nil
}
