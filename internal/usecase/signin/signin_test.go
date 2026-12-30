package signin

import (
	"context"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/idempotency"
	idempotencymock "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	boundary "go-boilerplate/internal/usecase/boundary/signin"
	providermock "go-boilerplate/internal/usecase/boundary/signin/mock"
	txmock "go-boilerplate/internal/usecase/boundary/tx/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type fixtureProvider struct {
	start  func() (boundary.Step, error)
	answer func(context.Context, boundary.Ticket, string) (boundary.Step, error)
}

func newScenario(
	t *testing.T,
	fixture fixtureProvider,
	initial time.Time,
	step time.Duration,
) (*Service, *testkit.StepClock, *idempotencymock.MockStore) {
	t.Helper()
	ctrl := gomock.NewController(t)
	store := idempotencymock.NewMockStore(ctrl)
	manager := txmock.NewMockManager(ctrl)
	manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	).AnyTimes()
	clk := testkit.NewStepClock(initial, step)
	provider := providermock.NewMockProvider(ctrl)
	if fixture.start != nil {
		provider.EXPECT().Start(gomock.Any(), gomock.Any()).DoAndReturn(
			func(context.Context, boundary.Credentials) (boundary.Step, error) { return fixture.start() },
		)
	}
	if fixture.answer != nil {
		provider.EXPECT().Continue(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(fixture.answer)
	}
	return New(provider, clk, manager, store, rand.Text), clk, store
}

func TestService_Continue(t *testing.T) {
	t.Parallel()
	caller := boundary.Caller{Issuer: "example", Subject: "bff"}
	in := StartParams{Caller: caller, AttemptID: "test-attempt-0001"}
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("再チャレンジで継続値だけ更新し元の期限を超えない", func(t *testing.T) {
			t.Parallel()
			ticket := boundary.Ticket{Kind: boundary.TOTP, State: "first", ExpiresAt: now.Add(time.Minute)}
			service, clk, claims := newScenario(t, fixtureProvider{
				start: func() (boundary.Step, error) { return boundary.Step{Ticket: &ticket}, nil },
				answer: func(_ context.Context, given boundary.Ticket, code string) (boundary.Step, error) {
					assert.Equal(t, "first", given.State)
					assert.Equal(t, "012345", code)
					return boundary.Step{Ticket: &boundary.Ticket{Kind: boundary.TOTP, State: "next"}}, nil
				},
			}, now, time.Second)
			claims.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
			start, err := service.Start(t.Context(), in)
			require.NoError(t, err)
			require.NotNil(t, start.Challenge)
			require.NoError(t, clk.Sleep(t.Context(), time.Second))

			params := ContinueParams{
				Caller:       caller,
				AttemptID:    in.AttemptID,
				Continuation: start.Challenge.Continuation,
				Kind:         boundary.TOTP,
				Code:         "012345",
			}
			next, err := service.Continue(t.Context(), params)
			require.NoError(t, err)
			require.NotNil(t, next.Challenge)
			assert.NotEqual(t, start.Challenge.Continuation, next.Challenge.Continuation)
			assert.Equal(t, now.Add(time.Minute), next.Challenge.ExpiresAt)
			_, err = service.Continue(t.Context(), params)
			require.ErrorIs(t, err, boundary.ErrExpired)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("他の呼出元は継続値を消費できず同時利用は一回だけ通る", func(t *testing.T) {
			t.Parallel()
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			var enteredOnce sync.Once
			t.Cleanup(func() { once.Do(func() { close(release) }) })
			service, _, claims := newScenario(t, fixtureProvider{
				start: func() (boundary.Step, error) {
					return boundary.Step{Ticket: &boundary.Ticket{Kind: boundary.TOTP, State: "first"}}, nil
				},
				answer: func(ctx context.Context, _ boundary.Ticket, _ string) (boundary.Step, error) {
					enteredOnce.Do(func() { close(entered) })
					select {
					case <-release:
					case <-ctx.Done():
						return boundary.Step{}, ctx.Err()
					}
					return boundary.Step{}, boundary.ErrProvider
				},
			}, now, time.Second)
			claims.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
			start, err := service.Start(t.Context(), in)
			require.NoError(t, err)
			require.NotNil(t, start.Challenge)

			params := ContinueParams{
				Caller: boundary.Caller{Issuer: "example", Subject: "other"}, AttemptID: in.AttemptID,
				Continuation: start.Challenge.Continuation, Kind: boundary.TOTP, Code: "012345",
			}
			_, err = service.Continue(t.Context(), params)
			require.ErrorIs(t, err, boundary.ErrExpired)
			params.Caller = caller
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, answerErr := service.Continue(ctx, params)
				done <- answerErr
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("先行リクエストがプロバイダーへ到達しません")
			}

			_, err = service.Continue(ctx, params)
			require.ErrorIs(t, err, boundary.ErrExpired)
			once.Do(func() { close(release) })
			require.ErrorIs(t, <-done, boundary.ErrProvider)
			_, err = service.Continue(t.Context(), params)
			require.ErrorIs(t, err, boundary.ErrExpired)
		})

		t.Run("期限ちょうどで継続値を拒否して上流を呼ばない", func(t *testing.T) {
			t.Parallel()
			service, clk, claims := newScenario(t, fixtureProvider{
				start: func() (boundary.Step, error) {
					return boundary.Step{Ticket: &boundary.Ticket{Kind: boundary.TOTP, State: "first"}}, nil
				},
			}, now, 3*time.Minute)
			claims.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
			start, err := service.Start(t.Context(), in)
			require.NoError(t, err)
			require.NotNil(t, start.Challenge)
			require.NoError(t, clk.Sleep(t.Context(), 3*time.Minute))
			_, err = service.Continue(t.Context(), ContinueParams{
				Caller: caller, AttemptID: in.AttemptID, Continuation: start.Challenge.Continuation, Kind: boundary.TOTP,
			})
			require.ErrorIs(t, err, boundary.ErrExpired)
		})
	})
}

