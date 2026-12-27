package realtime

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func newRevocationCheckerForTest(t *testing.T) (*revocationChecker, *mock_realtime.MockStreamTicketStore) {
	t.Helper()

	tickets := mock_realtime.NewMockStreamTicketStore(gomock.NewController(t))

	return &revocationChecker{tickets: tickets, tracer: observability.NewNoopTracerFactory(t).Usecase()}, tickets
}

func TestNewRevocationChecker(t *testing.T) {
	t.Parallel()

	tickets := mock_realtime.NewMockStreamTicketStore(gomock.NewController(t))

	c, ok := NewRevocationChecker(tickets, observability.NewNoopTracerFactory(t)).(*revocationChecker)

	require.True(t, ok)
	assert.Same(t, tickets, c.tickets)
	assert.NotNil(t, c.tracer)
}

func TestRevocationStatus_Covers(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限ちょうどまでの発行を含み、1 ナノ秒でも後は含まない", func(t *testing.T) {
			t.Parallel()

			s := RevocationStatus{Revoked: true, Until: revokedAt}

			assert.True(t, s.Covers(revokedAt.Add(-time.Nanosecond)))
			assert.True(t, s.Covers(revokedAt))
			assert.False(t, s.Covers(revokedAt.Add(time.Nanosecond)))
		})

		t.Run("失効の記録が無ければ、発行時刻がゼロ値でも含まない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, RevocationStatus{}.Covers(time.Time{}))
		})
	})
}

func Test_revocationChecker_Check(t *testing.T) {
	t.Parallel()

	alice := RevocationTarget{Subject: "alice", Destination: "stream-1"}
	bob := RevocationTarget{Subject: "bob", Destination: "stream-1"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効の有無と上限を組ごとに返す", func(t *testing.T) {
			t.Parallel()

			c, tickets := newRevocationCheckerForTest(t)
			tickets.EXPECT().RevokedUntil(gomock.Any(), "alice", rt.StreamID("stream-1")).Return(revokedAt, true, nil)
			tickets.EXPECT().RevokedUntil(gomock.Any(), "bob", rt.StreamID("stream-1")).Return(time.Time{}, false, nil)

			got, err := c.Check(t.Context(), []RevocationTarget{alice, bob})

			require.NoError(t, err)
			assert.Equal(t, map[RevocationTarget]RevocationStatus{alice: {Revoked: true, Until: revokedAt}, bob: {}}, got)
		})

		t.Run("同時に読むのは 16 本まで", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c, tickets := newRevocationCheckerForTest(t)
				var (
					mu            sync.Mutex
					running, peak int
				)
				tickets.EXPECT().RevokedUntil(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(context.Context, string, rt.StreamID) (time.Time, bool, error) {
						mu.Lock()
						running++
						peak = max(peak, running)
						mu.Unlock()
						time.Sleep(time.Second)
						mu.Lock()
						running--
						mu.Unlock()

						return time.Time{}, false, nil
					}).Times(40)
				targets := make([]RevocationTarget, 0, 40)
				for i := range 40 {
					targets = append(targets, RevocationTarget{Subject: strconv.Itoa(i), Destination: "stream-1"})
				}

				got, err := c.Check(t.Context(), targets)

				require.NoError(t, err)
				assert.Len(t, got, 40)
				assert.Equal(t, 16, peak)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない組があっても、読めた組の結果とエラーの両方を返す", func(t *testing.T) {
			t.Parallel()

			c, tickets := newRevocationCheckerForTest(t)
			tickets.EXPECT().RevokedUntil(gomock.Any(), "alice", rt.StreamID("stream-1")).Return(time.Time{}, false, errStoreOff)
			tickets.EXPECT().RevokedUntil(gomock.Any(), "bob", rt.StreamID("stream-1")).Return(revokedAt, true, nil)

			got, err := c.Check(t.Context(), []RevocationTarget{alice, bob})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorContains(t, err, "1 of 2 unread")
			assert.Equal(t, map[RevocationTarget]RevocationStatus{bob: {Revoked: true, Until: revokedAt}}, got)
		})

		t.Run("ctx が終わっていれば store を読まずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			c, _ := newRevocationCheckerForTest(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := c.Check(ctx, []RevocationTarget{alice})

			require.ErrorIs(t, err, context.Canceled)
			assert.Empty(t, got)
		})
	})
}
