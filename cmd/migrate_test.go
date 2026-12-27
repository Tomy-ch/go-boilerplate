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

func fakeMigrateDSN(host string) *url.URL {
	return &url.URL{
		Scheme:   migrateDatabaseScheme,
		User:     url.UserPassword("fake-user", fakeDBPassword),
		Host:     host,
		Path:     "fake-db",
		RawQuery: "sslmode=disable",
	}
}

func requireDSNConcealed(t *testing.T, err error) {
	t.Helper()

	var urlErr *url.Error
	require.NotErrorAs(t, err, &urlErr)
	var configErr *pgconn.ParseConfigError
	require.NotErrorAs(t, err, &configErr)

	for _, text := range []string{err.Error(), fmt.Sprintf("%#v", err), xerrors.StackTrace(err)} {
		assert.NotContains(t, text, fakeDBPassword)
		assert.NotContains(t, text, "://")
	}
}

func Test_openMigrate(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホストに空白がありURLとして解釈できなければ接続URLを含まず確かめる設定名を示す", func(t *testing.T) {
			t.Parallel()

			m, err := openMigrate(nil, fakeMigrateDSN("bad host:5432"))
			require.ErrorIs(t, err, errInvalidDatabaseURL)
			requireDSNConcealed(t, err)
			assert.Contains(t, err.Error(), "check DB_HOST and DB_PORT")
			assert.Nil(t, m)
		})

		t.Run("ポートが範囲外でpgxが解釈できなければ接続URLを含まず確かめる設定名を示す", func(t *testing.T) {
			t.Parallel()

			m, err := openMigrate(nil, fakeMigrateDSN("127.0.0.1:99999"))
			require.ErrorIs(t, err, errInvalidDatabaseOptions)
			requireDSNConcealed(t, err)
			assert.Contains(t, err.Error(), "DB_HOST")
			assert.Contains(t, err.Error(), "DB_PORT")
			assert.Contains(t, err.Error(), "DB_SSL_MODE")
			assert.Contains(t, err.Error(), "PGSERVICE")
			assert.Contains(t, err.Error(), "PGSSLROOTCERT")
			assert.Nil(t, m)
		})
	})
}

func Test_concealDSN(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれたURLの解析エラーは元のエラーをたどれない設定エラーに替える", func(t *testing.T) {
			t.Parallel()

			dsn := fakeMigrateDSN("bad host:5432").String()
			err := concealDSN(xerrors.Wrap(&url.Error{Op: "parse", URL: dsn, Err: xerrors.New("invalid")}, "wrapped"))
			require.ErrorIs(t, err, errInvalidDatabaseURL)
			requireDSNConcealed(t, err)
		})

		t.Run("包まれたpgxの設定解析エラーは元のエラーをたどれない設定エラーに替える", func(t *testing.T) {
			t.Parallel()

			dsn := fakeMigrateDSN("127.0.0.1:99999").String()
			err := concealDSN(xerrors.Wrap(pgconn.NewParseConfigError(dsn, "invalid", nil), "wrapped"))
			require.ErrorIs(t, err, errInvalidDatabaseOptions)
			requireDSNConcealed(t, err)
		})

		t.Run("接続URLを保持しないエラーはそのまま返す", func(t *testing.T) {
			t.Parallel()

			original := xerrors.New("connection refused")
			assert.Equal(t, original, concealDSN(original))
		})
	})
}
