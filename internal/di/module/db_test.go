package module

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	gomock "go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/controller/error/response"
	"go-boilerplate/internal/controller/httpstack/timeout"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/metrics"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/logging"
	mock_logging "go-boilerplate/internal/logging/mock"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"
)

const selectOneSQL = "SELECT 1"

func TestDatabaseModule_Composes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DatabaseModule を含む fx アプリの依存グラフが解決できる", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockLogger := mock_logging.NewMockLogger(ctrl)
			mockLF := mock_logging.NewMockLogFieldBuilder(ctrl)

			// fx.ValidateApp は依存グラフの解決可能性のみを検証し、コンストラクタや
			// ライフサイクルフックを実行しない。NewTracedDB 内の実 DB 接続(Ping)が
			// 走らないため、Postgres 不在でも DatabaseModule の合成を検証できる。
			require.NoError(t, fx.ValidateApp(
				lifecycle.Module(),
				DatabaseModule(),
				fx.Provide(func() testing.TB { return t }),
				fx.Provide(config.MockConfigForTest),
				fx.Provide(config.NewApplicationConfig),
				fx.Provide(config.NewDatabaseConfig),
				fx.Provide(config.NewObservabilityConfig),
				fx.Provide(config.NewOperatingSystemConfig),
				fx.Provide(config.NewDBConnectionConfig),
				fx.Provide(func() logging.Logger { return mockLogger }),
				fx.Provide(func() logging.LogFieldBuilder { return mockLF }),
				fx.Provide(func() *otelpgx.Tracer { return otelpgx.NewTracer() }),
				fx.Provide(observability.NewNoopTracerFactory),
				fx.NopLogger,
			))
		})
	})
}

func TestDatabaseModule(t *testing.T) {
	t.Parallel()

	// DatabaseModule は config / logging / pgx tracer を外から受け取る。
	dbDeps := func(t *testing.T) []fx.Option {
		t.Helper()

		ctrl := gomock.NewController(t)
		mockLogger := mock_logging.NewMockLogger(ctrl)
		mockLF := mock_logging.NewMockLogFieldBuilder(ctrl)

		return []fx.Option{
			lifecycle.Module(),
			fx.Provide(func() testing.TB { return t }),
			fx.Provide(config.MockConfigForTest),
			fx.Provide(config.NewApplicationConfig),
			fx.Provide(config.NewDatabaseConfig),
			fx.Provide(config.NewObservabilityConfig),
			fx.Provide(config.NewOperatingSystemConfig),
			fx.Provide(config.NewDBConnectionConfig),
			fx.Provide(func() logging.Logger { return mockLogger }),
			fx.Provide(func() logging.LogFieldBuilder { return mockLF }),
			fx.Provide(func() *otelpgx.Tracer { return otelpgx.NewTracer() }),
			fx.Provide(observability.NewNoopTracerFactory),
			fx.NopLogger,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB 接続とトランザクションマネージャとプール計測を提供する", func(t *testing.T) {
			t.Parallel()

			var (
				db        driver.DatabaseDriver
				txm       tx.Manager
				collector *metrics.PoolStatsCollector
			)

			// tx.Manager は clock.Sleeper を要求するため、clock substrate も併せて配線する。
			opts := append(dbDeps(t), clockModule(), DatabaseModule(), fx.Populate(&db, &txm, &collector))
			require.NoError(t, fx.ValidateApp(opts...))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配線では DB 接続が解決できずグラフ検証に失敗する", func(t *testing.T) {
			t.Parallel()

			var db driver.DatabaseDriver

			opts := append(dbDeps(t), fx.Populate(&db))
			require.Error(t, fx.ValidateApp(opts...))
		})
	})
}

