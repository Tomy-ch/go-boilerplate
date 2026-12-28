package driver

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
)

func TestDSN(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)

	expected := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(dbCfg.User(), dbCfg.Password()),
		Host:     net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		Path:     dbCfg.DBName(),
		RawQuery: "sslmode=" + dbCfg.SSLMode(),
	}

	actual := DSN(dbCfg)
	assert.Equal(t, expected, actual)
}

func TestDSNWithTimeZone(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)

	rawQuery := fmt.Sprintf("sslmode=%s&timezone=%s", dbCfg.SSLMode(), url.QueryEscape(osCfg.TimeZone()))

	expected := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(dbCfg.User(), dbCfg.Password()),
		Host:     net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		Path:     dbCfg.DBName(),
		RawQuery: rawQuery,
	}

	actual := DSNWithTimeZone(dbCfg, osCfg)
	assert.Equal(t, expected, actual)
}

func TestDSNString(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)

	urlCfg := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(dbCfg.User(), dbCfg.Password()),
		Host:     net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		Path:     dbCfg.DBName(),
		RawQuery: "sslmode=" + dbCfg.SSLMode(),
	}
	expected := urlCfg.String()

	actual := DSNString(dbCfg)
	assert.Equal(t, expected, actual)
}

func TestDSNStringWithoutPassword(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)

	urlCfg := &url.URL{
		Scheme:   "postgres",
		User:     url.User(dbCfg.User()),
		Host:     net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		Path:     dbCfg.DBName(),
		RawQuery: "sslmode=" + dbCfg.SSLMode(),
	}
	expected := urlCfg.String()

	actual := DSNStringWithoutPassword(dbCfg)
	assert.Equal(t, expected, actual)
	// パスワードが含まれないこと。
	assert.NotContains(t, actual, dbCfg.Password())
}

func TestDSNWithTimeZoneString(t *testing.T) {
	t.Parallel()

	cfg := config.MockConfigForTest(t)
	dbCfg := config.NewDatabaseConfig(cfg)
	osCfg := config.NewOperatingSystemConfig(cfg)

	rawQuery := fmt.Sprintf("sslmode=%s&timezone=%s", dbCfg.SSLMode(), url.QueryEscape(osCfg.TimeZone()))

	urlCfg := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(dbCfg.User(), dbCfg.Password()),
		Host:     net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())),
		Path:     dbCfg.DBName(),
		RawQuery: rawQuery,
	}
	expected := urlCfg.String()

	actual := DSNWithTimeZoneString(dbCfg, osCfg)
	assert.Equal(t, expected, actual)
}

func Test_buildDSN(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("extraがnilの場合はsslmodeのみのクエリになる", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			dbCfg := config.NewDatabaseConfig(cfg)

			actual := buildDSN(dbCfg, nil)
			require.NotNil(t, actual)

			q := actual.Query()
			assert.Equal(t, dbCfg.SSLMode(), q.Get("sslmode"))
			assert.NotContains(t, actual.RawQuery, "timezone")
		})

		t.Run("extraのクエリパラメータがsslmodeに加えて付与される", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			dbCfg := config.NewDatabaseConfig(cfg)

			actual := buildDSN(dbCfg, url.Values{"timezone": {"Asia/Tokyo"}})
			require.NotNil(t, actual)

			assert.Equal(t, "postgres", actual.Scheme)
			assert.Equal(t, dbCfg.DBName(), actual.Path)
			assert.Equal(t, net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())), actual.Host)
			q := actual.Query()
			assert.Equal(t, dbCfg.SSLMode(), q.Get("sslmode"))
			assert.Equal(t, "Asia/Tokyo", q.Get("timezone"))
		})

		t.Run("予約文字を含むユーザー名・パスワード・DB 名が、読み戻しても変わらない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.Host = "db.invalid"
				in.Database.Port = 5433
				in.Database.User = "dummy:user@x"
				in.Database.Password = "dummy@:/?#%41 x"
				in.Database.Name = "dummy?db#x"
			})

			parsed, err := pgconn.ParseConfig(buildDSN(config.NewDatabaseConfig(cfg), nil).String())
			require.NoError(t, err)

			assert.Equal(t, "db.invalid", parsed.Host)
			assert.Equal(t, uint16(5433), parsed.Port)
			assert.Equal(t, "dummy:user@x", parsed.User)
			assert.Equal(t, "dummy@:/?#%41 x", parsed.Password)
			assert.Equal(t, "dummy?db#x", parsed.Database)
		})

		t.Run("IPv6 のホストは括弧で囲まれ、読み戻しても変わらない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.Host = "2001:db8::1"
				in.Database.Port = 5433
			})

			actual := buildDSN(config.NewDatabaseConfig(cfg), nil)
			assert.Equal(t, "[2001:db8::1]:5433", actual.Host)

			parsed, err := pgconn.ParseConfig(actual.String())
			require.NoError(t, err)

			assert.Equal(t, "2001:db8::1", parsed.Host)
			assert.Equal(t, uint16(5433), parsed.Port)
		})

		t.Run("ゾーン付きの IPv6 のホストが、読み戻しても変わらない", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t, func(in *config.Loader) {
				in.Database.Host = "fe80::1%eth0"
			})

			parsed, err := pgconn.ParseConfig(buildDSN(config.NewDatabaseConfig(cfg), nil).String())
			require.NoError(t, err)

			assert.Equal(t, "fe80::1%eth0", parsed.Host)
		})
	})
}
