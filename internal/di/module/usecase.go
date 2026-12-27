package module

import (
	"go-boilerplate/internal/config"                                 // sample-api:line
	domaincampaign "go-boilerplate/internal/domain/campaign"         // sample-api:line
	domaincart "go-boilerplate/internal/domain/cart"                 // sample-api:line
	domaincoupon "go-boilerplate/internal/domain/coupon"             // sample-api:line
	domaininquiry "go-boilerplate/internal/domain/inquiry"           // sample-api:line
	domainprefecture "go-boilerplate/internal/domain/prefecture"     // sample-api:line
	domainproduct "go-boilerplate/internal/domain/product"           // sample-api:line
	domaincategory "go-boilerplate/internal/domain/product/category" // sample-api:line
	domainstatus "go-boilerplate/internal/domain/product/status"     // sample-api:line
	domainpurchase "go-boilerplate/internal/domain/purchase"         // sample-api:line
	domainuser "go-boilerplate/internal/domain/user"                 // sample-api:line
	"go-boilerplate/internal/observability"                          // sample-api:line
	otelmetrics "go-boilerplate/internal/observability/metrics"
	addressuc "go-boilerplate/internal/usecase/address"                      // sample-api:line
	authbd "go-boilerplate/internal/usecase/boundary/auth"                   // sample-api:line
	authzbd "go-boilerplate/internal/usecase/boundary/authz"                 // sample-api:line
	clockbd "go-boilerplate/internal/usecase/boundary/clock"                 // sample-api:line
	objectstoragebd "go-boilerplate/internal/usecase/boundary/objectstorage" // sample-api:line
	rtbd "go-boilerplate/internal/usecase/boundary/realtime"                 // sample-api:line
	txbd "go-boilerplate/internal/usecase/boundary/tx"                       // sample-api:line
	campaignuc "go-boilerplate/internal/usecase/campaign"                    // sample-api:line
	cartuc "go-boilerplate/internal/usecase/cart"                            // sample-api:line
	checkoutuc "go-boilerplate/internal/usecase/checkout"                    // sample-api:line
	couponuc "go-boilerplate/internal/usecase/coupon"                        // sample-api:line
	couponcommand "go-boilerplate/internal/usecase/coupon/command"           // sample-api:line
	dashboarduc "go-boilerplate/internal/usecase/dashboard"                  // sample-api:line
	exchangerateuc "go-boilerplate/internal/usecase/exchangerate"            // sample-api:line
	"go-boilerplate/internal/usecase/healthcheck"
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry" // sample-api:line
	"go-boilerplate/internal/usecase/outbox"
	prefectureuc "go-boilerplate/internal/usecase/prefecture"              // sample-api:line
	productuc "go-boilerplate/internal/usecase/product"                    // sample-api:line
	categoryuc "go-boilerplate/internal/usecase/product/category"          // sample-api:line
	productcommand "go-boilerplate/internal/usecase/product/command"       // sample-api:line
	productquery "go-boilerplate/internal/usecase/product/query"           // sample-api:line
	rankinguc "go-boilerplate/internal/usecase/product/ranking"            // sample-api:line
	statusuc "go-boilerplate/internal/usecase/product/status"              // sample-api:line
	purchaseuc "go-boilerplate/internal/usecase/purchase"                  // sample-api:line
	purchasequery "go-boilerplate/internal/usecase/purchase/query"         // sample-api:line
	purchasestatusuc "go-boilerplate/internal/usecase/purchase/status"     // sample-api:line
	purchasesummaryuc "go-boilerplate/internal/usecase/purchase/summary"   // sample-api:line
	ucrealtime "go-boilerplate/internal/usecase/realtime"                  // sample-api:line
	"go-boilerplate/internal/usecase/user"                                 // sample-api:line
	userregistrationuc "go-boilerplate/internal/usecase/user/registration" // sample-api:line
	userroleuc "go-boilerplate/internal/usecase/user/role"                 // sample-api:line
	"go-boilerplate/internal/usecase/user/search"                          // sample-api:line
	withdrawaluc "go-boilerplate/internal/usecase/withdrawal"              // sample-api:line

	"go.uber.org/fx"
)

