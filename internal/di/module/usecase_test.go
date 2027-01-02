package module

import (
	"testing"

	"github.com/stretchr/testify/assert" // sample-api:line
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/mock/gomock" // sample-api:line

	"go-boilerplate/internal/config"                                                 // sample-api:line
	mock_campaign "go-boilerplate/internal/domain/campaign/mock"                     // sample-api:line
	mock_cart "go-boilerplate/internal/domain/cart/mock"                             // sample-api:line
	mock_coupon "go-boilerplate/internal/domain/coupon/mock"                         // sample-api:line
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"                       // sample-api:line
	mock_prefecture "go-boilerplate/internal/domain/prefecture/mock"                 // sample-api:line
	mock_category "go-boilerplate/internal/domain/product/category/mock"             // sample-api:line
	mock_product "go-boilerplate/internal/domain/product/mock"                       // sample-api:line
	mock_status "go-boilerplate/internal/domain/product/status/mock"                 // sample-api:line
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"                     // sample-api:line
	mock_user "go-boilerplate/internal/domain/user/mock"                             // sample-api:line
	"go-boilerplate/internal/observability"                                          // sample-api:line
	mock_auth "go-boilerplate/internal/usecase/boundary/auth/mock"                   // sample-api:line
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"                 // sample-api:line
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"                 // sample-api:line
	mock_objectstorage "go-boilerplate/internal/usecase/boundary/objectstorage/mock" // sample-api:line
	mock_rt "go-boilerplate/internal/usecase/boundary/realtime/mock"                 // sample-api:line
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"                       // sample-api:line
	campaignuc "go-boilerplate/internal/usecase/campaign"                            // sample-api:line
	couponuc "go-boilerplate/internal/usecase/coupon"                                // sample-api:line
	mock_couponcommand "go-boilerplate/internal/usecase/coupon/command/mock"         // sample-api:line
	"go-boilerplate/internal/usecase/healthcheck"
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry" // sample-api:line
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"                // sample-api:line
	productuc "go-boilerplate/internal/usecase/product"                      // sample-api:line
	mock_command "go-boilerplate/internal/usecase/product/command/mock"      // sample-api:line
	mock_query "go-boilerplate/internal/usecase/product/query/mock"          // sample-api:line
	purchaseuc "go-boilerplate/internal/usecase/purchase"                    // sample-api:line
	mock_purchasequery "go-boilerplate/internal/usecase/purchase/query/mock" // sample-api:line
	mock_realtime "go-boilerplate/internal/usecase/realtime/mock"            // sample-api:line
	"go-boilerplate/internal/usecase/user"                                   // sample-api:line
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

		t.Run("集約した依存と設定のアップロード上限を渡して商品のユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			cfg := config.NewObjectStorageConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.ObjectStorage.MaxUploadBytes = 12345 }))
			deps := productuc.Deps{
				Txm:                    mock_tx.NewMockManager(ctrl),
				Repo:                   mock_product.NewMockRepository(ctrl),
				CategoryRepo:           mock_category.NewMockRepository(ctrl),
				StatusRepo:             mock_status.NewMockRepository(ctrl),
				Storage:                mock_objectstorage.NewMockStorage(ctrl),
				Authorizer:             mock_authz.NewMockAuthorizer(ctrl),
				Clock:                  mock_clock.NewMockClock(ctrl),
				MaxUploadBytes:         12345,
				PurchaseRepo:           mock_purchase.NewMockRepository(ctrl),
				DiscontinueCmd:         mock_command.NewMockCommandService(ctrl),
				DiscontinueImpactQuery: mock_query.NewMockDiscontinueImpactQueryService(ctrl),
				Tracer:                 observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := provideProductUsecase(productUsecaseIn{
				Txm:                    deps.Txm,
				Repo:                   deps.Repo,
				CategoryRepo:           deps.CategoryRepo,
				StatusRepo:             deps.StatusRepo,
				Storage:                deps.Storage,
				Authorizer:             deps.Authorizer,
				Clock:                  deps.Clock,
				ObjectStorage:          cfg,
				PurchaseRepo:           deps.PurchaseRepo,
				DiscontinueCmd:         deps.DiscontinueCmd,
				DiscontinueImpactQuery: deps.DiscontinueImpactQuery,
				Tracer:                 deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, productuc.New(deps), got)
		})
	})
}

