package healthcheck

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/observability"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/healthcheck/query"
	mock_query "go-boilerplate/internal/usecase/healthcheck/query/mock"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// errProbe は、依存の検査が失敗したことを表すテスト用のエラーです。
var errProbe = xerrors.New("probe failed")

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		tf := observability.NewNoopTracerFactory(t)
		sysQuery := mock_query.NewMockDBSystemCqrs(ctrl)
		clock := clocktest.NewMockClock(t, time.Time{})

		probes := []Probe{{Name: "dep"}}
		expected := &usecase{
			tracer:       tf.Usecase(),
			clock:        clock,
			dbSystemCqrs: sysQuery,
			probes:       probes,
		}
		actual := New(sysQuery, tf, clock, probes)

		assert.Equal(t, expected, actual)
	})
}

func Test_usecase_CheckHealth(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DBのヘルスチェックが正常な場合、OKステータスが返る", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

			mockSysQuery := mock_query.NewMockDBSystemCqrs(ctrl)
			mockSysQuery.EXPECT().CheckDBHealth(gomock.Any()).Return(query.DBHealth{
				Ready:       true,
				Latency:     1000,
				RespondedAt: now,
			}, nil).Times(1)

			mockClock := clocktest.NewMockClockOnce(t, now)

			u := &usecase{
				tracer:       lt,
				clock:        mockClock,
				dbSystemCqrs: mockSysQuery,
			}

			result, err := u.CheckHealth(ctx)
			require.NoError(t, err)
			assert.Equal(t, Ok, result.Status)
			assert.Equal(t, now, result.ApplicationTime)
			assert.Empty(t, result.Dependencies, "probe が無ければ依存は並ばないこと")
		})

		t.Run("probe がすべて通れば ok のまま依存の状態が並ぶ", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			ctrl := gomock.NewController(t)
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

			mockSysQuery := mock_query.NewMockDBSystemCqrs(ctrl)
			mockSysQuery.EXPECT().CheckDBHealth(gomock.Any()).Return(query.DBHealth{Ready: true}, nil).Times(1)

			u := &usecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				clock:        clocktest.NewMockClockOnce(t, now),
				dbSystemCqrs: mockSysQuery,
				probes: []Probe{
					{Name: "realtime", Check: func(context.Context) error { return nil }},
				},
			}

			result, err := u.CheckHealth(ctx)

			require.NoError(t, err)
			assert.Equal(t, Ok, result.Status)
			assert.Equal(t, []DependencyStatus{{Name: "realtime", Status: Ok}}, result.Dependencies)
		})

		t.Run("呼び出し元に期限が無くても、DB と probe には期限付きの ctx を渡す", func(t *testing.T) {
			t.Parallel()

			var dbBounded, probeBounded bool
			mockSysQuery := mock_query.NewMockDBSystemCqrs(gomock.NewController(t))
			mockSysQuery.EXPECT().CheckDBHealth(gomock.Any()).DoAndReturn(func(ctx context.Context) (query.DBHealth, error) {
				_, dbBounded = ctx.Deadline()

				return query.DBHealth{Ready: true}, nil
			}).Times(1)

			u := &usecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				clock:        clocktest.NewMockClockOnce(t, time.Time{}),
				dbSystemCqrs: mockSysQuery,
				probes: []Probe{{Name: "realtime", Check: func(ctx context.Context) error {
					_, probeBounded = ctx.Deadline()

					return nil
				}}},
			}

			_, err := u.CheckHealth(context.Background())

			require.NoError(t, err)
			assert.True(t, dbBounded)
			assert.True(t, probeBounded)
		})

		t.Run("probe が落ちても DB が健全なら degraded を返しエラーにしない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			ctrl := gomock.NewController(t)
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

			mockSysQuery := mock_query.NewMockDBSystemCqrs(ctrl)
			mockSysQuery.EXPECT().CheckDBHealth(gomock.Any()).Return(query.DBHealth{Ready: true}, nil).Times(1)

			u := &usecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				clock:        clocktest.NewMockClockOnce(t, now),
				dbSystemCqrs: mockSysQuery,
				probes: []Probe{
					{Name: "healthy", Check: func(context.Context) error { return nil }},
					{Name: "realtime", Check: func(context.Context) error { return errProbe }},
				},
			}

			result, err := u.CheckHealth(ctx)

			require.NoError(t, err)
			assert.Equal(t, Degraded, result.Status)
			assert.Equal(t, []DependencyStatus{
				{Name: "healthy", Status: Ok},
				{Name: "realtime", Status: Degraded},
			}, result.Dependencies)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DBのヘルスチェックが異常な場合、空のDTOとエラーが返る", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			ctrl := gomock.NewController(t)
			lt := observability.NewMockUsecaseLayerTracer(t)
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

			expectedErr := testkit.ExpectedDBError()

			mockSysQuery := mock_query.NewMockDBSystemCqrs(ctrl)
			mockSysQuery.EXPECT().CheckDBHealth(gomock.Any()).Return(query.DBHealth{}, expectedErr).Times(1)

			mockClock := clocktest.NewMockClockOnce(t, now)

			u := &usecase{
				tracer:       lt,
				clock:        mockClock,
				dbSystemCqrs: mockSysQuery,
				probes: []Probe{{Name: "realtime", Check: func(context.Context) error {
					t.Error("DB の確認に失敗したら probe を実行しないこと")
					return nil
				}}},
			}

			actualResult, actualErr := u.CheckHealth(ctx)
			require.ErrorIs(t, actualErr, expectedErr)
			assert.Nil(t, actualResult)
		})
	})
}

