package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"testing"
	"time"

	v1purchases "go-boilerplate/internal/controller/handler/v1/purchases"
	"go-boilerplate/internal/controller/handler/v1/purchases/gen"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/observability"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	checkoutuc "go-boilerplate/internal/usecase/checkout"
	mock_checkoutuc "go-boilerplate/internal/usecase/checkout/mock"
	"go-boilerplate/internal/usecase/idempotency"
	purchaseuc "go-boilerplate/internal/usecase/purchase"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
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

// claimOfPurchase は、同じキーと本文の購入を path へ送り、冪等性ストアに渡った claim を返します。
func claimOfPurchase(t *testing.T, userID uuid.UUID, path string) idempotencybndry.ClaimParams {
	t.Helper()

	e := echo.New()
	ctrl := gomock.NewController(t)
	checkout := mock_checkoutuc.NewMockUsecase(ctrl)
	checkout.EXPECT().CreatePurchase(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ checkoutuc.CreatePurchaseParams, runOnce checkoutuc.RunOnce) (checkoutuc.PurchaseView, error) {
			return runOnce(ctx, func(context.Context) (checkoutuc.PurchaseView, error) {
				return checkoutuc.PurchaseView{Purchase: purchaseViewFixture(t)}, nil
			})
		},
	)
	var claim idempotencybndry.ClaimParams
	store := mock_idempotency.NewMockStore(ctrl)
	store.EXPECT().Claim(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params idempotencybndry.ClaimParams) (bool, error) {
			claim = params
			return true, nil
		},
	)
	store.EXPECT().Complete(gomock.Any(), gomock.Any()).Return(nil)
	txm := mock_tx.NewMockManager(ctrl)
	txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	)
	clk := clocktest.NewMockClock(t, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	v1purchases.BindHandler(e, observability.NewNoopTracerFactory(t), nil, checkout, idempotency.Deps{Txm: txm, Store: store, Clock: clk})

	headers := MakeAvailableUserID(t, e, userID)
	headers.Set("Idempotency-Key", "integration-key-claim")
	res := StartServer(t, e).DoJSON(http.MethodPost, path, purchaseRequestBody(t), headers)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	return claim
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

		t.Run("Idempotency-Keyの指紋はdisplayCurrencyの有無で変わり、scopeは利用者ごとに変わる", func(t *testing.T) {
			t.Parallel()

			otherUser := uuidtestkit.NewTestFromSalt(t, "another_purchase_user")
			owner, err := uuid.Parse("b7f64798-7321-242b-e4ff-115f6a0b7810")
			require.NoError(t, err)

			plain := claimOfPurchase(t, owner, "/v1/purchases")
			again := claimOfPurchase(t, owner, "/v1/purchases")
			withCurrency := claimOfPurchase(t, owner, "/v1/purchases?displayCurrency=JPY")
			other := claimOfPurchase(t, otherUser, "/v1/purchases")

			assert.Equal(t, plain.Fingerprint, again.Fingerprint)
			assert.NotEqual(t, plain.Fingerprint, withCurrency.Fingerprint)
			assert.Equal(t, plain.Scope, withCurrency.Scope)
			assert.NotEqual(t, plain.Scope, other.Scope)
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
