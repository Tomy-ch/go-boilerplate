package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/caarlos0/env/v11"

	"go-boilerplate/pkg/xerrors"
)

// errUnreadableEnv は、環境変数の名前を特定できない読み取りの失敗を示すエラーです。
var errUnreadableEnv = xerrors.New("an environment variable could not be read")

// invalidEnvValueError は、環境変数の値を型へ変換できないことを示すエラーです。
type invalidEnvValueError struct {
	key      string
	typeName string
}

// Error は、環境変数の名前とあるべき型だけを返します。
func (e invalidEnvValueError) Error() string {
	return fmt.Sprintf("environment variable %q is not a valid %s", e.key, e.typeName)
}

// newParseConfigError は、Loader の読み取りの失敗 cause から、原因の環境変数を挙げたエラーを返します。
// cause は入力値を含み得るため、返すエラーからはたどれません。
func newParseConfigError(cause error) error {
	return xerrors.Join(append([]error{ErrFailedToParseConfig}, withoutEnvValues(cause, os.LookupEnv)...)...)
}

// withoutEnvValues は、Loader の読み取りの失敗 cause を、入力値を含まないエラーの並びへ作り替えます。
// lookup は、cause を生んだ読み取りと同じ環境変数を返す必要があります。
func withoutEnvValues(cause error, lookup func(string) (string, bool)) []error {
	var aggregate env.AggregateError
	if !xerrors.As(cause, &aggregate) {
		return []error{errUnreadableEnv}
	}

	errs := make([]error, 0, len(aggregate.Errors))
	for _, e := range aggregate.Errors {
		var (
			notSet env.VarIsNotSetError
			empty  env.EmptyVarError
		)
		switch {
		case xerrors.As(e, &notSet):
			errs = append(errs, notSet)
		case xerrors.As(e, &empty):
			errs = append(errs, empty)
		}
	}

	errs = append(errs, invalidEnvValues(lookup)...)
	if len(errs) < len(aggregate.Errors) {
		errs = append(errs, errUnreadableEnv)
	}
	return errs
}

// invalidEnvValues は、Loader が読む環境変数のうち、値を型へ変換できないものを返します。
func invalidEnvValues(lookup func(string) (string, bool)) []error {
	params, err := env.GetFieldParams(&Loader{})
	if err != nil {
		return nil
	}

	var errs []error
	for _, param := range params {
		value, ok := lookup(param.Key)
		if !ok {
			continue
		}
		// env.ParseError が持つ Go のフィールド名は、区分の間で重なる。
		// 1 つだけ渡して読むと、失敗がその環境変数のものに定まる。
		_, err := env.ParseAsWithOptions[Loader](env.Options{Environment: map[string]string{param.Key: value}})

		var parse env.ParseError
		if xerrors.As(err, &parse) {
			errs = append(errs, invalidEnvValueError{
				key:      param.Key,
				typeName: strings.TrimPrefix(parse.Type.String(), "*"),
			})
		}
	}
	return errs
}
