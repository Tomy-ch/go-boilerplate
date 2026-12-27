package checkout

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	exchangeratebndry "go-boilerplate/internal/usecase/boundary/exchangerate"
	mock_exchangerate "go-boilerplate/internal/usecase/boundary/exchangerate/mock"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/idempotency"
	purchaseuc "go-boilerplate/internal/usecase/purchase"
	mock_purchase "go-boilerplate/internal/usecase/purchase/mock"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
)

const statusCreated = 201

type insideRunOnce struct{}

type fixture struct {
	purchase *mock_purchase.MockUsecase
	gateway  *mock_exchangerate.MockGateway
	store    *mock_idempotency.MockStore
	uc       *usecase
}

func newFixture(t *testing.T) fixture {
	t.Helper()

	ctrl := gomock.NewController(t)
	f := fixture{
		purchase: mock_purchase.NewMockUsecase(ctrl),
		gateway:  mock_exchangerate.NewMockGateway(ctrl),
		store:    mock_idempotency.NewMockStore(ctrl),
	}
	txm := mock_tx.NewMockManager(ctrl)
	txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	).AnyTimes()
	f.uc = &usecase{
		tracer:   observability.NewNoopTracerFactory(t).Usecase(),
		purchase: f.purchase,
		gateway:  f.gateway,
		idem: idempotency.Deps{
			Txm: txm, Store: f.store, Clock: clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)),
		},
	}
	return f
}

// rememberResponses は、Complete で受け取った応答を、その後の Get で返すストアにします。
func (f fixture) rememberResponses() {
	var entry *idempotencybndry.Record
	f.store.EXPECT().Claim(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p idempotencybndry.ClaimParams) (bool, error) {
			entry = &idempotencybndry.Record{Status: idempotencybndry.StatusClaimed, Fingerprint: p.Fingerprint}
			return true, nil
		},
	).Times(1)
	f.store.EXPECT().Complete(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, p idempotencybndry.CompleteParams) error {
			entry.Status, entry.ResponsePayload = idempotencybndry.StatusCompleted, p.ResponsePayload
			return nil
		},
	).Times(1)
	f.store.EXPECT().Get(gomock.Any(), "scope", "key").DoAndReturn(
		func(context.Context, string, string) (*idempotencybndry.Record, error) { return entry, nil },
	).AnyTimes()
}

// runWithKey は、handler と同じく idempotency.Run で包む RunOnce です。
func (f fixture) runWithKey(ctx context.Context, fn func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
	view, _, err := idempotency.Run(ctx, f.uc.idem, statusCreated, fn)
	return view, err
}

func passThrough(ctx context.Context, fn func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
	return fn(ctx)
}

func keyedContext(fingerprint string) context.Context {
	return idempotency.WithRequest(context.Background(), idempotency.Request{
		Scope: "scope", Key: "key", Fingerprint: []byte(fingerprint),
	})
}

func jpyRate(t *testing.T, value string) *exchangeratebndry.Rate {
	t.Helper()
	return &exchangeratebndry.Rate{
		Base: "USD", Quote: "JPY", Value: decimaltestkit.MustParse(t, value), Date: "2026-07-21",
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を保持したユースケースを生成する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			tf := observability.NewNoopTracerFactory(t)

			assert.Equal(t, f.uc, New(f.purchase, f.gateway, f.uc.idem, tf))
		})
	})
}

