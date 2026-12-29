package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	v1purchases "go-boilerplate/internal/controller/handler/v1/purchases"
	"go-boilerplate/internal/controller/handler/v1/purchases/gen"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/httpclient"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/infrastructure/webapi/exchangerate"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	"go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/observability/testkit"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	checkoutuc "go-boilerplate/internal/usecase/checkout"
	mock_checkoutuc "go-boilerplate/internal/usecase/checkout/mock"
	"go-boilerplate/internal/usecase/idempotency"
	purchaseuc "go-boilerplate/internal/usecase/purchase"
	mock_purchaseuc "go-boilerplate/internal/usecase/purchase/mock"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var spanAttributeLine = regexp.MustCompile(`(?m)^ .*\n`)

func purchaseViewFixture(t *testing.T) purchaseuc.PurchaseView {
	t.Helper()
	return purchaseuc.PurchaseView{
		Code:           "int-code",
		UserID:         uuidtestkit.NewTestFromSalt(t, "int_user"),
		StatusID:       uuidtestkit.NewTestFromSalt(t, "int_status"),
		SubtotalAmount: 160000,
		TaxAmount:      16000,
		ShippingFee:    500,
		TotalAmount:    176500,
		Details: []purchaseuc.PurchaseDetailView{
			{ProductID: uuidtestkit.NewTestFromSalt(t, "int_prod"), Quantity: 2, UnitPrice: decimaltestkit.MustParse(t, "800")},
		},
		OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
	}
}

func purchaseRequestBody(t *testing.T) *gen.PostPurchasesJSONRequestBody {
	t.Helper()
	return &gen.PostPurchasesJSONRequestBody{
		Details: []gen.PurchaseDetailInput{
			{ProductId: uuidtestkit.NewTestFromSalt(t, "int_prod").ToPrimitive(), Quantity: 2},
		},
	}
}

func availablePurchaseUser(t *testing.T, e *echo.Echo) http.Header {
	t.Helper()
	id, err := uuid.Parse("b7f64798-7321-242b-e4ff-115f6a0b7810")
	require.NoError(t, err)
	return MakeAvailableUserID(t, e, id)
}

