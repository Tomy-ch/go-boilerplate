//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package purchase は、購入の作成と状態遷移のユースケースを提供します。単価は価格スケール（ドル decimal）、
// 決済額は決済スケール（整数セント）で扱います（ADR-0041 (two-scale-quantity-model)）。
package purchase

import (
	"context"

	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/internal/usecase/purchase/query"
)

const (
	// aggregateType は、outbox の集約種別です。
	aggregateType = "purchase"
)

// Usecase は、購入の作成・参照・状態遷移のユースケースを定義します。
// 支払い・発送・配達・キャンセルの日時は、要求を受けた時刻ではなく、購入の行をロックした後の時刻です。
type Usecase interface {
	// CreatePurchase は、明細から購入を作成します。在庫の引当・購入の成立・イベント発行は単一 tx で
	// 原子的に成立し、売り越しは 409 で成立させません。
	CreatePurchase(ctx context.Context, params CreatePurchaseParams) (PurchaseView, error)
	// GetPurchases は、購入履歴を注文日時降順（cursor ページネーション）で取得します。
	// 一覧は概要（code / totalAmount / status / orderedAt）のみを返します。
	// 既定の母集団は認証主体の購入のみで、params.IncludeOtherUsers が true のときだけ他ユーザーの購入も
	// 含みます。その指定は管理者のみが通り、管理者でない場合は 403 を返します。
	// params.Window で注文日時の対象期間を、params.StatusCodes でステータスを絞り込めます
	// （いずれもゼロ値は絞り込みなし）。
	GetPurchases(ctx context.Context, authn *auth.Authn, params ListPurchasesParams) (*PurchaseListView, error)
	// CancelPurchase は、本人の購入をキャンセルし、明細分の在庫を復元します。適用していたクーポンは
	// キャンセルの日時に有効期限内なら未使用へ戻し、失効していれば使用済みのまま残します。キャンセル・クーポンの返却・
	// 在庫復元・イベント発行は単一 tx で原子的に成立します。他ユーザーの購入・不存在はいずれも存在秘匿のため
	// NotFound（404）、不正遷移は 409 を返します。
	CancelPurchase(ctx context.Context, params CancelPurchaseParams) (CancelPurchaseView, error)
	// PayPurchase は、本人の購入を支払い済みへ遷移させます。決済 SDK / PSP 連携は行わない擬似決済です。
	// 状態遷移とイベント発行は単一 tx で原子的に成立します。他ユーザーの購入・不存在はいずれも
	// NotFound（404）、二重支払い・不正遷移は 409 を返します（存在秘匿の理由は CancelPurchase を参照）。
	PayPurchase(ctx context.Context, params PayPurchaseParams) (PayPurchaseView, error)
	// ShipPurchase は、購入を発送済みへ遷移させます。実行できるのは管理者のみで、購入の所有者であるかは問いません。
	// 状態遷移とイベント発行は単一 tx で原子的に成立します。管理者でない場合は 403、不存在は 404、
	// 二重発送・不正遷移は 409 を返します。
	ShipPurchase(ctx context.Context, authn *auth.Authn, purchaseCode string) (ShipPurchaseView, error)
	// DeliverPurchase は、購入を配達済みへ遷移させます。管理者専用・所有者不問の扱い、単一 tx の原子性、
	// 403 / 404 の契約は ShipPurchase を参照。二重配達・不正遷移は 409 を返します。
	DeliverPurchase(ctx context.Context, authn *auth.Authn, purchaseCode string) (DeliverPurchaseView, error)
	// GetPurchaseDetail は、本人の購入 1 件を明細（商品名込み）とともに取得します。
	// 他ユーザーの購入・不存在はいずれも NotFound（404）です（存在秘匿の理由は CancelPurchase を参照）。
	GetPurchaseDetail(ctx context.Context, authn *auth.Authn, purchaseCode string) (PurchaseGetDetailView, error)
	// ListShippablePurchases は、発送可能な購入を、まとめて発送してよい組に分けて取得します。
	// 実行できるのは管理者のみで、管理者でない場合は 403 を返します。
	ListShippablePurchases(
		ctx context.Context, authn *auth.Authn, params ListShippablePurchasesParams,
	) (PurchaseShippableListView, error)
}

type usecase struct {
	tracer      observability.LayerTracer
	txm         tx.Manager
	repo        purchase.Repository
	productRepo product.Repository
	couponRepo  coupon.Repository
	userLock    user.LockRepository
	detailQS    query.PurchaseDetailQueryService
	feedQS      query.PurchaseFeedQueryService
	emit        outbox.EmitUsecase
	clock       clock.Clock
	authorizer  authz.Authorizer
}

// Deps は、Usecase が必要とする依存です。
type Deps struct {
	Txm         tx.Manager
	Repo        purchase.Repository
	ProductRepo product.Repository
	CouponRepo  coupon.Repository
	UserLock    user.LockRepository
	DetailQS    query.PurchaseDetailQueryService
	FeedQS      query.PurchaseFeedQueryService
	Emit        outbox.EmitUsecase
	Clock       clock.Clock
	Authorizer  authz.Authorizer
	Tracer      observability.TracerFactory
}

// New は、購入ユースケースを生成します。
func New(deps Deps) Usecase {
	return &usecase{
		tracer:      deps.Tracer.Usecase(),
		txm:         deps.Txm,
		repo:        deps.Repo,
		productRepo: deps.ProductRepo,
		couponRepo:  deps.CouponRepo,
		userLock:    deps.UserLock,
		detailQS:    deps.DetailQS,
		feedQS:      deps.FeedQS,
		emit:        deps.Emit,
		clock:       deps.Clock,
		authorizer:  deps.Authorizer,
	}
}