// readinessProbeGroup は、/ready が状態を並べる依存の検査（[healthcheck.Probe]）の value group です。
// 空でも構いません。入れてよい依存の条件は [healthcheck.Probe] が定めます。
const readinessProbeGroup = "readiness.probes"

// sample-api:begin
type productUsecaseIn struct {
	fx.In

	Txm                    txbd.Manager
	Repo                   domainproduct.Repository
	CategoryRepo           domaincategory.Repository
	StatusRepo             domainstatus.Repository
	Storage                objectstoragebd.Storage
	Authorizer             authzbd.Authorizer
	Clock                  clockbd.Clock
	ObjectStorage          *config.ObjectStorageConfig
	PurchaseRepo           domainpurchase.Repository
	DiscontinueCmd         productcommand.CommandService
	DiscontinueImpactQuery productquery.DiscontinueImpactQueryService
	Tracer                 observability.TracerFactory
}

type purchaseUsecaseIn struct {
	fx.In

	Txm         txbd.Manager
	Repo        domainpurchase.Repository
	ProductRepo domainproduct.Repository
	CouponRepo  domaincoupon.Repository
	UserLock    domainuser.LockRepository
	DetailQS    purchasequery.PurchaseDetailQueryService
	FeedQS      purchasequery.PurchaseFeedQueryService
	Emit        outbox.EmitUsecase
	Clock       clockbd.Clock
	Authorizer  authzbd.Authorizer
	Tracer      observability.TracerFactory
}

type userUsecaseIn struct {
	fx.In

	Txm            txbd.Manager
	Clock          clockbd.Clock
	Authorizer     authzbd.Authorizer
	UserRepo       domainuser.Repository
	UserLock       domainuser.LockRepository
	PrefectureRepo domainprefecture.Repository
	PurchaseRepo   domainpurchase.Repository
	CouponRepo     domaincoupon.Repository
	Identities     authbd.IdentityRegistrar
	Emit           outbox.EmitUsecase
	Tracer         observability.TracerFactory
}

type campaignUsecaseIn struct {
	fx.In

	CampaignRepo domaincampaign.Repository
	CouponRepo   domaincoupon.Repository
	ProductRepo  domainproduct.Repository
	CategoryRepo domaincategory.Repository
	Clock        clockbd.Clock
	Txm          txbd.Manager
	Authorizer   authzbd.Authorizer
	Tracer       observability.TracerFactory
}

type couponUsecaseIn struct {
	fx.In

	CouponRepo   domaincoupon.Repository
	CartRepo     domaincart.Repository
	ProductRepo  domainproduct.Repository
	CategoryRepo domaincategory.Repository
	UserRepo     domainuser.Repository
	Clock        clockbd.Clock
	Txm          txbd.Manager
	Authorizer   authzbd.Authorizer
	BulkIssueCmd couponcommand.CommandService
	Tracer       observability.TracerFactory
}

type inquiryUsecaseIn struct {
	fx.In

	Txm        txbd.Manager
	Clock      clockbd.Clock
	Repo       domaininquiry.Repository
	UserRepo   domainuser.Repository
	Sequences  rtbd.SequenceAllocator
	Emit       outbox.EmitUsecase
	Tickets    ucrealtime.TicketIssuer
	Authorizer authzbd.Authorizer
	Tracer     observability.TracerFactory
}

// sample-api:end

// UsecaseModule は、ユースケース層の依存関係を提供するfx.Moduleです。
func UsecaseModule() fx.Option {
	return fx.Module("usecase",
		fx.Provide(
			fx.Annotate(
				healthcheck.New,
				fx.ParamTags(``, ``, ``, `group:"`+readinessProbeGroup+`"`),
			),
			fx.Annotate(
				otelmetrics.NewIdempotencyMetrics,
				fx.As(new(idempotency.Metrics)),
				fx.As(new(idempotency.GCMetrics)),
			),
			idempotency.NewDeps,
			idempotency.NewGC,
			outbox.NewEmit,
			outbox.NewGC,
			outbox.NewReplay,
			// sample-api:begin
			provideUserUsecase,
			user.NewPurge,
			user.NewArchive,
			userregistrationuc.New,
			userroleuc.New,
			search.New,
			exchangerateuc.New,
			addressuc.New,
			prefectureuc.New,
			statusuc.New,
			categoryuc.New,
			rankinguc.New,
			provideProductUsecase,
			productuc.NewImageGC,
			providePurchaseUsecase,
			purchasestatusuc.New,
			provideCampaignUsecase, // sample-api:line
			provideCouponUsecase,   // sample-api:line
			cartuc.New,
			provideInquiryUsecase, // sample-api:line
			inquiryuc.NewRevocation,
			withdrawaluc.New,
			checkoutuc.New,
			purchasesummaryuc.New,
			dashboarduc.New,
			// sample-api:end
		),
	)
}