// TestV1PurchasesSpans は、OTel の global を差し替えるため直列に実行します。
func TestV1PurchasesSpans(t *testing.T) {
	post := func(t *testing.T, purchases int, key string) (int, string) {
		t.Helper()

		e, rec := tracedEcho(t)
		ctrl := gomock.NewController(t)
		checkout := mock_checkoutuc.NewMockUsecase(ctrl)
		checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil).Times(purchases)
		store := mock_idempotency.NewMockStore(ctrl)
		store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()
		store.EXPECT().Complete(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		txm := mock_tx.NewMockManager(ctrl)
		txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
		).AnyTimes()
		clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
		v1purchases.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()), nil, checkout,
			idempotency.Deps{Txm: txm, Store: store, Clock: clk})

		headers := availablePurchaseUser(t, e)
		if key != "" {
			headers.Set("Idempotency-Key", key)
		}
		res := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)

		return res.StatusCode, spanAttributeLine.ReplaceAllString(rec.Render(), "")
	}

	const accepted = `1 "POST /v1/purchases" kind=server status=Unset:"" scope="github.com/labstack/echo-opentelemetry" trace=T1 parent=none
1.1 "controller.purchases.PostPurchases" kind=internal status=Unset:"" scope="controller.purchases" trace=T1 parent=1
`

	t.Run("正常系", func(t *testing.T) {
		t.Run("冪等性キーがあればControllerのspanを1つ作る", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			status, spans := post(t, 1, "integration-key-1")

			require.Equal(t, http.StatusCreated, status)
			assert.Equal(t, accepted, spans)
		})

		t.Run("冪等性キーが無くてもControllerのspanを1つ作る", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			status, spans := post(t, 1, "")

			require.Equal(t, http.StatusCreated, status)
			assert.Equal(t, accepted, spans)
		})

		t.Run("初回も保存済みの応答を返す再送もControllerのspanの中で冪等性を通す", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			e, rec := tracedEcho(t)
			ctrl := gomock.NewController(t)
			received, transacted, executed := make(chan context.Context, 2), make(chan context.Context, 2), make(chan context.Context, 2)
			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ checkoutuc.CreatePurchaseParams, runOnce checkoutuc.RunOnce) (checkoutuc.PurchaseView, error) {
					received <- ctx

					return runOnce(ctx, func(ctx context.Context) (checkoutuc.PurchaseView, error) {
						executed <- ctx

						return checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil
					})
				},
			).Times(2)
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, fn func(context.Context) error) error {
					transacted <- ctx

					return fn(ctx)
				},
			).Times(2)
			clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
			v1purchases.BindHandler(e, observability.NewTracerFactory(rec.TracerProvider()), nil, checkout,
				idempotency.Deps{Txm: txm, Store: rememberingStore(t), Clock: clk})
			headers := availablePurchaseUser(t, e)
			headers.Set("Idempotency-Key", "integration-key-1")
			srv := StartServer(t, e)
			spanOf := func(ctx context.Context) string {
				_, spanID := testkit.SpanIDsOf(ctx)

				return rec.Relabel(spanID)
			}

			requirePurchaseCode(t, srv.DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers), "int-code")
			requirePurchaseCode(t, srv.DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers), "int-code")

			require.Len(t, received, 2)
			assert.Equal(t, "1.1", spanOf(<-received))
			assert.Equal(t, "2.1", spanOf(<-received))
			require.Len(t, transacted, 2)
			assert.Equal(t, "1.1", spanOf(<-transacted))
			assert.Equal(t, "2.1", spanOf(<-transacted))
			require.Len(t, executed, 1)
			assert.Equal(t, "1.1", spanOf(<-executed))
			assert.Equal(t, []string{
				`1.1 "controller.purchases.PostPurchases" kind=internal status=Unset:"" ` +
					`scope="controller.purchases" trace=T1 parent=1` + "\n",
				`2.1 "controller.purchases.PostPurchases" kind=internal status=Unset:"" ` +
					`scope="controller.purchases" trace=T2 parent=2` + "\n",
			}, controllerSpans(rec))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("冪等性キーの検証に落ちればControllerのspanを作らない", func(t *testing.T) {
			t.Setenv(tracesSamplerEnv, "always_on")
			status, spans := post(t, 0, "invalid key")

			require.Equal(t, http.StatusBadRequest, status)
			assert.Equal(t, `1 "POST /v1/purchases" kind=server status=Unset:"" `+
				`scope="github.com/labstack/echo-opentelemetry" trace=T1 parent=none`+"\n", spans)
		})
	})
}

// rememberingStore は、保存した応答を scope とキーの組で覚え、複数のサーバーで共有できるストアです。
func rememberingStore(t *testing.T) *mock_idempotency.MockStore {
	t.Helper()

	var mu sync.Mutex
	entries := map[[2]string]idempotencybndry.Record{}
	store := mock_idempotency.NewMockStore(gomock.NewController(t))
	store.EXPECT().Claim(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params idempotencybndry.ClaimParams) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			id := [2]string{params.Scope, params.Key}
			if _, exists := entries[id]; exists {
				return false, nil
			}
			entries[id] = idempotencybndry.Record{Status: idempotencybndry.StatusClaimed, Fingerprint: params.Fingerprint}
			return true, nil
		},
	).AnyTimes()
	store.EXPECT().Complete(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params idempotencybndry.CompleteParams) error {
			mu.Lock()
			defer mu.Unlock()
			id := [2]string{params.Scope, params.Key}
			entry := entries[id]
			entry.Status = idempotencybndry.StatusCompleted
			entry.ResponsePayload = params.ResponsePayload
			entries[id] = entry
			return nil
		},
	).AnyTimes()
	store.EXPECT().Get(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, scope, key string) (*idempotencybndry.Record, error) {
			mu.Lock()
			defer mu.Unlock()
			entry := entries[[2]string{scope, key}]
			return &entry, nil
		},
	).AnyTimes()
	return store
}