func TestDatabaseModule_Stop(t *testing.T) {
	t.Parallel()

	// build は、DB に接続した app を組み立てます。extra は、db と txm を受け取った後に動きます。
	build := func(t *testing.T, extra ...fx.Option) (*fx.App, driver.DatabaseDriver, tx.Manager) {
		t.Helper()

		var (
			db  driver.DatabaseDriver
			txm tx.Manager
		)
		cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" })
		app := fx.New(
			lifecycle.Module(),
			clockModule(),
			DatabaseModule(),
			fx.Provide(func() config.Config { return cfg }),
			fx.Provide(config.NewApplicationConfig),
			fx.Provide(config.NewDatabaseConfig),
			fx.Provide(config.NewObservabilityConfig),
			fx.Provide(config.NewOperatingSystemConfig),
			fx.Provide(config.NewDBConnectionConfig),
			fx.Provide(func() logging.Logger { return logging.NewTestLogger(t) }),
			fx.Provide(func() logging.LogFieldBuilder { return logging.NewTestLogFieldBuilder(t) }),
			fx.Provide(func() *otelpgx.Tracer { return otelpgx.NewTracer() }),
			fx.Provide(observability.NewNoopTracerFactory),
			fx.Decorate(func() prometheus.Registerer { return prometheus.NewRegistry() }),
			fx.Populate(&db, &txm),
			fx.Options(extra...),
			fx.NopLogger,
		)
		return app, db, txm
	}

	start := func(t *testing.T) (*fx.App, driver.DatabaseDriver, tx.Manager) {
		t.Helper()

		app, db, txm := build(t)
		require.NoError(t, app.Start(context.Background()))
		return app, db, txm
	}

	// hold は、release を呼ぶまで終わらない tx を始め、その結果を返すチャネルを返します。
	hold := func(t *testing.T, db driver.DatabaseDriver, txm tx.Manager) (func(), <-chan error) {
		t.Helper()

		holding, gate := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(release)
		done := make(chan error, 1)
		go func() {
			done <- txm.Do(context.Background(), func(ctx context.Context) error {
				close(holding)
				<-gate
				return driver.Gorm(driver.WithQueryName(ctx, "test.select_one"), db).Exec(selectOneSQL).Error
			})
		}()
		select {
		case <-holding:
		case err := <-done:
			t.Fatalf("tx が始まらずに終わった: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("tx が始まらなかった")
		}
		return release, done
	}

	// waitRefused は、停止が DB を閉じ始めて、新しい接続を断るまで待ちます。
	waitRefused := func(t *testing.T, db driver.DatabaseDriver) {
		t.Helper()

		require.Eventually(t, func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err := db.Conn(ctx)
			if err == nil {
				_ = conn.Close()
			}
			return err != nil && !xerrors.Is(err, context.DeadlineExceeded)
		}, 10*time.Second, 10*time.Millisecond)
	}

	// result は、ch の結果を期限つきで受け取ります。
	result := func(t *testing.T, ch <-chan error) error {
		t.Helper()

		select {
		case err := <-ch:
			return err
		case <-time.After(20 * time.Second):
			t.Fatal("終わらなかった")
			return nil
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中の tx が終わるのを待って閉じ、その後の Do は fn を呼ばずエラーを返す", func(t *testing.T) {
			t.Parallel()

			app, db, txm := start(t)
			release, done := hold(t, db, txm)

			stopped := make(chan error, 1)
			go func() { stopped <- app.Stop(context.Background()) }()
			waitRefused(t, db)
			select {
			case err := <-stopped:
				t.Fatalf("実行中の tx を待たずに停止した: %v", err)
			default:
			}
			release()

			require.NoError(t, result(t, done))
			require.NoError(t, result(t, stopped))
			called := false
			require.Error(t, txm.Do(context.Background(), func(context.Context) error {
				called = true
				return nil
			}))
			assert.False(t, called)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続した後の組み立てが失敗したら、*sql.DB と pool の両方を閉じる", func(t *testing.T) {
			t.Parallel()

			errBuild := xerrors.New("build failed")

			app, db, _ := build(t, fx.Invoke(func() error { return errBuild }))

			require.ErrorIs(t, app.Err(), errBuild)
			require.NotNil(t, db)
			_, err := db.Conn(context.Background())
			require.EqualError(t, err, "sql: database is closed")
			require.EqualError(t, db.Ping(context.Background()), "closed pool")
		})

		t.Run("停止の期限が先に切れたらエラーを返し、tx が終わった後に接続を閉じる", func(t *testing.T) {
			t.Parallel()

			app, db, txm := start(t)
			release, done := hold(t, db, txm)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			require.ErrorIs(t, app.Stop(ctx), context.DeadlineExceeded)
			waitRefused(t, db)
			assert.Positive(t, db.Stats().TotalConns())
			release()

			require.NoError(t, result(t, done))
			require.Eventually(t, func() bool { return db.Stats().TotalConns() == 0 }, 10*time.Second, 10*time.Millisecond)
		})
	})
}