func Test_usecase_CreatePurchase(t *testing.T) {
	t.Parallel()

	couponID := uuidtestkit.NewTestFromSalt(t, "checkout_coupon")
	params := CreatePurchaseParams{
		UserID:   uuidtestkit.NewTestFromSalt(t, "checkout_user"),
		Details:  []purchaseuc.DetailParam{{ProductID: uuidtestkit.NewTestFromSalt(t, "checkout_product"), Quantity: 2}},
		CouponID: &couponID,
	}
	withJPY := params
	withJPY.DisplayCurrency = new("JPY")
	created := purchaseuc.PurchaseView{Code: "first", TotalAmount: 10000}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表示通貨が未指定なら、保存済みの結果も為替も見ずに、runOnceの中で購入だけを行う", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), purchaseuc.CreatePurchaseParams{
				UserID: params.UserID, Details: params.Details, CouponID: params.CouponID,
			}).DoAndReturn(func(ctx context.Context, _ purchaseuc.CreatePurchaseParams) (purchaseuc.PurchaseView, error) {
				assert.Equal(t, true, ctx.Value(insideRunOnce{}))
				return created, nil
			})

			view, err := f.uc.CreatePurchase(keyedContext("same"), params,
				func(ctx context.Context, fn func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
					return fn(context.WithValue(ctx, insideRunOnce{}, true))
				})

			require.NoError(t, err)
			assert.Equal(t, PurchaseView{Purchase: created}, view)
		})

		t.Run("レートはrunOnceの前に取得し、購入はrunOnceが渡したctxで行う", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			var calls []string
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").DoAndReturn(
				func(context.Context, string, string) (*exchangeratebndry.Rate, error) {
					calls = append(calls, "rate")
					return jpyRate(t, "150.5"), nil
				},
			)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ purchaseuc.CreatePurchaseParams) (purchaseuc.PurchaseView, error) {
					calls = append(calls, "purchase")
					assert.Equal(t, true, ctx.Value(insideRunOnce{}))
					return created, nil
				},
			)

			view, err := f.uc.CreatePurchase(context.Background(), withJPY,
				func(ctx context.Context, fn func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
					calls = append(calls, "runOnce")
					return fn(context.WithValue(ctx, insideRunOnce{}, true))
				})

			require.NoError(t, err)
			assert.Equal(t, []string{"rate", "runOnce", "purchase"}, calls)
			assert.Equal(t, created, view.Purchase)
			require.NotNil(t, view.ReferenceAmount)
			assert.Equal(t, int64(15050), view.ReferenceAmount.Amount)
		})

		t.Run("runOnceが処理を再実行しても取得は1回で、最後の合計から参考換算額を計算する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(jpyRate(t, "150.5"), nil).Times(1)
			gomock.InOrder(
				f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(created, nil),
				f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(purchaseuc.PurchaseView{TotalAmount: 20000}, nil),
			)

			view, err := f.uc.CreatePurchase(context.Background(), withJPY,
				func(ctx context.Context, fn func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
					_, err := fn(ctx)
					require.NoError(t, err)
					return fn(ctx)
				})

			require.NoError(t, err)
			require.NotNil(t, view.ReferenceAmount)
			assert.Equal(t, int64(30100), view.ReferenceAmount.Amount)
		})

		t.Run("runOnceが返した結果をそのまま返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(jpyRate(t, "150.5"), nil)
			stored := PurchaseView{Purchase: purchaseuc.PurchaseView{Code: "stored", TotalAmount: 10000}}

			view, err := f.uc.CreatePurchase(context.Background(), withJPY,
				func(context.Context, func(context.Context) (PurchaseView, error)) (PurchaseView, error) {
					return stored, nil
				})

			require.NoError(t, err)
			assert.Equal(t, stored, view)
		})

		t.Run("為替が失敗しても購入は成立し、参考換算額はnilになる", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(nil, apperror.ErrUnavailable)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(created, nil)

			view, err := f.uc.CreatePurchase(context.Background(), withJPY, passThrough)

			require.NoError(t, err)
			assert.Equal(t, PurchaseView{Purchase: created}, view)
		})

		t.Run("完了済みのキーの再送は、為替も購入も呼ばずに初回の結果を返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.rememberResponses()
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(jpyRate(t, "150.5"), nil).Times(1)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(created, nil).Times(1)

			first, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)
			require.NoError(t, err)
			require.NotNil(t, first.ReferenceAmount)

			again, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)
			require.NoError(t, err)
			require.NotNil(t, again.ReferenceAmount)
			assert.Equal(t, "first", again.Purchase.Code)
			assert.Equal(t, "JPY", again.ReferenceAmount.Currency)
			assert.Equal(t, int64(15050), again.ReferenceAmount.Amount)
			assert.Equal(t, "150.5", again.ReferenceAmount.Rate.String())
			assert.Equal(t, "2026-07-21", again.ReferenceAmount.RateDate)
		})

		t.Run("初回の参考換算額がnilなら、再送もnilを返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.rememberResponses()
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(nil, apperror.ErrUnavailable).Times(1)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(created, nil).Times(1)

			_, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)
			require.NoError(t, err)

			again, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)
			require.NoError(t, err)
			assert.Equal(t, "first", again.Purchase.Code)
			assert.Nil(t, again.ReferenceAmount)
		})

		t.Run("取得の間に別の要求が完了したら、取得したレートを使わずに保存済みの結果を返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			gomock.InOrder(
				f.store.EXPECT().Get(gomock.Any(), "scope", "key").Return(nil, nil),
				f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(jpyRate(t, "150.5"), nil),
				f.store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(false, nil),
				f.store.EXPECT().Get(gomock.Any(), "scope", "key").Return(&idempotencybndry.Record{
					Status:          idempotencybndry.StatusCompleted,
					Fingerprint:     []byte("same"),
					ResponsePayload: []byte(`{"Purchase":{"Code":"other"},"ReferenceAmount":null}`),
				}, nil),
			)

			view, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)

			require.NoError(t, err)
			assert.Equal(t, "other", view.Purchase.Code)
			assert.Nil(t, view.ReferenceAmount)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入の失敗はそのまま伝播する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(jpyRate(t, "150.5"), nil)
			f.purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(purchaseuc.PurchaseView{}, apperror.ErrConflict)

			view, err := f.uc.CreatePurchase(context.Background(), withJPY, passThrough)

			require.ErrorIs(t, err, apperror.ErrConflict)
			assert.Equal(t, PurchaseView{}, view)
		})

		t.Run("取得の間に要求が取り消されたら、取得の結果によらず購入を始めずにErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").DoAndReturn(
				func(context.Context, string, string) (*exchangeratebndry.Rate, error) {
					cancel()
					return jpyRate(t, "150.5"), nil
				},
			)

			_, err := f.uc.CreatePurchase(ctx, withJPY, passThrough)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("取得の間に要求の期限が切れたら、取得のエラーの種類によらず購入を始めずにErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			ctx, cancel := context.WithDeadline(context.Background(), time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
			t.Cleanup(cancel)
			f.gateway.EXPECT().GetRate(gomock.Any(), "USD", "JPY").Return(nil, apperror.ErrNotFound)

			_, err := f.uc.CreatePurchase(ctx, withJPY, passThrough)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("キーが別の要求に使われていれば、為替も購入も呼ばずにErrKeyReusedを返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.store.EXPECT().Get(gomock.Any(), "scope", "key").Return(&idempotencybndry.Record{
				Status: idempotencybndry.StatusCompleted, Fingerprint: []byte("another"),
			}, nil)

			_, err := f.uc.CreatePurchase(keyedContext("same"), withJPY, f.runWithKey)

			require.ErrorIs(t, err, idempotency.ErrKeyReused)
		})
	})
}

