package module

import (
	"go-boilerplate/internal/config"                                 // sample-api:line
	domaincart "go-boilerplate/internal/domain/cart"                 // sample-api:line
	domaincoupon "go-boilerplate/internal/domain/coupon"             // sample-api:line
	domaininquiry "go-boilerplate/internal/domain/inquiry"           // sample-api:line
	domainproduct "go-boilerplate/internal/domain/product"           // sample-api:line
	domaincategory "go-boilerplate/internal/domain/product/category" // sample-api:line
	domainstatus "go-boilerplate/internal/domain/product/status"     // sample-api:line
	domainpurchase "go-boilerplate/internal/domain/purchase"         // sample-api:line
	domainuser "go-boilerplate/internal/domain/user"                 // sample-api:line
	"go-boilerplate/internal/observability"
	addressuc "go-boilerplate/internal/usecase/address"                      // sample-api:line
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
	purchasestatusuc "go-boilerplate/internal/usecase/purchase/status"     // sample-api:line
	purchasesummaryuc "go-boilerplate/internal/usecase/purchase/summary"   // sample-api:line
	ucrealtime "go-boilerplate/internal/usecase/realtime"                  // sample-api:line
	"go-boilerplate/internal/usecase/user"                                 // sample-api:line
	userregistrationuc "go-boilerplate/internal/usecase/user/registration" // sample-api:line
	userroleuc "go-boilerplate/internal/usecase/user/role"                 // sample-api:line
	"go-boilerplate/internal/usecase/user/search"                          // sample-api:line

	"go.uber.org/fx"
)

// readinessProbeGroup は、/ready が状態を並べる依存の検査（[healthcheck.Probe]）の value group です。
// 空でも構いません。入れてよい依存の条件は [healthcheck.Probe] が定めます。
const readinessProbeGroup = "readiness.probes"

// sample-api:begin
// couponUsecaseIn は、クーポンのユースケースの依存を DI から集約します。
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

// inquiryUsecaseIn は、問い合わせのユースケースの依存を DI から集約します。
type inquiryUsecaseIn struct {
	fx.In

	Txm        txbd.Manager
	Clock      clockbd.Clock
	Repo       domaininquiry.Repository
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
				observability.NewIdempotencyMetrics,
				fx.As(new(idempotency.Metrics)),
				fx.As(new(idempotency.GCMetrics)),
			),
			idempotency.NewDeps,
			idempotency.NewGC,
			outbox.NewEmit,
			outbox.NewGC,
			outbox.NewReplay,
			// sample-api:begin
			user.New,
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
			purchaseuc.New,
			purchasestatusuc.New,
			campaignuc.New,       // sample-api:line
			provideCouponUsecase, // sample-api:line
			cartuc.New,
			provideInquiryUsecase, // sample-api:line
			checkoutuc.New,
			purchasesummaryuc.New,
			dashboarduc.New,
			// sample-api:end
		),
	)
}

// sample-api:begin
// provideProductUsecase は、商品ユースケースを tx / マスタ Repository / object storage / authz /
// アップロード上限（config 由来）/ 購入 Repository / 廃番の CommandService・QueryService とともに
// 構築します。
func provideProductUsecase(
	txm txbd.Manager,
	repo domainproduct.Repository,
	categoryRepo domaincategory.Repository,
	statusRepo domainstatus.Repository,
	storage objectstoragebd.Storage,
	authorizer authzbd.Authorizer,
	clk clockbd.Clock,
	cfg *config.ObjectStorageConfig,
	purchaseRepo domainpurchase.Repository,
	discontinueCmd productcommand.CommandService,
	discontinueImpactQuery productquery.DiscontinueImpactQueryService,
	tf observability.TracerFactory,
) productuc.Usecase {
	return productuc.New(
		txm, repo, categoryRepo, statusRepo, storage, authorizer, clk, cfg.MaxUploadBytes(),
		purchaseRepo, discontinueCmd, discontinueImpactQuery, tf,
	)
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
		Sequences:  in.Sequences,
		Emit:       in.Emit,
		Tickets:    in.Tickets,
		Authorizer: in.Authorizer,
		Tracer:     in.Tracer,
	})
}

// sample-api:end
