package driver

import (
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
)

func dummyConfig(t *testing.T) config.Config {
	t.Helper()

	return config.MockConfigForTest(t, func(in *config.Loader) {
		in.OS.Timezone = "Asia/Tokyo"
		in.Database.Host = "db.invalid"
		in.Database.Port = 5433
		in.Database.User = "dummy-user"
		in.Database.Password = "dummy-password"
		in.Database.Name = "dummy-db"
		in.Database.SSLMode = "disable"
	})
}

func TestDSN(t *testing.T) {
	t.Parallel()

	actual := DSN(config.NewDatabaseConfig(dummyConfig(t)))
	assert.Equal(t, "postgres://dummy-user:dummy-password@db.invalid:5433/dummy-db?sslmode=disable", actual.String())
}

func TestDSNWithTimeZone(t *testing.T) {
	t.Parallel()

	cfg := dummyConfig(t)

	actual := DSNWithTimeZone(config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg))
	assert.Equal(t,
		"postgres://dummy-user:dummy-password@db.invalid:5433/dummy-db?sslmode=disable&timezone=Asia%2FTokyo", actual.String())
}

func TestDSNString(t *testing.T) {
	t.Parallel()

	actual := DSNString(config.NewDatabaseConfig(dummyConfig(t)))
	assert.Equal(t, "postgres://dummy-user:dummy-password@db.invalid:5433/dummy-db?sslmode=disable", actual)
}

func TestDSNStringWithoutPassword(t *testing.T) {
	t.Parallel()

	actual := DSNStringWithoutPassword(config.NewDatabaseConfig(dummyConfig(t)))
	assert.Equal(t, "postgres://dummy-user@db.invalid:5433/dummy-db?sslmode=disable", actual)
}

func TestDSNWithTimeZoneString(t *testing.T) {
	t.Parallel()

	cfg := dummyConfig(t)

	actual := DSNWithTimeZoneString(config.NewDatabaseConfig(cfg), config.NewOperatingSystemConfig(cfg))
	assert.Equal(t,
		"postgres://dummy-user:dummy-password@db.invalid:5433/dummy-db?sslmode=disable&timezone=Asia%2FTokyo", actual)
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

			cfg := dummyConfig(t)
			dbCfg := config.NewDatabaseConfig(cfg)

			actual := buildDSN(dbCfg, url.Values{"timezone": {"Asia/Tokyo"}})
			require.NotNil(t, actual)

			assert.Equal(t, "postgres", actual.Scheme)
			assert.Equal(t, dbCfg.DBName(), actual.Path)
			assert.Equal(t, "db.invalid:5433", actual.Host)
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