func Test_interrupted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消しはErrCanceledにし、取得のエラーは文言だけを残す", func(t *testing.T) {
			t.Parallel()

			err := interrupted(context.Canceled, apperror.ErrNotFound)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.ErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, apperror.ErrNotFound)
			require.ErrorContains(t, err, apperror.ErrNotFound.Error())
		})

		t.Run("期限切れはErrUnavailableにし、ErrCanceledにはしない", func(t *testing.T) {
			t.Parallel()

			err := interrupted(context.DeadlineExceeded, nil)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_referenceAmount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("セントの合計を基軸通貨へ戻し、端数を切り上げ側に丸めた整数で返す", func(t *testing.T) {
			t.Parallel()

			actual := referenceAmount(jpyRate(t, "150.5"), 100)

			// 1.00 USD × 150.5 = 150.5 JPY
			require.NotNil(t, actual)
			assert.Equal(t, "JPY", actual.Currency)
			assert.Equal(t, int64(151), actual.Amount)
			assert.Equal(t, "150.5", actual.Rate.String())
			assert.Equal(t, "2026-07-21", actual.RateDate)
		})

		t.Run("レートが無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, referenceAmount(nil, 10000))
		})

		t.Run("換算額が整数の範囲を超えればnilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, referenceAmount(jpyRate(t, "1e19"), 10000))
		})
	})
}
