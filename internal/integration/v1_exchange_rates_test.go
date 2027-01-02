package integration

import (
	"net/http"
	"testing"

	"go-boilerplate/internal/apperror"
	exchangeratehandler "go-boilerplate/internal/controller/handler/v1/exchangerate"
	"go-boilerplate/internal/controller/handler/v1/exchangerate/gen"
	"go-boilerplate/internal/observability"
	exchangerateuc "go-boilerplate/internal/usecase/exchangerate"
	mock_exchangerate "go-boilerplate/internal/usecase/exchangerate/mock"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"

	"github.com/labstack/echo/v5"
	"go.uber.org/mock/gomock"
)

func TestV1ExchangeRatesIntegration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GET /v1/exchange-rates が ExchangeRateResponse を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockUC := mock_exchangerate.NewMockUsecase(ctrl)
			mockUC.EXPECT().
				Convert(gomock.Any(), exchangerateuc.ConvertInput{Base: "USD", Quote: "JPY", Amount: decimaltestkit.MustParse(t, "100")}).
				Return(&exchangerateuc.ConvertResult{Converted: decimal.FromInt(15050)}, nil)

			useOpenAPIValidation(t, e)
			exchangeratehandler.BindHandler(e, tf, mockUC)

			actual := StartServer(t, e).DoJSON(
				http.MethodGet, "/v1/exchange-rates?base=USD&quote=JPY&original=100", nil, nil,
			)
			AssertJSONResponseType[gen.ExchangeRateResponse](t, actual)
		})

		t.Run("displayCurrency=JPY 指定でも 200 で ExchangeRateResponse を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockUC := mock_exchangerate.NewMockUsecase(ctrl)
			mockUC.EXPECT().
				Convert(gomock.Any(), gomock.Any()).
				Return(&exchangerateuc.ConvertResult{
					Converted: decimal.FromInt(15050),
					Reference: &exchangerateuc.ReferenceAmount{
						Currency: "JPY", Amount: 15050, Rate: decimaltestkit.MustParse(t, "150.5"), RateDate: "2026-07-21",
					},
				}, nil)

			exchangeratehandler.BindHandler(e, tf, mockUC)

			actual := StartServer(t, e).DoJSON(
				http.MethodGet,
				"/v1/exchange-rates?base=USD&quote=JPY&original=100&displayCurrency=JPY", nil, nil,
			)
			AssertJSONResponseType[gen.ExchangeRateResponse](t, actual)
		})

		t.Run("degrade: 参考換算のレート取得失敗でも本体は 200 で継続する", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockUC := mock_exchangerate.NewMockUsecase(ctrl)
			mockUC.EXPECT().
				Convert(gomock.Any(), gomock.Any()).
				Return(&exchangerateuc.ConvertResult{Converted: decimal.FromInt(15050), Reference: nil}, nil)

			exchangeratehandler.BindHandler(e, tf, mockUC)

			actual := StartServer(t, e).DoJSON(
				http.MethodGet,
				"/v1/exchange-rates?base=USD&quote=JPY&original=100&displayCurrency=JPY", nil, nil,
			)
			AssertJSONResponseType[gen.ExchangeRateResponse](t, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base が 4 文字なら、Usecase を呼ばずに 400 を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			useOpenAPIValidation(t, e)
			exchangeratehandler.BindHandler(e, observability.NewNoopTracerFactory(t),
				mock_exchangerate.NewMockUsecase(gomock.NewController(t)))

			actual := StartServer(t, e).DoJSON(
				http.MethodGet, "/v1/exchange-rates?base=USDX&quote=JPY&original=100", nil, nil,
			)
			AssertErrorResponse(t, actual, http.StatusBadRequest)
		})

		t.Run("quote が 4 文字なら、Usecase を呼ばずに 400 を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			useOpenAPIValidation(t, e)
			exchangeratehandler.BindHandler(e, observability.NewNoopTracerFactory(t),
				mock_exchangerate.NewMockUsecase(gomock.NewController(t)))

			actual := StartServer(t, e).DoJSON(
				http.MethodGet, "/v1/exchange-rates?base=USD&quote=JPYX&original=100", nil, nil,
			)
			AssertErrorResponse(t, actual, http.StatusBadRequest)
		})

		t.Run("GET /v1/exchange-rates が ErrUnavailable で 503 を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockUC := mock_exchangerate.NewMockUsecase(ctrl)
			mockUC.EXPECT().
				Convert(gomock.Any(), gomock.Any()).
				Return(nil, apperror.ErrUnavailable)

			exchangeratehandler.BindHandler(e, tf, mockUC)

			actual := StartServer(t, e).DoJSON(
				http.MethodGet, "/v1/exchange-rates?base=USD&quote=JPY&original=100", nil, nil,
			)
			AssertErrorResponse(t, actual, http.StatusServiceUnavailable)
		})
	})
}