func Test_usecase_checkDB(t *testing.T) {
	t.Parallel()

	// waitDone は、渡された ctx が終わるまで応答しない DB を持つ usecase を返します。
	waitDone := func(t *testing.T) *usecase {
		t.Helper()

		db := mock_query.NewMockDBSystemCqrs(gomock.NewController(t))
		db.EXPECT().CheckDBHealth(gomock.Any()).DoAndReturn(func(ctx context.Context) (query.DBHealth, error) {
			<-ctx.Done()

			return query.DBHealth{}, ctx.Err()
		}).Times(1)

		return &usecase{dbSystemCqrs: db}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB には 1 秒の期限を付けた ctx を渡し、応答をそのまま返す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				want := query.DBHealth{Ready: true, Latency: time.Millisecond}
				var remaining time.Duration
				db := mock_query.NewMockDBSystemCqrs(gomock.NewController(t))
				db.EXPECT().CheckDBHealth(gomock.Any()).DoAndReturn(func(ctx context.Context) (query.DBHealth, error) {
					deadline, _ := ctx.Deadline()
					remaining = time.Until(deadline)

					return want, nil
				}).Times(1)

				got, err := (&usecase{dbSystemCqrs: db}).checkDB(t.Context())

				require.NoError(t, err)
				assert.Equal(t, want, got)
				assert.Equal(t, checkTimeout, remaining)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を超えて応答しない DB は、期限切れのエラーになる", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				start := time.Now()

				_, err := waitDone(t).checkDB(t.Context())

				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, checkTimeout, time.Since(start))
			})
		})

		t.Run("呼び出し元の取り消しは、期限切れにならない", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := waitDone(t).checkDB(ctx)

			require.ErrorIs(t, err, context.Canceled)
			assert.NotErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}

func Test_usecase_checkDependencies(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("probe が無ければ依存を並べず ok を返す", func(t *testing.T) {
			t.Parallel()

			deps, status := (&usecase{}).checkDependencies(context.Background())

			assert.Nil(t, deps)
			assert.Equal(t, Ok, status)
		})

		t.Run("1 つでも落ちれば総合は degraded になる", func(t *testing.T) {
			t.Parallel()

			u := &usecase{probes: []Probe{
				{Name: "healthy", Check: func(context.Context) error { return nil }},
				{Name: "broken", Check: func(context.Context) error { return errProbe }},
			}}

			deps, status := u.checkDependencies(context.Background())

			assert.Equal(t, Degraded, status)
			assert.Equal(t, []DependencyStatus{
				{Name: "healthy", Status: Ok},
				{Name: "broken", Status: Degraded},
			}, deps)
		})
	})
}

func Test_usecase_checkProbe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("probe には期限付きの ctx を渡す", func(t *testing.T) {
			t.Parallel()

			var deadline time.Time
			var ok bool
			err := (&usecase{}).checkProbe(context.Background(), Probe{Check: func(ctx context.Context) error {
				deadline, ok = ctx.Deadline()

				return nil
			}})

			require.NoError(t, err)
			require.True(t, ok, "probe に渡る ctx へ期限が付いていること")
			assert.LessOrEqual(t, time.Until(deadline), checkTimeout)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限を超えて返らない probe は打ち切る", func(t *testing.T) {
			t.Parallel()

			err := (&usecase{}).checkProbe(context.Background(), Probe{Check: func(ctx context.Context) error {
				<-ctx.Done()

				return ctx.Err()
			}})

			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}
