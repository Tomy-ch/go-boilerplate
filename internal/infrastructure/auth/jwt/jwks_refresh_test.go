package jwt

import (
	"context"
	"crypto"
	"crypto/rsa"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/httpclient"
	mock_httpclient "go-boilerplate/internal/infrastructure/httpclient/mock"
	"go-boilerplate/pkg/xerrors"
)

// blockedFetch は、取得を任意の時点まで足止めするモックの制御口です。
// entered は取得に入ったことを、release は取得を完了させてよいことを表します。
type blockedFetch struct {
	entered chan struct{}
	release chan struct{}
}

// refreshResult は、別 goroutine で走らせた refresh の戻り値です。
type refreshResult struct {
	fetched bool
	err     error
}

func Test_jwksResolver_refresh(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得成功時は keys / fetchedAt を更新する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(
				stubJWKSClient(t, jwksPublicJSON(t, &key.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)

			fetched, err := r.refresh(context.Background())
			require.NoError(t, err)
			assert.True(t, fetched)
			assert.Equal(t, fixedNow, r.fetchedAt)
			assert.Contains(t, r.keys, testKID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得失敗時は原因を返し lastErr へ保持する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			_, err := r.refresh(context.Background())
			require.ErrorIs(t, err, errBoom)
			assert.True(t, r.fetchedAt.IsZero())
		})

		t.Run("cooldown 中の再取得は再fetchせず直近の失敗原因を伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			// Times(1): 2 回目は cooldown で throttle され Do を呼ばない。
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			fetched1, err1 := r.refresh(context.Background())
			require.ErrorIs(t, err1, errBoom)
			assert.True(t, fetched1, "初回は実 fetch する")
			fetched2, err2 := r.refresh(context.Background())
			require.ErrorIs(t, err2, errBoom)
			assert.False(t, fetched2, "cooldown 中は throttle され fetch しない")
		})

		t.Run("本文が不正な取得も cooldown を起動し、明けるまで再取得も計上もしない", func(t *testing.T) {
			t.Parallel()
			cc := newCountingJWKSClient(t, []byte("{"))
			clk := newFakeClock(fixedNow)
			r := newJWKSResolver(cc, staticURL(jwksTestURL), time.Hour, nil, time.Minute, clk, nil)

			fetched, err := r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.True(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())

			clk.advance(time.Minute - time.Nanosecond)
			fetched, err = r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.False(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())

			clk.advance(time.Nanosecond)
			fetched, err = r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.True(t, fetched)
			assert.Equal(t, 2, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream, jwksDownstream}, cc.rejections())
		})

		t.Run("呼び出し元が離脱した後に届いた本文が不正でも、1 回だけ計上し cooldown が起動する", func(t *testing.T) {
			t.Parallel()
			cc := newCountingJWKSClient(t, []byte("{"))
			entered, release := make(chan struct{}, 2), make(chan struct{})
			urlFn := func(ctx context.Context) (string, error) {
				entered <- struct{}{}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-release:
					return jwksTestURL, nil
				}
			}
			r := newJWKSResolver(cc, urlFn, time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(t.Context())
			left := goRefresh(r, ctx)
			<-entered
			cancel()
			leftResult := <-left
			close(release)
			require.ErrorIs(t, leftResult.err, apperror.ErrCanceled)

			fetched, err := r.refresh(t.Context())
			require.ErrorIs(t, err, errJWKSMalformed)
			assert.False(t, fetched)
			assert.Equal(t, 1, cc.count())
			assert.Equal(t, []httpclient.Downstream{jwksDownstream}, cc.rejections())
		})

		t.Run("呼び出し元がキャンセルで離脱しても取得は完走し cooldown が起動する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()

			leftResult := <-left
			assert.False(t, leftResult.fetched, "離脱は未取得扱い（negative へ載せない）")
			require.ErrorIs(t, leftResult.err, apperror.ErrCanceled)

			close(blocked.release)
			fetched, err := r.refresh(context.Background())
			require.NoError(t, err)
			assert.False(t, fetched, "離脱した取得が cooldown を起動しているため再取得しない")
		})

		t.Run("離脱した取得の結果は他の呼び出し元が追加取得なしで使える", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()
			<-left
			close(blocked.release)

			got, err := r.ResolveKey(context.Background(), testKID)
			require.NoError(t, err)
			assert.Equal(t, &key.PublicKey, got)
		})

		t.Run("先行取得の完了を待つ側も自分の予算で離脱できる", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered

			// 先行取得が走っている間に別の呼び出し元が来る。取得権を待つ間も自分の deadline は効く。
			waiterCtx, waiterCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer waiterCancel()
			fetched, err := r.refresh(waiterCtx)
			assert.False(t, fetched)
			require.ErrorIs(t, err, apperror.ErrUnavailable)

			cancel()
			<-left
			close(blocked.release)
			_, _ = r.refresh(context.Background())
		})

		t.Run("呼び出し元が予算切れで離脱した場合は利用不能として返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err := r.refresh(ctx)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)

			close(blocked.release)
			_, _ = r.refresh(context.Background())
		})
	})
}

