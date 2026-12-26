package module

import (
	"testing"

	"github.com/stretchr/testify/assert" // sample-api:line
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/mock/gomock" // sample-api:line

	"go-boilerplate/internal/config"                                                 // sample-api:line
	mock_cart "go-boilerplate/internal/domain/cart/mock"                             // sample-api:line
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"                         // sample-api:line
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"                       // sample-api:line
	mock_category "go-boilerplate/internal/domain/product/category/mock"             // sample-api:line
	mock_product "go-boilerplate/internal/domain/product/mock"                       // sample-api:line
	mock_status "go-boilerplate/internal/domain/product/status/mock"                 // sample-api:line
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"                     // sample-api:line
	mock_user "go-boilerplate/internal/domain/user/mock"                             // sample-api:line
	"go-boilerplate/internal/observability"                                          // sample-api:line
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"                 // sample-api:line
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"                 // sample-api:line
	mock_objectstorage "go-boilerplate/internal/usecase/boundary/objectstorage/mock" // sample-api:line
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"                 // sample-api:line
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"                       // sample-api:line
	couponuc "go-boilerplate/internal/usecase/coupon"                                // sample-api:line
	mock_couponcommand "go-boilerplate/internal/usecase/coupon/command/mock"         // sample-api:line
	"go-boilerplate/internal/usecase/healthcheck"
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry" // sample-api:line
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"           // sample-api:line
	productuc "go-boilerplate/internal/usecase/product"                 // sample-api:line
	mock_command "go-boilerplate/internal/usecase/product/command/mock" // sample-api:line
	mock_query "go-boilerplate/internal/usecase/product/query/mock"     // sample-api:line
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"       // sample-api:line
)

func TestUsecaseModule_GraphIsValid(t *testing.T) {
	t.Parallel()

	// 各ユースケースの振る舞いは usecase 層のテストに任せ、
	// ここではコンストラクタがリポジトリ等の依存と正しく結線されることを確認する。
	opts := append(commonDeps(), InfrastructureModule(), UsecaseModule())
	validateGraph(t, opts...)
}

func TestUsecaseModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全プロファイル共通のヘルスチェック / 冪等 / outbox ユースケースを提供する", func(t *testing.T) {
			t.Parallel()

			var (
				health healthcheck.Usecase
				gc     idempotency.GCUsecase
				emit   outbox.EmitUsecase
				replay outbox.ReplayUsecase
			)

			validateGraph(t, append(commonDeps(), InfrastructureModule(), UsecaseModule(),
				fx.Populate(&health, &gc, &emit, &replay))...)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配線では outbox の emit ユースケースが解決できずグラフ検証に失敗する", func(t *testing.T) {
			t.Parallel()

			var emit outbox.EmitUsecase

			opts := append(commonDeps(), InfrastructureModule(), fx.Populate(&emit), fx.NopLogger)
			require.Error(t, fx.ValidateApp(opts...))
		})
	})
}

// sample-api:begin
func Test_provideProductUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アップロード上限を設定から解決したユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			txm := mock_tx.NewMockManager(ctrl)
			repo := mock_product.NewMockRepository(ctrl)
			categoryRepo := mock_category.NewMockRepository(ctrl)
			statusRepo := mock_status.NewMockRepository(ctrl)
			storage := mock_objectstorage.NewMockStorage(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			cfg := config.NewObjectStorageConfig(config.MockConfigForTest(t))
			tf := observability.NewNoopTracerFactory(t)
			clk := mock_clock.NewMockClock(ctrl)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			discontinueCmd := mock_command.NewMockCommandService(ctrl)
			impactQuery := mock_query.NewMockDiscontinueImpactQueryService(ctrl)

			got := provideProductUsecase(txm, repo, categoryRepo, statusRepo, storage, authorizer, clk, cfg,
				purchaseRepo, discontinueCmd, impactQuery, tf)

			assert.Equal(t, productuc.New(txm, repo, categoryRepo, statusRepo, storage, authorizer, clk,
				cfg.MaxUploadBytes(), purchaseRepo, discontinueCmd, impactQuery, tf), got)
		})
	})
}

func Test_provideCouponUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約した依存をすべて渡してクーポンのユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := couponuc.Deps{
				CouponRepo:   mock_coupon.NewMockRepository(ctrl),
				CartRepo:     mock_cart.NewMockRepository(ctrl),
				ProductRepo:  mock_product.NewMockRepository(ctrl),
				CategoryRepo: mock_category.NewMockRepository(ctrl),
				UserRepo:     mock_user.NewMockRepository(ctrl),
				Clock:        mock_clock.NewMockClock(ctrl),
				Txm:          mock_tx.NewMockManager(ctrl),
				Authorizer:   mock_authz.NewMockAuthorizer(ctrl),
				BulkIssueCmd: mock_couponcommand.NewMockCommandService(ctrl),
				Tracer:       observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := provideCouponUsecase(couponUsecaseIn{
				CouponRepo:   deps.CouponRepo,
				CartRepo:     deps.CartRepo,
				ProductRepo:  deps.ProductRepo,
				CategoryRepo: deps.CategoryRepo,
				UserRepo:     deps.UserRepo,
				Clock:        deps.Clock,
				Txm:          deps.Txm,
				Authorizer:   deps.Authorizer,
				BulkIssueCmd: deps.BulkIssueCmd,
				Tracer:       deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, couponuc.New(deps), got)
		})
	})
}

func Test_provideInquiryUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約した依存をすべて渡して問い合わせのユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := inquiryuc.Deps{
				Txm:        mock_tx.NewMockManager(ctrl),
				Clock:      mock_clock.NewMockClock(ctrl),
				Repo:       mock_inquiry.NewMockRepository(ctrl),
				Sequences:  mock_rt.NewMockSequenceAllocator(ctrl),
				Emit:       mock_outbox.NewMockEmitUsecase(ctrl),
				Tickets:    mock_realtime.NewMockTicketIssuer(ctrl),
				Authorizer: mock_authz.NewMockAuthorizer(ctrl),
				Tracer:     observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := provideInquiryUsecase(inquiryUsecaseIn{
				Txm:        deps.Txm,
				Clock:      deps.Clock,
				Repo:       deps.Repo,
				Sequences:  deps.Sequences,
				Emit:       deps.Emit,
				Tickets:    deps.Tickets,
				Authorizer: deps.Authorizer,
				Tracer:     deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, inquiryuc.New(deps), got)
		})
	})
}

// sample-api:end