// purchaseWithKey は、userID の購入を同じキーと本文で path へ送ります。購入が実行されれば、応答の code は code になります。code が空なら、購入が実行された時点で失敗します。
func purchaseWithKey(t *testing.T, store *mock_idempotency.MockStore, userID uuid.UUID, code, path string) *http.Response {
	t.Helper()

	if code == "" {
		return purchaseViewWithKey(t, store, userID, nil, path)
	}
	purchase := purchaseViewFixture(t)
	purchase.Code = code
	return purchaseViewWithKey(t, store, userID, &purchase, path)
}

// purchaseViewWithKey は、[purchaseWithKey] と同じ要求を送ります。購入が実行されれば、purchase を返します。purchase が nil なら、購入が実行された時点で失敗します。
func purchaseViewWithKey(
	t *testing.T, store *mock_idempotency.MockStore, userID uuid.UUID, purchase *purchaseuc.PurchaseView, path string,
) *http.Response {
	t.Helper()

	e := echo.New()
	UseAppErrorHandler(t, e)
	ctrl := gomock.NewController(t)
	var view checkoutuc.PurchaseView
	if purchase != nil {
		view.Purchase = *purchase
	}
	checkout := mock_checkoutuc.NewMockUsecase(ctrl)
	checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, params checkoutuc.CreatePurchaseParams, runOnce checkoutuc.RunOnce) (checkoutuc.PurchaseView, error) {
			if params.DisplayCurrency != nil {
				view.ReferenceAmount = &checkoutuc.ReferenceAmountView{
					Currency: *params.DisplayCurrency,
					Amount:   26475,
					Rate:     decimaltestkit.MustParse(t, "150.5"),
					RateDate: "2026-07-21",
				}
			}
			return runOnce(ctx, func(context.Context) (checkoutuc.PurchaseView, error) {
				assert.NotNil(t, purchase, "再送で購入を実行してはならない")
				return view, nil
			})
		},
	)
	txm := mock_tx.NewMockManager(ctrl)
	txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	)
	clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	v1purchases.BindHandler(e, observability.NewNoopTracerFactory(t), nil, checkout, idempotency.Deps{Txm: txm, Store: store, Clock: clk})

	headers := MakeAvailableUserID(t, e, userID)
	headers.Set("Idempotency-Key", "integration-key-shared")
	return StartServer(t, e).DoJSON(http.MethodPost, path, purchaseRequestBody(t), headers)
}

func requirePurchaseCode(t *testing.T, res *http.Response, code string) {
	t.Helper()

	require.Equal(t, http.StatusCreated, res.StatusCode)
	var body gen.PurchaseResponse
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	require.Equal(t, code, body.Code)
}