func Test_jwksResolver_fetchAndRecord(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得成功を lastAttempt と keys へ記録する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(
				stubJWKSClient(t, jwksPublicJSON(t, &key.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)

			require.NoError(t, r.fetchAndRecord(context.Background()))
			assert.Equal(t, fixedNow, r.lastAttempt)
			assert.Equal(t, fixedNow, r.fetchedAt)
			assert.Contains(t, r.keys, testKID)
			require.NoError(t, r.lastErr)
		})

		t.Run("公開鍵集合が変わる取得成功では不在確定を破棄する", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			r := newJWKSResolver(
				stubJWKSClient(t, jwksPublicJSON(t, &key.PublicKey)),
				staticURL(jwksTestURL),
				time.Hour,
				nil,
				0,
				newFakeClock(fixedNow),
				nil,
			)
			r.negative = map[string]struct{}{"absent-kid": {}}

			require.NoError(t, r.fetchAndRecord(context.Background()))
			assert.Empty(t, r.negative)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得失敗は lastErr へ記録し鍵の世代は進めない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			client.EXPECT().Do(gomock.Any(), gomock.Any()).Return(nil, errBoom).Times(1)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			require.ErrorIs(t, r.fetchAndRecord(context.Background()), errBoom)
			assert.Equal(t, fixedNow, r.lastAttempt, "失敗も試行として記録し cooldown を起動する")
			require.ErrorIs(t, r.lastErr, errBoom)
			assert.True(t, r.fetchedAt.IsZero())
		})
	})
}

func Test_sameKeySet(t *testing.T) {
	t.Parallel()

	keyA := newRSAKey(t)
	keyB := newRSAKey(t)
	base := map[string]crypto.PublicKey{testKID: &keyA.PublicKey, "kid-2": &keyB.PublicKey}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一 kid 集合は true", func(t *testing.T) {
			t.Parallel()
			other := map[string]crypto.PublicKey{"kid-2": &keyB.PublicKey, testKID: &keyA.PublicKey}
			assert.True(t, sameKeySet(base, other))
		})

		t.Run("kid が増減すると false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameKeySet(base, map[string]crypto.PublicKey{testKID: &keyA.PublicKey}))
		})

		t.Run("要素数が同じでも kid が異なると false", func(t *testing.T) {
			t.Parallel()
			other := map[string]crypto.PublicKey{testKID: &keyA.PublicKey, "kid-3": &keyB.PublicKey}
			assert.False(t, sameKeySet(base, other))
		})
	})
}

func Test_detachedErr(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセルでの離脱はキャンセルとして分類する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			err := detachedErr(ctx)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.NotErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("予算切れでの離脱は利用不能として分類する", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithDeadline(context.Background(), fixedNow)
			defer cancel()

			err := detachedErr(ctx)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_jwksResolver_Drain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("切り離して走っている取得の完了を待つ", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)

			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				client := mock_httpclient.NewMockClient(ctrl)
				blocked := newBlockedFetch(t, client, &key.PublicKey)
				r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

				ctx, cancel := context.WithCancel(context.Background())
				left := goRefresh(r, ctx)
				<-blocked.entered
				cancel()
				<-left

				drained := make(chan error, 1)
				go func() { drained <- r.Drain(context.Background()) }()
				synctest.Wait()
				assert.Empty(t, drained, "取得が終わるまで戻らない")

				close(blocked.release)
				require.NoError(t, <-drained)
				assert.Equal(t, fixedNow, r.lastAttempt, "待ち終えた時点で取得結果が記録されている")
			})
		})

		t.Run("待つ対象が無ければ即座に返る", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			require.NoError(t, r.Drain(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待ちきれずに ctx が終わった場合は利用不能として返す", func(t *testing.T) {
			t.Parallel()
			key := newRSAKey(t)
			ctrl := gomock.NewController(t)
			client := mock_httpclient.NewMockClient(ctrl)
			blocked := newBlockedFetch(t, client, &key.PublicKey)
			r := newJWKSResolver(client, staticURL(jwksTestURL), time.Hour, nil, 0, newFakeClock(fixedNow), nil)

			ctx, cancel := context.WithCancel(context.Background())
			left := goRefresh(r, ctx)
			<-blocked.entered
			cancel()
			<-left

			drainCtx, drainCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer drainCancel()
			err := r.Drain(drainCtx)
			close(blocked.release)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NoError(t, r.Drain(context.Background()))
		})
	})
}

// newBlockedFetch は、1 回だけ呼ばれ release まで応答しない Do をモックへ仕込みます。
// 実際の httpclient と同じく渡された ctx のキャンセルに反応するため、取得へ何の context が渡ったかが結果に現れます。
func newBlockedFetch(t *testing.T, client *mock_httpclient.MockClient, pub *rsa.PublicKey) blockedFetch {
	t.Helper()
	b := blockedFetch{entered: make(chan struct{}), release: make(chan struct{})}
	body := jwksPublicJSON(t, pub)
	client.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *httpclient.Request) (*httpclient.Response, error) {
			close(b.entered)
			select {
			case <-ctx.Done():
				return nil, xerrors.Wrap(apperror.ErrCanceled, "canceled")
			case <-b.release:
				return &httpclient.Response{StatusCode: 200, Body: body}, nil
			}
		},
	).Times(1)
	return b
}

// goRefresh は refresh を別 goroutine で走らせ、その戻り値を 1 度だけ送ります。
func goRefresh(r *jwksResolver, ctx context.Context) <-chan refreshResult {
	out := make(chan refreshResult, 1)
	go func() {
		fetched, err := r.refresh(ctx)
		out <- refreshResult{fetched: fetched, err: err}
	}()
	return out
}
