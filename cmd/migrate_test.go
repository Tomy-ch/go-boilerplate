package main

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const fakeDBPassword = "fake" + "-db-" + "pass"

func fakeMigrateDSN(host, sslMode string) *url.URL {
	return &url.URL{
		Scheme:   migrateDatabaseScheme,
		User:     url.UserPassword("fake-user", fakeDBPassword),
		Host:     host,
		Path:     "fake-db",
		RawQuery: url.Values{"sslmode": {sslMode}}.Encode(),
	}
}

func requireDSNConcealed(t *testing.T, err error) {
	t.Helper()

	require.ErrorIs(t, err, errInvalidDatabaseSettings)

	var urlErr *url.Error
	require.NotErrorAs(t, err, &urlErr)
	var configErr *pgconn.ParseConfigError
	require.NotErrorAs(t, err, &configErr)

	for _, text := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), xerrors.StackTrace(err)} {
		assert.NotContains(t, text, fakeDBPassword)
		assert.NotContains(t, text, "://")
	}
	assert.Contains(t, err.Error(), "DB_HOST")
	assert.Contains(t, err.Error(), "DB_SSL_MODE")
}

func Test_openMigrate(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホストに空白がありURLとして解釈できなければパスワードを含まない設定エラーを返す", func(t *testing.T) {
			t.Parallel()

			m, err := openMigrate(nil, fakeMigrateDSN("bad host:5432", "disable"))
			requireDSNConcealed(t, err)
			assert.Nil(t, m)
		})

		t.Run("SSLモードが不正でpgxが解釈できなければパスワードを含まない設定エラーを返す", func(t *testing.T) {
			t.Parallel()

			m, err := openMigrate(nil, fakeMigrateDSN("127.0.0.1:5432", "invalid-mode"))
			requireDSNConcealed(t, err)
			assert.Nil(t, m)
		})

		t.Run("接続に失敗した場合は元の原因を保ちパスワードを含まないエラーを返す", func(t *testing.T) {
			t.Parallel()

			m, err := openMigrate(nil, fakeMigrateDSN("127.0.0.1:1", "disable"))
			var connectErr *pgconn.ConnectError
			require.ErrorAs(t, err, &connectErr)
			require.NotErrorIs(t, err, errInvalidDatabaseSettings)
			assert.NotContains(t, err.Error(), fakeDBPassword)
			assert.Nil(t, m)
		})
	})
}

func Test_isDSNParseError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれたURLの解析エラーならtrueを返す", func(t *testing.T) {
			t.Parallel()

			err := xerrors.Wrap(&url.Error{Op: "parse", URL: "fake", Err: xerrors.New("invalid")}, "wrapped")
			assert.True(t, isDSNParseError(err))
		})

		t.Run("包まれたpgxの設定解析エラーならtrueを返す", func(t *testing.T) {
			t.Parallel()

			err := xerrors.Wrap(pgconn.NewParseConfigError("fake", "invalid", nil), "wrapped")
			assert.True(t, isDSNParseError(err))
		})

		t.Run("それ以外のエラーならfalseを返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isDSNParseError(xerrors.New("other")))
		})
	})
}
