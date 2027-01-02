package config

import (
	"fmt"
	"testing"

	"github.com/caarlos0/env/v11"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const rejectedEnvValue = "rejected-input"

func lookupIn(environment map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := environment[key]
		return value, ok
	}
}

func Test_invalidEnvValueError_Error(t *testing.T) {
	t.Parallel()

	err := invalidEnvValueError{key: "DB_PORT", typeName: "int"}
	assert.Equal(t, `environment variable "DB_PORT" is not a valid int`, err.Error())
}

func Test_newParseConfigError(t *testing.T) {
	t.Parallel()

	err := newParseConfigError(xerrors.New(rejectedEnvValue))
	require.ErrorIs(t, err, ErrFailedToParseConfig)
	require.ErrorIs(t, err, errUnreadableEnv)
	assert.NotContains(t, fmt.Sprintf("%+v", err), rejectedEnvValue)
}

func Test_withoutEnvValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未設定、空、型の違う環境変数を、それぞれの名前で全て挙げる", func(t *testing.T) {
			t.Parallel()

			environment := map[string]string{"DB_PORT": rejectedEnvValue}
			cause := env.AggregateError{Errors: []error{
				env.ParseError{Name: "Port", Err: xerrors.New(rejectedEnvValue)},
				env.VarIsNotSetError{Key: "DB_HOST"},
				env.EmptyVarError{Key: "OS_TZ"},
			}}

			assert.Equal(t, []error{
				env.VarIsNotSetError{Key: "DB_HOST"},
				env.EmptyVarError{Key: "OS_TZ"},
				invalidEnvValueError{key: "DB_PORT", typeName: "int"},
			}, withoutEnvValues(cause, lookupIn(environment)))
		})

		t.Run("環境変数を特定できない失敗は、値を含まないエラーで補う", func(t *testing.T) {
			t.Parallel()

			cause := env.AggregateError{Errors: []error{
				env.VarIsNotSetError{Key: "DB_HOST"},
				env.ParseError{Name: "Unknown", Err: xerrors.New(rejectedEnvValue)},
			}}

			assert.Equal(t,
				[]error{env.VarIsNotSetError{Key: "DB_HOST"}, errUnreadableEnv},
				withoutEnvValues(cause, lookupIn(nil)),
			)
		})

		t.Run("想定しない形の失敗は、値を含まないエラーに置き換える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []error{errUnreadableEnv}, withoutEnvValues(xerrors.New(rejectedEnvValue), lookupIn(nil)))
		})
	})
}

func Test_invalidEnvValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間に変換できない環境変数を挙げる", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{"DB_LOCK_TIMEOUT": rejectedEnvValue}))
			assert.Equal(t, []error{invalidEnvValueError{key: "DB_LOCK_TIMEOUT", typeName: "time.Duration"}}, actual)
		})

		t.Run("数に変換できない環境変数を挙げる", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{"DBCONN_MAX_CONNS": rejectedEnvValue}))
			assert.Equal(t, []error{invalidEnvValueError{key: "DBCONN_MAX_CONNS", typeName: "int32"}}, actual)
		})

		t.Run("真偽に変換できない環境変数を挙げる", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{"SECURITY_HSTS_PRELOAD_ENABLED": rejectedEnvValue}))
			assert.Equal(t, []error{invalidEnvValueError{key: "SECURITY_HSTS_PRELOAD_ENABLED", typeName: "bool"}}, actual)
		})

		t.Run("省略できる真偽の環境変数は、ポインタを外した型で挙げる", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{"SECURE_COOKIE_SECURE": rejectedEnvValue}))
			assert.Equal(t, []error{invalidEnvValueError{key: "SECURE_COOKIE_SECURE", typeName: "bool"}}, actual)
		})

		t.Run("数の並びに変換できない環境変数を挙げる", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{"OBS_TARGET_STATUS_CODES": "500," + rejectedEnvValue}))
			assert.Equal(t, []error{invalidEnvValueError{key: "OBS_TARGET_STATUS_CODES", typeName: "[]int"}}, actual)
		})

		t.Run("区分の間で同じ名前の項目も、環境変数の名前で見分ける", func(t *testing.T) {
			t.Parallel()

			actual := invalidEnvValues(lookupIn(map[string]string{
				"SERVER_PORT":  rejectedEnvValue,
				"METRICS_PORT": "9090",
				"DB_PORT":      rejectedEnvValue,
			}))
			assert.Equal(t, []error{
				invalidEnvValueError{key: "SERVER_PORT", typeName: "int"},
				invalidEnvValueError{key: "DB_PORT", typeName: "int"},
			}, actual)
		})

		t.Run("変換できる値と未設定の環境変数は挙げない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, invalidEnvValues(lookupIn(map[string]string{"DB_PORT": "5432"})))
		})
	})
}