// sample-api:begin
func provideProductUsecase(in productUsecaseIn) productuc.Usecase {
	return productuc.New(productuc.Deps{
		Txm:                    in.Txm,
		Repo:                   in.Repo,
		CategoryRepo:           in.CategoryRepo,
		StatusRepo:             in.StatusRepo,
		Storage:                in.Storage,
		Authorizer:             in.Authorizer,
		Clock:                  in.Clock,
		MaxUploadBytes:         in.ObjectStorage.MaxUploadBytes(),
		PurchaseRepo:           in.PurchaseRepo,
		DiscontinueCmd:         in.DiscontinueCmd,
		DiscontinueImpactQuery: in.DiscontinueImpactQuery,
		Tracer:                 in.Tracer,
	})
}

func providePurchaseUsecase(in purchaseUsecaseIn) purchaseuc.Usecase {
	return purchaseuc.New(purchaseuc.Deps{
		Txm:         in.Txm,
		Repo:        in.Repo,
		ProductRepo: in.ProductRepo,
		CouponRepo:  in.CouponRepo,
		UserLock:    in.UserLock,
		DetailQS:    in.DetailQS,
		FeedQS:      in.FeedQS,
		Emit:        in.Emit,
		Clock:       in.Clock,
		Authorizer:  in.Authorizer,
		Tracer:      in.Tracer,
	})
}

func provideUserUsecase(in userUsecaseIn) user.Usecase {
	return user.New(user.Deps{
		Txm:            in.Txm,
		Clock:          in.Clock,
		Authorizer:     in.Authorizer,
		UserRepo:       in.UserRepo,
		UserLock:       in.UserLock,
		PrefectureRepo: in.PrefectureRepo,
		PurchaseRepo:   in.PurchaseRepo,
		CouponRepo:     in.CouponRepo,
		Identities:     in.Identities,
		Emit:           in.Emit,
		Tracer:         in.Tracer,
	})
}

func provideCampaignUsecase(in campaignUsecaseIn) campaignuc.Usecase {
	return campaignuc.New(campaignuc.Deps{
		CampaignRepo: in.CampaignRepo,
		CouponRepo:   in.CouponRepo,
		ProductRepo:  in.ProductRepo,
		CategoryRepo: in.CategoryRepo,
		Clock:        in.Clock,
		Txm:          in.Txm,
		Authorizer:   in.Authorizer,
		Tracer:       in.Tracer,
	})
}

func provideCouponUsecase(in couponUsecaseIn) couponuc.Usecase {
	return couponuc.New(couponuc.Deps{
		CouponRepo:   in.CouponRepo,
		CartRepo:     in.CartRepo,
		ProductRepo:  in.ProductRepo,
		CategoryRepo: in.CategoryRepo,
		UserRepo:     in.UserRepo,
		Clock:        in.Clock,
		Txm:          in.Txm,
		Authorizer:   in.Authorizer,
		BulkIssueCmd: in.BulkIssueCmd,
		Tracer:       in.Tracer,
	})
}

func provideInquiryUsecase(in inquiryUsecaseIn) inquiryuc.Usecase {
	return inquiryuc.New(inquiryuc.Deps{
		Txm:        in.Txm,
		Clock:      in.Clock,
		Repo:       in.Repo,
		UserRepo:   in.UserRepo,
		Sequences:  in.Sequences,
		Emit:       in.Emit,
		Tickets:    in.Tickets,
		Authorizer: in.Authorizer,
		Tracer:     in.Tracer,
	})
}

// sample-api:end