func TestNew(t *testing.T) {
	t.Parallel()
	service := New(nil, nil, nil, nil, nil)
	require.NotNil(t, service)
	assert.Empty(t, service.pending.entries)
}

func TestService_Start(t *testing.T) {
	t.Parallel()
	in := StartParams{Caller: boundary.Caller{Issuer: "example", Subject: "bff"}, AttemptID: "test-attempt-0001"}
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("資格情報が拒否されても試行を予約し同じ開始を拒否する", func(t *testing.T) {
			t.Parallel()
			service, _, claims := newScenario(t, fixtureProvider{
				start: func() (boundary.Step, error) { return boundary.Step{}, apperror.ErrUnauthenticated },
			}, now, time.Second)
			gomock.InOrder(
				claims.EXPECT().Claim(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, claim idempotency.ClaimParams) (bool, error) {
					assert.Equal(t, now.Add(24*time.Hour), claim.ExpiresAt)
					assert.NotEqual(t, in.AttemptID, claim.Key)
					return true, nil
				}),
				claims.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(false, nil),
			)
			_, err := service.Start(t.Context(), in)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
			_, err = service.Start(t.Context(), in)
			require.ErrorIs(t, err, boundary.ErrExpired)
		})

		t.Run("予約のコミットが失敗した時はプロバイダーに入力を渡さない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			claims := idempotencymock.NewMockStore(ctrl)
			manager := txmock.NewMockManager(ctrl)
			provider := providermock.NewMockProvider(ctrl)
			now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
			start := StartParams{Caller: boundary.Caller{Issuer: "issuer", Subject: "bff"}, AttemptID: "attempt-000000001"}
			txCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			claims.EXPECT().Claim(txCtx, gomock.Any()).Return(true, nil)
			manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, fn func(context.Context) error) error {
				require.NoError(t, fn(txCtx))
				return apperror.ErrUnavailable
			})
			service := New(provider, testkit.NewMockClock(t, now), manager, claims, rand.Text)
			_, err := service.Start(t.Context(), start)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_Service_claim(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	claims := idempotencymock.NewMockStore(ctrl)
	manager := txmock.NewMockManager(ctrl)
	manager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	).Times(3)
	var reservations []idempotency.ClaimParams
	claims.EXPECT().Claim(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p idempotency.ClaimParams) (bool, error) {
			reservations = append(reservations, p)
			return true, nil
		},
	).Times(3)
	service := New(nil, nil, manager, claims, nil)
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	in := StartParams{Caller: boundary.Caller{Issuer: "issuer", Subject: "bff"}, AttemptID: "attempt-000000001"}
	require.NoError(t, service.claim(t.Context(), in, now))
	require.NoError(t, service.claim(t.Context(), in, now))
	in.Caller.Subject = "other-bff"
	require.NoError(t, service.claim(t.Context(), in, now))
	require.Len(t, reservations, 3)
	assert.Equal(t, reservations[0], reservations[1])
	assert.NotEqual(t, reservations[0].Scope, reservations[2].Scope)
	assert.Equal(t, reservations[0].Key, reservations[2].Key)
}

func Test_Service_finishStep(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	service := New(nil, testkit.NewMockClock(t, now), nil, nil, rand.Text)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応していない種類の追加入力は ErrUnsupported を返す", func(t *testing.T) {
			t.Parallel()

			_, err := service.finishStep(t.Context(), boundary.Step{Ticket: &boundary.Ticket{Kind: "unsupported"}},
				pendingChallenge{deadline: now.Add(time.Minute)})

			require.ErrorIs(t, err, boundary.ErrUnsupported)
		})

		t.Run("チャレンジの期限ちょうどならトークンを渡さず ErrExpired を返す", func(t *testing.T) {
			t.Parallel()

			got, err := service.finishStep(t.Context(), boundary.Step{Token: &boundary.Token{Value: "signed"}},
				pendingChallenge{deadline: now})

			require.ErrorIs(t, err, boundary.ErrExpired)
			assert.Equal(t, Result{}, got)
		})

		t.Run("プロバイダーが成功しても、取り消されていれば ErrCanceled を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := service.finishStep(ctx, boundary.Step{Token: &boundary.Token{Value: "signed"}},
				pendingChallenge{deadline: now.Add(time.Minute)})

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, Result{}, got)
		})

		t.Run("プロバイダーが成功しても、要求の期限が切れていれば ErrUnavailable を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 0)
			defer cancel()

			got, err := service.finishStep(ctx, boundary.Step{Token: &boundary.Token{Value: "signed"}},
				pendingChallenge{deadline: now.Add(time.Minute)})

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, Result{}, got)
		})
	})
}
