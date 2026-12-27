//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package checkout は、購入の作成と表示通貨での参考換算額を組み合わせる合成ユースケースを提供します。
//
// 購入と為替はどちらも独立した業務ユースケースであり、一方が他方を直接呼ぶと連鎖ができて
// 業務操作の境界が追跡できなくなります（internal/usecase/README.md の Forbidden dependencies 節）。
// そのため両者を繋ぐ位置に本パッケージを置き、購入側は表示通貨を知らないままに保ちます。
package checkout

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	exchangeratebndry "go-boilerplate/internal/usecase/boundary/exchangerate"
	"go-boilerplate/internal/usecase/exchangerate"
	"go-boilerplate/internal/usecase/idempotency"
	purchaseuc "go-boilerplate/internal/usecase/purchase"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

const (
	// baseCurrency は、購入金額の基軸通貨です。金額は本通貨のセント整数で保持します。
	baseCurrency = "USD"
	// centsPerBaseUnit は、基軸通貨 1 単位あたりのセント数です。参考換算の入力金額へ換算します。
	centsPerBaseUnit = 100
	// minorUnitDigits は、基軸通貨の最小単位の小数桁数です（セント = 小数 2 桁）。
	minorUnitDigits = 2
)

// ReferenceAmountView は、参考換算額の出力 DTO です（非永続）。
type ReferenceAmountView struct {
	Currency string
	Amount   int64
	Rate     decimal.Decimal
	RateDate string
}

// PurchaseView は、作成した購入と、要求された表示通貨での参考換算額を組み合わせた出力 DTO です。
// ReferenceAmount は、表示通貨が指定されなかった場合と、為替の取得に失敗した場合に nil になります。
type PurchaseView struct {
	Purchase        purchaseuc.PurchaseView
	ReferenceAmount *ReferenceAmountView
}

// CreatePurchaseParams は、購入作成の入力パラメータです。
type CreatePurchaseParams struct {
	// UserID は、購入者（認証済みの内部ユーザー ID）です。
	UserID uuid.UUID
	// Details は、購入明細の配列です。
	Details []purchaseuc.DetailParam
	// DisplayCurrency は、参考換算額の表示通貨です。nil の場合は参考換算額を返しません。
	DisplayCurrency *string
	// CouponID は、適用するクーポンの ID です。nil の場合は値引きを行いません。
	CouponID *uuid.UUID
}

// RunOnce は、fn を冪等性の保護の下で実行し、fn の結果か、保存済みの結果を返します。
type RunOnce func(ctx context.Context, fn func(ctx context.Context) (PurchaseView, error)) (PurchaseView, error)

// Usecase は、購入と参考換算を組み合わせるユースケースを定義します。
type Usecase interface {
	// CreatePurchase は、runOnce の中で購入を作成し、表示通貨が指定されていれば参考換算額を添えて返します。
	// 為替レートは runOnce の前に取得し、完了済みの Idempotency-Key なら取得せずに保存済みの結果を返します。
	// 要求の打ち切りと期限切れを除き、レートを取得できなくても購入は成立し、参考換算額は nil になります。
	CreatePurchase(ctx context.Context, params CreatePurchaseParams, runOnce RunOnce) (PurchaseView, error)
}

type usecase struct {
	tracer   observability.LayerTracer
	purchase purchaseuc.Usecase
	gateway  exchangeratebndry.Gateway
	idem     idempotency.Deps
}

// New は、合成ユースケースを生成します。
func New(
	purchase purchaseuc.Usecase,
	gateway exchangeratebndry.Gateway,
	idem idempotency.Deps,
	tf observability.TracerFactory,
) Usecase {
	return &usecase{
		tracer:   tf.Usecase(),
		purchase: purchase,
		gateway:  gateway,
		idem:     idem,
	}
}

// CreatePurchase は、[Usecase.CreatePurchase] の実装です。
func (u *usecase) CreatePurchase(
	ctx context.Context, params CreatePurchaseParams, runOnce RunOnce,
) (PurchaseView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	var rate *exchangeratebndry.Rate
	if params.DisplayCurrency != nil {
		view, replayed, err := idempotency.Replay[PurchaseView](ctx, u.idem)
		if err != nil || replayed {
			return view, err
		}

		rate, err = u.gateway.GetRate(ctx, baseCurrency, *params.DisplayCurrency)
		if cerr := ctx.Err(); cerr != nil {
			return PurchaseView{}, interrupted(cerr, err)
		}
		if err != nil {
			rate = nil
		}
	}

	return runOnce(ctx, func(ctx context.Context) (PurchaseView, error) {
		created, err := u.purchase.CreatePurchase(ctx, purchaseuc.CreatePurchaseParams{
			UserID:   params.UserID,
			Details:  params.Details,
			CouponID: params.CouponID,
		})
		if err != nil {
			return PurchaseView{}, err
		}
		return PurchaseView{Purchase: created, ReferenceAmount: referenceAmount(rate, created.TotalAmount)}, nil
	})
}

// interrupted は、要求が打ち切られたことを表すエラーを返します。取り消しは apperror.ErrCanceled、期限切れは apperror.ErrUnavailable です。
// fetchErr は文言だけを残し、応答の分類には加えません。
func interrupted(ctxErr, fetchErr error) error {
	kind := apperror.ErrUnavailable
	if xerrors.Is(ctxErr, context.Canceled) {
		kind = apperror.ErrCanceled
	}
	if fetchErr != nil {
		kind = xerrors.Wrap(kind, fetchErr.Error())
	}
	return xerrors.Join(kind, ctxErr)
}

// referenceAmount は、合計金額（基軸通貨のセント）の参考換算額を算出します。
// レートが無い場合と、換算額が表示通貨の最小単位整数の範囲を超える場合は nil を返します。
func referenceAmount(rate *exchangeratebndry.Rate, totalCents int) *ReferenceAmountView {
	if rate == nil {
		return nil
	}
	// 決済スケール（整数セント）の合計を価格スケール（基軸通貨の decimal）へ戻して換算入力にする。
	amount := decimal.FromInt(int64(totalCents)).DivRound(decimal.FromInt(centsPerBaseUnit), minorUnitDigits)
	ref, err := exchangerate.BuildReferenceAmount(rate, amount)
	if err != nil {
		return nil
	}
	return &ReferenceAmountView{
		Currency: ref.Currency,
		Amount:   ref.Amount,
		Rate:     ref.Rate,
		RateDate: ref.RateDate,
	}
}
