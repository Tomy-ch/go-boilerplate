package realtime

import (
	"context"
	"slices"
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

// numberedTargets は、subject が "0" から順に並ぶ n 件の対象を作ります。
func numberedTargets(n int) []RevocationTarget {
	targets := make([]RevocationTarget, 0, n)
	for i := range n {
		targets = append(targets, RevocationTarget{Subject: strconv.Itoa(i), Destination: "stream-1"})
	}

	return targets
}

// checkAll は、targets を照合し、settle へ渡された結果を集めて返します。
func checkAll(
	ctx context.Context, c *revocationChecker, targets []RevocationTarget,
) (map[RevocationTarget]RevocationStatus, error) {
	got := map[RevocationTarget]RevocationStatus{}
	err := c.Check(ctx, targets, func(target RevocationTarget, status RevocationStatus) { got[target] = status })

	return got, err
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

			got, err := checkAll(t.Context(), c, []RevocationTarget{alice, bob})

			require.NoError(t, err)
			assert.Equal(t, map[RevocationTarget]RevocationStatus{alice: {Revoked: true, Until: revokedAt}, bob: {}}, got)
		})

		t.Run("読めた組は、ほかの組の読み取りを待たずに渡す", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c, tickets := newRevocationCheckerForTest(t)
				var settled, whileReadingBob []RevocationTarget
				tickets.EXPECT().RevokedUntil(gomock.Any(), "alice", gomock.Any()).Return(revokedAt, true, nil)
				tickets.EXPECT().RevokedUntil(gomock.Any(), "bob", gomock.Any()).
					DoAndReturn(func(context.Context, string, rt.StreamID) (time.Time, bool, error) {
						synctest.Wait()
						whileReadingBob = slices.Clone(settled)

						return time.Time{}, false, nil
					})

				require.NoError(t, c.Check(t.Context(), []RevocationTarget{bob, alice},
					func(target RevocationTarget, _ RevocationStatus) { settled = append(settled, target) }))

				assert.Equal(t, []RevocationTarget{alice}, whileReadingBob)
				assert.Equal(t, []RevocationTarget{alice, bob}, settled)
			})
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

				got, err := checkAll(t.Context(), c, numberedTargets(40))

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

			got, err := checkAll(t.Context(), c, []RevocationTarget{alice, bob})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, map[RevocationTarget]RevocationStatus{bob: {Revoked: true, Until: revokedAt}}, got)
		})

		t.Run("1 件が読めなくても、並列の上限を超える残りの組もすべて読む", func(t *testing.T) {
			t.Parallel()

			c, tickets := newRevocationCheckerForTest(t)
			tickets.EXPECT().RevokedUntil(gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, subject string, _ rt.StreamID) (time.Time, bool, error) {
					if subject == "0" {
						return time.Time{}, false, errStoreOff
					}

					return time.Time{}, false, ctx.Err()
				}).Times(40)

			got, err := checkAll(t.Context(), c, numberedTargets(40))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Len(t, got, 39)
			assert.NotContains(t, got, RevocationTarget{Subject: "0", Destination: "stream-1"})
		})

		t.Run("期限が切れていれば、読み始めずに、取り消しとは分けて返す", func(t *testing.T) {
			t.Parallel()

			c, _ := newRevocationCheckerForTest(t)
			ctx, cancel := context.WithTimeout(t.Context(), 0)
			defer cancel()

			got, err := checkAll(ctx, c, numberedTargets(1))

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
			assert.Empty(t, got)
		})

		t.Run("読み取りの途中で期限が来たら、残りの組は読み始めず、読めた組の結果を残して返る", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c, tickets := newRevocationCheckerForTest(t)
				tickets.EXPECT().RevokedUntil(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(ctx context.Context, subject string, _ rt.StreamID) (time.Time, bool, error) {
						if subject == "0" {
							return revokedAt, true, nil
						}

						<-ctx.Done()

						return time.Time{}, false, apperror.ErrUnavailable
					}).Times(1 + revocationCheckConcurrency)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()

				got, err := checkAll(ctx, c, numberedTargets(40))

				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded, "渡した期限より前に打ち切らないこと")
				require.ErrorIs(t, err, apperror.ErrUnavailable)
				require.NotErrorIs(t, err, apperror.ErrCanceled)
				assert.Equal(t, map[RevocationTarget]RevocationStatus{
					{Subject: "0", Destination: "stream-1"}: {Revoked: true, Until: revokedAt},
				}, got)
			})
		})
	})
}
