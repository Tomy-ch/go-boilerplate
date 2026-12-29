package healthcheck

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgrelay"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/healthcheck/query"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &systemQuery{
		tracer: tf.Infra(),
		db:     testDB,
	}
	actual := New(testDB, tf)

	assert.Equal(t, expected, actual)
}

func Test_systemQuery_CheckDBHealth(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	s := &systemQuery{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DBのヘルスチェックが成功する", func(t *testing.T) {
			t.Parallel()

			res, err := s.CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.True(t, res.Ready)
			assert.Positive(t, res.Latency)
			assert.NotZero(t, res.RespondedAt)
		})

		t.Run("計測に文を残さない", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })

			_, err := db.Exec(t.Context(), "SELECT 1")
			require.NoError(t, err)
			require.Len(t, queries, 1)

			_, err = (&systemQuery{tracer: lt, db: db}).CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.Len(t, queries, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			res, err := s.CheckDBHealth(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.False(t, res.Ready)
		})

		t.Run("接続が切れれば失敗し、次につなぎ直せなければErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			relayed, relay := newRelayedQuery(t)
			_, err := relayed.CheckDBHealth(t.Context())
			require.NoError(t, err)
			require.NoError(t, relay.Close())

			res, err := relayed.CheckDBHealth(t.Context())
			require.Error(t, err)
			assert.Equal(t, query.DBHealth{}, res)

			res, err = relayed.CheckDBHealth(t.Context())
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, query.DBHealth{}, res)
		})

		t.Run("返事が無ければ、期限でErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			relayed, relay := newRelayedQuery(t)
			reached, _ := holdNextOther(t, relay)
			before := len(relay.Events())

			requireTimedOut(t, relayed)
			requireClosed(t, reached)
			assert.Len(t, pingConns(relay, before), 1)
		})

		t.Run("返事を待つ間に取り消されればErrCanceledへ正規化され、次は新しい接続で成功する", func(t *testing.T) {
			t.Parallel()

			relayed, relay := newRelayedQuery(t)
			reached, release := holdNextOther(t, relay)
			before := len(relay.Events())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// ctx を無視する実装でも、試験が止まり続けないようにする。
			defer time.AfterFunc(10*time.Second, release).Stop()
			go func() {
				select {
				case <-reached:
					cancel()
				case <-ctx.Done():
				}
			}()

			res, err := relayed.CheckDBHealth(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, query.DBHealth{}, res)

			canceled := pingConns(relay, before)
			require.Len(t, canceled, 1)
			before = len(relay.Events())

			// 止めたままだと、取り消した接続が閉じるのを、次の確認が待つ。
			release()
			res, err = relayed.CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.True(t, res.Ready)
			again := pingConns(relay, before)
			require.Len(t, again, 1)
			assert.NotEqual(t, canceled, again)
		})

		t.Run("poolに空きが無ければ、期限でErrUnavailableへ正規化される", func(t *testing.T) {
			t.Parallel()

			busy, _ := newRelayedQuery(t)
			conn, err := busy.db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			// ctx を無視する実装でも、試験が止まり続けないようにする。
			defer time.AfterFunc(10*time.Second, func() { _ = conn.Close() }).Stop()
			canceled := busy.db.Stats().CanceledAcquireCount()

			requireTimedOut(t, busy)
			assert.Equal(t, canceled+1, busy.db.Stats().CanceledAcquireCount())

			require.NoError(t, conn.Close())
			res, err := busy.CheckDBHealth(t.Context())
			require.NoError(t, err)
			assert.True(t, res.Ready)
		})
	})
}

func newRelayedQuery(t *testing.T) (*systemQuery, *pgrelay.Relay) {
	t.Helper()

	direct := config.NewDatabaseConfig(config.MockConfigForTest(t))
	relay, err := pgrelay.StartRelay(context.Background(), net.JoinHostPort(direct.Host(), strconv.Itoa(direct.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	host, port, err := net.SplitHostPort(relay.Addr())
	require.NoError(t, err)
	relayPort, err := strconv.Atoi(port)
	require.NoError(t, err)
	db := testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, func(in *config.Loader) {
		in.Database.Host, in.Database.Port = host, relayPort
		in.DBConnection.MaxConns, in.DBConnection.MinConns = 1, 0
	})
	return &systemQuery{tracer: observability.NewMockInfraLayerTracer(t), db: db}, relay
}

// holdNextOther は、届いたら閉じるチャネルと、止めた文を流す関数を返します。
func holdNextOther(t *testing.T, relay *pgrelay.Relay) (<-chan struct{}, func()) {
	t.Helper()

	reached, held := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	relay.Expect(pgrelay.CommandOther, &pgrelay.Directive{Action: pgrelay.ActionHoldRequest, Reached: reached, Release: held})
	return reached, release
}

// pingConns は、relay を通った from 番目から後の文のうち、Ping の接続の番号を返します。
func pingConns(relay *pgrelay.Relay, from int) []int {
	var conns []int
	for _, e := range relay.Events()[from:] {
		if e.SQL == "-- ping" {
			conns = append(conns, e.Conn)
		}
	}
	return conns
}

func requireClosed(t *testing.T, reached <-chan struct{}) {
	t.Helper()

	select {
	case <-reached:
	default:
		require.Fail(t, "Ping が中継に届いていない")
	}
}

func requireTimedOut(t *testing.T, s *systemQuery) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	res, err := s.CheckDBHealth(ctx)
	require.ErrorIs(t, err, apperror.ErrUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, query.DBHealth{}, res)
}