func TestV1Purchases_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("POST /v1/purchasesが購入を作成し201を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().
				CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)
			require.Equal(t, http.StatusCreated, actual.StatusCode)

			var body gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			assert.Equal(t, "int-code", body.Code)
			require.Len(t, body.Details, 1)
		})

		t.Run("Idempotency-Key付きでclaim→completeし201を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ checkoutuc.CreatePurchaseParams, runOnce checkoutuc.RunOnce) (checkoutuc.PurchaseView, error) {
					return runOnce(ctx, func(context.Context) (checkoutuc.PurchaseView, error) {
						return checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil
					})
				},
			)

			store := mock_idempotency.NewMockStore(ctrl)
			store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(true, nil)
			store.EXPECT().Complete(gomock.Any(), gomock.Any()).Return(nil)
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
			)
			clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{Txm: txm, Store: store, Clock: clk})

			headers := availablePurchaseUser(t, e)
			headers.Set("Idempotency-Key", "integration-key-1")
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)
			require.Equal(t, http.StatusCreated, actual.StatusCode)

			var body gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			assert.Equal(t, "int-code", body.Code)
		})

		t.Run("同じIdempotency-Keyでも、再送には初回の応答を、別の利用者にはその人の購入を返す", func(t *testing.T) {
			t.Parallel()

			store := rememberingStore(t)
			owner := uuidtestkit.NewTestFromSalt(t, "purchase_owner")
			other := uuidtestkit.NewTestFromSalt(t, "purchase_other")

			requirePurchaseCode(t, purchaseWithKey(t, store, owner, "first", "/v1/purchases"), "first")
			requirePurchaseCode(t, purchaseWithKey(t, store, owner, "", "/v1/purchases"), "first")
			requirePurchaseCode(t, purchaseWithKey(t, store, other, "other", "/v1/purchases"), "other")
		})

		t.Run("同じIdempotency-Keyと同じdisplayCurrencyの再送には、参考換算額を含む初回の応答を返す", func(t *testing.T) {
			t.Parallel()

			store := rememberingStore(t)
			owner := uuidtestkit.NewTestFromSalt(t, "purchase_owner")
			const path = "/v1/purchases?displayCurrency=JPY"

			first := purchaseWithKey(t, store, owner, "first", path)
			require.Equal(t, http.StatusCreated, first.StatusCode)
			var firstBody gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(first.Body).Decode(&firstBody))
			require.Equal(t, "first", firstBody.Code)
			require.NotNil(t, firstBody.ReferenceAmount)
			require.Equal(t, "JPY", firstBody.ReferenceAmount.Currency)
			require.Equal(t, int64(26475), firstBody.ReferenceAmount.Amount)
			require.Equal(t, "150.5", firstBody.ReferenceAmount.Rate)
			require.Equal(t, "2026-07-21", firstBody.ReferenceAmount.RateDate)

			replayed := purchaseWithKey(t, store, owner, "", path)
			require.Equal(t, http.StatusCreated, replayed.StatusCode)
			var replayedBody gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(replayed.Body).Decode(&replayedBody))
			assert.Equal(t, firstBody, replayedBody)
		})

		t.Run("上限のあるクーポンを適用した購入の再送には、上限を含む初回の応答を返す", func(t *testing.T) {
			t.Parallel()

			store := rememberingStore(t)
			owner := uuidtestkit.NewTestFromSalt(t, "purchase_owner")
			first := purchaseViewFixture(t)
			first.AppliedCoupon = &purchaseuc.AppliedCouponView{
				ID:                uuidtestkit.NewTestFromSalt(t, "purchase_capped_coupon"),
				DiscountKind:      "rate",
				DiscountValue:     decimaltestkit.MustParse(t, "0.10"),
				DiscountMaxAmount: ptr.To(int64(2000)),
				ScopeKind:         "all",
			}

			created := purchaseViewWithKey(t, store, owner, &first, "/v1/purchases")
			require.Equal(t, http.StatusCreated, created.StatusCode)
			var createdBody gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(created.Body).Decode(&createdBody))
			require.NotNil(t, createdBody.AppliedCoupon)
			require.Equal(t, ptr.To(int64(2000)), createdBody.AppliedCoupon.Discount.MaxAmount)

			replayed := purchaseViewWithKey(t, store, owner, nil, "/v1/purchases")
			require.Equal(t, http.StatusCreated, replayed.StatusCode)
			var replayedBody gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(replayed.Body).Decode(&replayedBody))
			assert.Equal(t, createdBody, replayedBody)
		})

		t.Run("displayCurrency指定時はreferenceAmountを含める", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			view := checkoutuc.PurchaseView{
				Purchase: purchaseViewFixture(t),
				ReferenceAmount: &checkoutuc.ReferenceAmountView{
					Currency: "JPY",
					Amount:   26475,
					Rate:     decimaltestkit.MustParse(t, "150.5"),
					RateDate: "2026-07-21",
				},
			}
			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).Return(view, nil)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases?displayCurrency=JPY", purchaseRequestBody(t), headers)
			require.Equal(t, http.StatusCreated, actual.StatusCode)

			var body gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			require.NotNil(t, body.ReferenceAmount)
			assert.Equal(t, int64(26475), body.ReferenceAmount.Amount)
		})

		t.Run("exchange障害時はreferenceAmountがnullでも購入は成立する", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().
				CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases?displayCurrency=JPY", purchaseRequestBody(t), headers)
			require.Equal(t, http.StatusCreated, actual.StatusCode)

			var body gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			assert.Nil(t, body.ReferenceAmount)
		})

		t.Run("為替サービスが200で不正な本文を返しても購入は成立し、invalid_responseが計上される", func(t *testing.T) {
			t.Parallel()

			fx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"rate":0}`))
			}))
			t.Cleanup(fx.Close)
			rec := testkit.NewMetricRecorder(t)
			hm, err := metrics.NewHTTPClientMetrics(rec.MeterProvider())
			require.NoError(t, err)
			client := httpclient.New(
				otelhttpclient.NewNoopHTTPClientTransport(t), clocktest.NewNoopSleeper(t), system.NewClock(),
				httpclient.NewRegistry(nil), hm,
			)
			tf := observability.NewNoopTracerFactory(t)
			purchase := mock_purchaseuc.NewMockUsecase(gomock.NewController(t))
			purchase.EXPECT().CreatePurchase(gomock.Any(), gomock.Any()).Return(purchaseViewFixture(t), nil).Times(1)
			e := echo.New()
			v1purchases.BindHandler(e, tf, nil, checkoutuc.New(
				purchase, exchangerate.New(exchangerate.Endpoint(fx.URL), client, tf), idempotency.Deps{}, tf,
			), idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases?displayCurrency=JPY", purchaseRequestBody(t), headers)
			require.Equal(t, http.StatusCreated, actual.StatusCode)

			var body gen.PurchaseResponse
			require.NoError(t, json.NewDecoder(actual.Body).Decode(&body))
			assert.Nil(t, body.ReferenceAmount)
			rendered := rec.Render(t)
			assert.Regexp(t, ` httpclient\.requests .*\n  \{downstream=STRING:"exchangerate" status_class=STRING:"2xx"\} value=1\n(?:\S|$)`, rendered)
			assert.Regexp(
				t,
				` httpclient\.errors .*\n  \{downstream=STRING:"exchangerate" reason=STRING:"invalid_response"\} value=1\n(?:\S|$)`,
				rendered,
			)
			assert.NotContains(t, rendered, "httpclient.retries")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("売り越し（在庫不足）は409を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{}, domainpurchase.ErrInsufficientStock)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)
			AssertErrorResponse(t, actual, http.StatusConflict)
		})

		t.Run("廃番の商品を含む購入は409を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{}, domainpurchase.ErrProductDiscontinued)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)
			AssertErrorResponse(t, actual, http.StatusConflict)
		})

		t.Run("同じIdempotency-Keyを別の本文に使うと422でIDEMPOTENCY_KEY_REUSEDを返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ checkoutuc.CreatePurchaseParams, runOnce checkoutuc.RunOnce) (checkoutuc.PurchaseView, error) {
					return runOnce(ctx, func(context.Context) (checkoutuc.PurchaseView, error) {
						assert.Fail(t, "別の要求に使われたキーで購入してはならない")
						return checkoutuc.PurchaseView{}, nil
					})
				},
			)

			store := mock_idempotency.NewMockStore(ctrl)
			store.EXPECT().Claim(gomock.Any(), gomock.Any()).Return(false, nil)
			store.EXPECT().Get(gomock.Any(), gomock.Any(), "integration-key-reused").Return(&idempotencybndry.Record{
				Status:      idempotencybndry.StatusCompleted,
				Fingerprint: []byte("another-request"),
			}, nil)
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
			)
			clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{Txm: txm, Store: store, Clock: clk})

			headers := availablePurchaseUser(t, e)
			headers.Set("Idempotency-Key", "integration-key-reused")
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", purchaseRequestBody(t), headers)
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", errResp.Code)
		})

		t.Run("同じIdempotency-KeyでdisplayCurrencyを足すと422でIDEMPOTENCY_KEY_REUSEDを返す", func(t *testing.T) {
			t.Parallel()

			store := rememberingStore(t)
			owner := uuidtestkit.NewTestFromSalt(t, "purchase_owner")

			requirePurchaseCode(t, purchaseWithKey(t, store, owner, "first", "/v1/purchases"), "first")
			actual := purchaseWithKey(t, store, owner, "", "/v1/purchases?displayCurrency=JPY")
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", errResp.Code)
		})

		t.Run("同じIdempotency-KeyでdisplayCurrencyを外すと422でIDEMPOTENCY_KEY_REUSEDを返す", func(t *testing.T) {
			t.Parallel()

			store := rememberingStore(t)
			owner := uuidtestkit.NewTestFromSalt(t, "purchase_owner")

			requirePurchaseCode(t, purchaseWithKey(t, store, owner, "first", "/v1/purchases?displayCurrency=JPY"), "first")
			actual := purchaseWithKey(t, store, owner, "", "/v1/purchases")
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", errResp.Code)
		})

		t.Run("明細が空配列の場合は422を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{}, domainpurchase.ErrEmptyDetails)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			headers := availablePurchaseUser(t, e)
			actual := StartServer(
				t,
				e,
			).DoJSON(http.MethodPost, "/v1/purchases", &gen.PostPurchasesJSONRequestBody{Details: []gen.PurchaseDetailInput{}}, headers)
			AssertErrorResponse(t, actual, http.StatusUnprocessableEntity)
		})

		assertPurchasesPostRejected := func(t *testing.T, body any) {
			t.Helper()

			e := echo.New()
			UseAppErrorHandler(t, e)
			checkout := mock_checkoutuc.NewMockUsecase(gomock.NewController(t))
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			v1purchases.BindHandler(e, observability.NewNoopTracerFactory(t), nil, checkout, idempotency.Deps{})
			headers := availablePurchaseUser(t, e)
			useOpenAPIValidation(t, e)

			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", body, headers)

			AssertErrorResponse(t, actual, http.StatusBadRequest)
		}

		t.Run("宣言に無いフィールドを含む本文は400で弾かれる", func(t *testing.T) {
			t.Parallel()

			assertPurchasesPostRejected(t, map[string]any{
				"details":    []map[string]any{{"productId": uuidtestkit.NewTestFromSalt(t, "int_prod").ToPrimitive(), "quantity": 2}},
				"couponCode": "SUMMER",
			})
		})

		t.Run("detailsの要素に宣言に無いフィールドを含む本文は400で弾かれる", func(t *testing.T) {
			t.Parallel()

			assertPurchasesPostRejected(t, map[string]any{
				"details": []map[string]any{
					{
						"productId": uuidtestkit.NewTestFromSalt(t, "int_prod").ToPrimitive(),
						"quantity":  2,
						"unitPrice": "800",
					},
				},
			})
		})

		t.Run("同一productIDが重複する場合は422を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			checkout := mock_checkoutuc.NewMockUsecase(ctrl)
			checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(checkoutuc.PurchaseView{}, domainpurchase.ErrDuplicateProductID)

			v1purchases.BindHandler(e, tf, nil, checkout, idempotency.Deps{})

			dupID := uuidtestkit.NewTestFromSalt(t, "dup_prod").ToPrimitive()
			body := &gen.PostPurchasesJSONRequestBody{Details: []gen.PurchaseDetailInput{
				{ProductId: dupID, Quantity: 1},
				{ProductId: dupID, Quantity: 2},
			}}
			headers := availablePurchaseUser(t, e)
			actual := StartServer(t, e).DoJSON(http.MethodPost, "/v1/purchases", body, headers)
			AssertErrorResponse(t, actual, http.StatusUnprocessableEntity)
		})
	})
}