func TestDatabaseModule_CommitOutcomeUnknown(t *testing.T) {
	t.Parallel()

	// commit は、COMMIT に d を差し込んだ tx を、timeout ミドルウェアを付けた handler の中で 1 回動かし、
	// HTTP のステータスと fn の回数を返します。
	commit := func(t *testing.T, d *pgrelay.Directive) (int, int) {
		t.Helper()

		direct := config.NewDatabaseConfig(config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host = "localhost" }))
		relay, err := pgrelay.StartRelay(context.Background(), net.JoinHostPort(direct.Host(), strconv.Itoa(direct.Port())))
		require.NoError(t, err)
		t.Cleanup(func() { _ = relay.Close() })
		host, port, err := net.SplitHostPort(relay.Addr())
		require.NoError(t, err)
		relayPort, err := strconv.Atoi(port)
		require.NoError(t, err)
		cfg := config.MockConfigForTest(t, func(in *config.Loader) { in.Database.Host, in.Database.Port = host, relayPort })
		dbCfg := config.NewDatabaseConfig(cfg)
		db, err := driver.NewDB(dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg))
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = relay.Close()
			closed := make(chan struct{})
			go func() {
				defer close(closed)
				_ = db.Close()
			}()
			select {
			case <-closed:
			case <-time.After(30 * time.Second):
				t.Error("借りた接続が戻らず、pool を閉じられなかった")
			}
		})
		txm := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
		relay.Expect(pgrelay.CommandCommit, d)
		release := sync.OnceFunc(func() {
			if d.Release != nil {
				close(d.Release)
			}
		})
		// 中継の Close は保留が解けるまで待つので、中継より後に登録して先に解く。
		t.Cleanup(release)

		attempts := 0
		handler := timeout.Middleware(time.Minute)(func(c *echo.Context) error {
			return txm.Do(c.Request().Context(), func(context.Context) error {
				attempts++
				return nil
			})
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
		done := make(chan error, 1)
		go func() { done <- handler(echo.New().NewContext(req, httptest.NewRecorder())) }()
		select {
		case err = <-done:
		case <-time.After(30 * time.Second):
			release()
			t.Fatal("COMMIT の応答を待ち続けて戻らなかった")
		}

		require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
		return response.NewHTTPErrorFromAppError(err).HTTPStatus, attempts
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COMMIT の途中で接続が切れたら、再試行せず HTTP 500 になる", func(t *testing.T) {
			t.Parallel()

			status, attempts := commit(t, &pgrelay.Directive{Action: pgrelay.ActionDrop})

			assert.Equal(t, http.StatusInternalServerError, status)
			assert.Equal(t, 1, attempts)
		})

		t.Run("COMMIT の応答が期限までに届かなければ、再試行せず HTTP 500 になる", func(t *testing.T) {
			t.Parallel()

			held := make(chan struct{})

			status, attempts := commit(t, &pgrelay.Directive{
				Action: pgrelay.ActionHoldResponse, Held: held, Release: make(chan struct{}),
			})

			assert.Equal(t, http.StatusInternalServerError, status)
			assert.Equal(t, 1, attempts)
			select {
			case <-held:
			default:
				t.Error("応答を止める所まで進まなかった")
			}
		})
	})
}
