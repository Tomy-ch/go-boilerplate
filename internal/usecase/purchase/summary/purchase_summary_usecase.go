//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package summary は、認証主体自身の購入集計の参照ユースケースを提供します。
package summary

import (
	"context"
	"fmt"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/purchase/query"
	"go-boilerplate/internal/usecase/tools/timewindow"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

const (
	// GroupByCategory は、商品カテゴリ単位でグループ化する指定です。
	GroupByCategory GroupKind = "category"
	// GroupByProduct は、商品単位でグループ化する指定です。
	GroupByProduct GroupKind = "product"
)

// GroupKind は、集計のグループ化単位です。
type GroupKind string

// groupLevel は、集計行を 1 つのグループ化単位で見たときのマップキーと表示名です。
type groupLevel struct {
	key  string
	name string
}

// GetSummaryParams は、購入集計取得ユースケースの入力パラメータです。
type GetSummaryParams struct {
	// Window は、集計対象期間です。ゼロ値は全期間を意味します。
	Window timewindow.Window
	// GroupBy は、グループ化単位を適用順（先頭が最上位の階層）に並べたものです。空ならグループ化しません。
	GroupBy []GroupKind
}

// StatusCountView は、ステータス別内訳 1 件分のユースケース出力 DTO です。
// ステータスは購入ステータスマスタで解決済みの ID・業務キー・名称、TotalAmount は USD セント単位の整数です。
type StatusCountView struct {
	StatusID    uuid.UUID
	StatusCode  int
	StatusName  string
	Count       int64
	TotalAmount int64
}

// GroupNodeView は、グループ化した集計 1 ノード分のユースケース出力 DTO です。
// ItemsTotal は価格スケールの正確な decimal（USD ドル）で、下位ノードを持つ場合はその総和と一致します。
type GroupNodeView struct {
	// Name は、グループの表示名（カテゴリ名称・商品名称）です。
	Name string
	// ItemsTotal は、当該グループの明細金額の合計です。
	ItemsTotal decimal.Decimal
	// Groups は、下位のグループ化単位ごとのノードです。最下位のノードでは nil です。
	Groups map[string]GroupNodeView
}

// SummaryView は、購入集計のユースケース出力 DTO です。全フィールドは GetPurchaseSummary が定義する
// 同一の母集団から算出します。ItemsTotal と Groups は別のクエリで読むため、他のフィールドと同一時点とは限りません。
type SummaryView struct {
	// TotalCount / TotalAmount は、購入件数と支払金額（小計 - 値引き額 + 税額 + 送料）の合計です。
	// 対象がない場合はいずれも 0 で、TotalAmount は USD セント単位の整数です。
	TotalCount  int64
	TotalAmount int64
	// ItemsTotal は、明細金額（単価 × 数量）の合計です。税額・送料を含まないため TotalAmount とは
	// 一致せず、価格スケールの正確な decimal（USD ドル）です。
	ItemsTotal decimal.Decimal
	// StatusBreakdown は、購入に出現したステータスのみの内訳です。対象がない場合は空スライスです。
	StatusBreakdown []StatusCountView
	// Groups は、GetSummaryParams.GroupBy の最上位単位ごとのノードです。グループ化しない場合は nil です。
	Groups map[string]GroupNodeView
}

// Usecase は、認証主体自身の購入集計の参照ユースケースを定義します。
type Usecase interface {
	// GetPurchaseSummary は、認証主体自身の購入の件数・支払金額・明細金額・ステータス別内訳を返します。
	// 集計は認証主体の userID に限定され、他ユーザーの購入は含みません。キャンセル済みの購入は除外します。
	// params.GroupBy を指定した場合は、明細金額をその単位へ分解した内訳も返します。
	// 対象の購入がない場合はゼロ値を返します。グループ化指定が不正な場合は InvalidArgument を返します。
	// 支払金額の合計が int64 に収まらない場合は Internal を返します。
	GetPurchaseSummary(ctx context.Context, authn *auth.Authn, params GetSummaryParams) (SummaryView, error)
}

type usecase struct {
	tracer observability.LayerTracer
	qs     query.PurchaseSummaryQueryService
}

// New は、購入集計の参照ユースケースを生成します。
func New(
	qs query.PurchaseSummaryQueryService,
	tf observability.TracerFactory,
) Usecase {
	return &usecase{
		tracer: tf.Usecase(),
		qs:     qs,
	}
}

func (u *usecase) GetPurchaseSummary(
	ctx context.Context, authn *auth.Authn, params GetSummaryParams,
) (SummaryView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if authn == nil {
		return SummaryView{}, xerrors.Wrap(apperror.ErrUnauthenticated, "requires authenticated user")
	}
	userID, err := authn.UserID()
	if err != nil {
		return SummaryView{}, xerrors.Wrap(err, "failed to get user ID from authenticator")
	}

	if err = validateGroupBy(params.GroupBy); err != nil {
		return SummaryView{}, err
	}

	statuses, err := u.qs.SummarizeByUserID(ctx, userID, params.Window)
	if err != nil {
		return SummaryView{}, err
	}

	view, err := toSummaryView(statuses)
	if err != nil {
		return SummaryView{}, err
	}

	itemsTotal, groups, err := u.summarizeItems(ctx, userID, params.Window, params.GroupBy)
	if err != nil {
		return SummaryView{}, err
	}

	view.ItemsTotal = itemsTotal
	view.Groups = groups
	return view, nil
}

// summarizeItems は、明細金額の合計と、要求されたグループ化単位の内訳を返します。
// グループ化しない呼び出しは商品単位の行を読まずに合計だけを取り、要求された場合のみ内訳を畳み込みます。
func (u *usecase) summarizeItems(
	ctx context.Context, userID uuid.UUID, window timewindow.Window, groupBy []GroupKind,
) (decimal.Decimal, map[string]GroupNodeView, error) {
	if len(groupBy) == 0 {
		total, err := u.qs.SumItemsByUserID(ctx, userID, window)
		if err != nil {
			return decimal.Decimal{}, nil, err
		}
		return total, nil, nil
	}

	rows, err := u.qs.SummarizeItemsByProductByUserID(ctx, userID, window)
	if err != nil {
		return decimal.Decimal{}, nil, err
	}
	total, groups := toGroups(rows, groupBy)
	return total, groups, nil
}

// validateGroupBy は、グループ化単位の指定を検証します。未知の単位と同一単位の重複を拒否します。
// 重複を通すと同じ階層が入れ子になり、内訳の総和が親と一致しなくなります。
func validateGroupBy(groupBy []GroupKind) error {
	seen := make(map[GroupKind]struct{}, len(groupBy))
	for _, g := range groupBy {
		if g != GroupByCategory && g != GroupByProduct {
			return xerrors.Wrap(apperror.ErrInvalidArgument, fmt.Sprintf("unknown groupBy: %s", g))
		}
		if _, dup := seen[g]; dup {
			return xerrors.Wrap(apperror.ErrInvalidArgument, fmt.Sprintf("groupBy %s appears more than once", g))
		}
		seen[g] = struct{}{}
	}
	return nil
}

// toSummaryView は、ステータス別の集計結果を総計へ畳み込みつつ出力 DTO へ写像します。
// 総計をステータス別集計から導くことで、総件数・合計金額と内訳が同一スナップショットで整合します。
func toSummaryView(results []query.PurchaseStatusSummaryReadModel) (SummaryView, error) {
	view := SummaryView{StatusBreakdown: make([]StatusCountView, len(results))}
	for i, r := range results {
		total := view.TotalAmount + r.TotalAmount
		// 和の増減が加えた値の符号と食い違うのは、int64 の範囲を超えて折り返したときだけ。
		if (total > view.TotalAmount) != (r.TotalAmount > 0) {
			return SummaryView{}, xerrors.Wrap(apperror.ErrInternal, "purchase summary total amount exceeds int64")
		}
		view.TotalCount += r.Count
		view.TotalAmount = total
		view.StatusBreakdown[i] = StatusCountView{
			StatusID:    r.StatusID,
			StatusCode:  r.StatusCode,
			StatusName:  r.StatusName,
			Count:       r.Count,
			TotalAmount: r.TotalAmount,
		}
	}
	return view, nil
}

// toGroups は、商品単位の集計行を groupBy の指定順に入れ子のマップへ畳み込み、その総和も返します。
// 総和を同じ行から導くことで、明細金額の合計と内訳が必ず一致します。
func toGroups(
	rows []query.PurchaseItemSummaryReadModel, groupBy []GroupKind,
) (decimal.Decimal, map[string]GroupNodeView) {
	groups := make(map[string]GroupNodeView, len(rows))
	total := decimal.Decimal{}
	for _, row := range rows {
		groups = accumulate(groups, levelsOf(row, groupBy), row.ItemsTotal)
		total = total.Add(row.ItemsTotal)
	}
	return total, groups
}

// levelsOf は、集計行を groupBy の指定順にたどるためのキーと表示名の並びへ写像します。
// カテゴリ名は商品カテゴリマスタで一意なためそのままキーにでき、商品名は一意でないため ID をキーにします
// （同名の別商品を 1 つのグループへ畳み込まないため）。
func levelsOf(row query.PurchaseItemSummaryReadModel, groupBy []GroupKind) []groupLevel {
	levels := make([]groupLevel, 0, len(groupBy))
	for _, g := range groupBy {
		switch g {
		case GroupByCategory:
			levels = append(levels, groupLevel{key: row.CategoryName, name: row.CategoryName})
		case GroupByProduct:
			levels = append(levels, groupLevel{key: row.ProductID.String(), name: row.ProductName})
		}
	}
	return levels
}

// accumulate は、1 行の金額を levels がたどる各階層のノードへ加算し、更新後のマップを返します。
// どの階層のノードもその配下の総和を持つため、内訳の合計は常に親と一致します。
func accumulate(groups map[string]GroupNodeView, levels []groupLevel, amount decimal.Decimal) map[string]GroupNodeView {
	if groups == nil && len(levels) > 0 {
		groups = make(map[string]GroupNodeView, 1)
	}
	siblings := groups
	for i, level := range levels {
		node := siblings[level.key]
		node.Name = level.name
		node.ItemsTotal = node.ItemsTotal.Add(amount)
		if node.Groups == nil && i < len(levels)-1 {
			node.Groups = make(map[string]GroupNodeView, 1)
		}
		siblings[level.key] = node
		siblings = node.Groups
	}
	return groups
}