func Test_providePurchaseUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約した依存をすべて渡して購入のユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := purchaseuc.Deps{
				Txm:         mock_tx.NewMockManager(ctrl),
				Repo:        mock_purchase.NewMockRepository(ctrl),
				ProductRepo: mock_product.NewMockRepository(ctrl),
				CouponRepo:  mock_coupon.NewMockRepository(ctrl),
				UserLock:    mock_user.NewMockLockRepository(ctrl),
				DetailQS:    mock_purchasequery.NewMockPurchaseDetailQueryService(ctrl),
				FeedQS:      mock_purchasequery.NewMockPurchaseFeedQueryService(ctrl),
				Emit:        mock_outbox.NewMockEmitUsecase(ctrl),
				Clock:       mock_clock.NewMockClock(ctrl),
				Authorizer:  mock_authz.NewMockAuthorizer(ctrl),
				Tracer:      observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := providePurchaseUsecase(purchaseUsecaseIn{
				Txm:         deps.Txm,
				Repo:        deps.Repo,
				ProductRepo: deps.ProductRepo,
				CouponRepo:  deps.CouponRepo,
				UserLock:    deps.UserLock,
				DetailQS:    deps.DetailQS,
				FeedQS:      deps.FeedQS,
				Emit:        deps.Emit,
				Clock:       deps.Clock,
				Authorizer:  deps.Authorizer,
				Tracer:      deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, purchaseuc.New(deps), got)
		})
	})
}

func Test_provideUserUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約した依存をすべて渡してユーザーのユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := user.Deps{
				Txm:            mock_tx.NewMockManager(ctrl),
				Clock:          mock_clock.NewMockClock(ctrl),
				Authorizer:     mock_authz.NewMockAuthorizer(ctrl),
				UserRepo:       mock_user.NewMockRepository(ctrl),
				UserLock:       mock_user.NewMockLockRepository(ctrl),
				PrefectureRepo: mock_prefecture.NewMockRepository(ctrl),
				PurchaseRepo:   mock_purchase.NewMockRepository(ctrl),
				CouponRepo:     mock_coupon.NewMockRepository(ctrl),
				Identities:     mock_auth.NewMockIdentityRegistrar(ctrl),
				Emit:           mock_outbox.NewMockEmitUsecase(ctrl),
				Tracer:         observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := provideUserUsecase(userUsecaseIn{
				Txm:            deps.Txm,
				Clock:          deps.Clock,
				Authorizer:     deps.Authorizer,
				UserRepo:       deps.UserRepo,
				UserLock:       deps.UserLock,
				PrefectureRepo: deps.PrefectureRepo,
				PurchaseRepo:   deps.PurchaseRepo,
				CouponRepo:     deps.CouponRepo,
				Identities:     deps.Identities,
				Emit:           deps.Emit,
				Tracer:         deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, user.New(deps), got)
		})
	})
}

func Test_provideCampaignUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約した依存をすべて渡してキャンペーンのユースケースを構築する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			deps := campaignuc.Deps{
				CampaignRepo: mock_campaign.NewMockRepository(ctrl),
				CouponRepo:   mock_coupon.NewMockRepository(ctrl),
				ProductRepo:  mock_product.NewMockRepository(ctrl),
				CategoryRepo: mock_category.NewMockRepository(ctrl),
				Clock:        mock_clock.NewMockClock(ctrl),
				Txm:          mock_tx.NewMockManager(ctrl),
				Authorizer:   mock_authz.NewMockAuthorizer(ctrl),
				Tracer:       observability.NewNoopTracerFactory(t),
			}
			requireNoZeroField(t, deps)

			got := provideCampaignUsecase(campaignUsecaseIn{
				CampaignRepo: deps.CampaignRepo,
				CouponRepo:   deps.CouponRepo,
				ProductRepo:  deps.ProductRepo,
				CategoryRepo: deps.CategoryRepo,
				Clock:        deps.Clock,
				Txm:          deps.Txm,
				Authorizer:   deps.Authorizer,
				Tracer:       deps.Tracer,
			})

			requireNoZeroField(t, got)
			assert.Equal(t, campaignuc.New(deps), got)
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
				UserRepo:   mock_user.NewMockRepository(ctrl),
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
				UserRepo:   deps.UserRepo,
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
