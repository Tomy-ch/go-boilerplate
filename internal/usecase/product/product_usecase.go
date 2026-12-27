//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package product は、商品の参照・作成ユースケースと商品画像アップロードユースケースを提供します。
package product

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/domain/product/category"
	"go-boilerplate/internal/domain/product/status"
	"go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/internal/usecase/product/command"
	"go-boilerplate/internal/usecase/product/query"
	"go-boilerplate/internal/usecase/tools/paging"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

const maxProductPriceFilterLength = 40

// errUnpublishedInPublishedRead は、公開中として取得した読み取りに未公開の商品が混じっていた場合のエラーです（ensurePublished 参照）。
var errUnpublishedInPublishedRead = xerrors.Wrap(apperror.ErrInternal, "unpublished product in published read")

// ProductView は、商品 1 件分のユースケース出力 DTO です。Price はサブセント精度を保持する価格スケールの十進量です。
// ステータス・カテゴリは商品集約の一部として ID と名称を保持します（画面側での再解決は不要です）。
type ProductView struct {
	ID                    uuid.UUID
	Name                  string
	Description           *string
	Price                 decimal.Decimal
	Quantity              int
	StockWarningThreshold *int
	StatusID              uuid.UUID
	StatusName            string
	CategoryID            uuid.UUID
	CategoryName          string
	PublishedAt           *time.Time
	DiscontinuedAt        *time.Time
	// Images は、商品画像を表示順の昇順で並べたものです。画像未設定の場合は空です。
	Images []ProductImageItemView
	// Version は、楽観ロックのバージョンです。部分更新の要求へそのまま渡すことで競合を検出できます。
	Version int
}

// ProductImageItemView は、商品画像 1 件分のユースケース出力 DTO です。
type ProductImageItemView struct {
	// Path は、格納されたオブジェクトのパス（キー）です。表示 URL は上位が組み立てます。
	Path string
	// DisplaySort は、同一商品内での表示順です。
	DisplaySort int
}

// ProductListView は、公開商品一覧（cursor ページネーション）の取得結果を表します。
type ProductListView struct {
	// Items は、現在ページの商品一覧です。
	Items []ProductView
	// NextCursor は、次ページ取得用の不透明カーソルです。最終ページの場合は nil です。
	NextCursor *string
}

// ListProductsParams は、公開商品一覧取得の入力パラメータです。
type ListProductsParams struct {
	SearchFilter

	// Cursor は、cursor ページネーションの取得件数と境界を表します。
	Cursor *paging.Cursor
	// Ascending は、並び順を昇順で取得する場合に true、降順の場合に false です。
	// 並び順の軸は IncludeUnpublished により変わります（公開日時 / 登録日時）。
	Ascending bool
	// IncludeUnpublished は、未公開の商品も母集団に含める場合に true です。
	// true は admin だけが指定でき、その判定は Authorizer に委ねます。
	IncludeUnpublished bool
}

// CountProductsParams は、商品一致件数取得の入力パラメータです。
// 一覧と母集団を揃えるため、絞り込み条件と可視範囲の両方を一覧と同じ形で受け取ります。
type CountProductsParams struct {
	SearchFilter

	// IncludeUnpublished は、未公開の商品も母集団に含める場合に true です。
	IncludeUnpublished bool
}

// GetProductParams は、単一商品取得の入力パラメータです。
type GetProductParams struct {
	// ID は、取得する商品の ID です。
	ID uuid.UUID
	// IncludeUnpublished は、未公開の商品も取得対象に含める場合に true です。
	IncludeUnpublished bool
}

// SearchFilter は、公開商品の絞り込み条件です。一覧と一致件数は同じ母集団を指すため双方がこれを
// 共有します。片方にだけ条件が増えた状態は、この型を経由する限り表現できません。
type SearchFilter struct {
	// CategoryID は、商品カテゴリ ID による絞り込みです。nil の場合は絞り込みません。非推奨で、
	// CategoryCodes と同時に指定された場合は validateMasterFilter が拒否します。
	CategoryID *uuid.UUID
	// StatusID は、商品ステータス ID による絞り込みです。nil の場合は絞り込みません。非推奨で、
	// StatusCodes と同時に指定された場合は validateMasterFilter が拒否します。
	StatusID *uuid.UUID
	// CategoryCodes は、商品カテゴリコードによる絞り込みです。いずれかに一致する商品を対象とし、
	// 空の場合は絞り込みません。存在しないコードは一致 0 件として扱います。
	CategoryCodes []int16
	// StatusCodes は、商品ステータスコードによる絞り込みです。いずれかに一致する商品を対象とし、
	// 空の場合は絞り込みません。存在しないコードは一致 0 件として扱います。
	StatusCodes []int16
	// Keyword は、商品名・説明への部分一致検索キーワードです。nil の場合は絞り込みません。
	Keyword *string
	// MinPrice / MaxPrice は、価格の包含下限／包含上限を表す十進文字列です。nil の側は制限しません。
	MinPrice *string
	MaxPrice *string
	// MinQuantity / MaxQuantity は、在庫数の包含下限／包含上限です。nil の側は制限しません。
	MinQuantity *int32
	MaxQuantity *int32
	// Discontinued は、廃番かどうかによる絞り込みです。nil の場合は絞り込みません。
	Discontinued *bool
}

// ProductCountView は、公開商品検索の一致件数です。
type ProductCountView struct {
	Count int64
}

// productListRange は、検証済みの価格・在庫数の範囲フィルタです。各値は非負で、下限は上限を超えません。
// nil のフィールドは対応する境界を課しません。
type productListRange struct {
	minPrice    *money.Price
	maxPrice    *money.Price
	minQuantity *int32
	maxQuantity *int32
}

// Usecase は、商品に関するアプリケーションユースケースを定義します。
type Usecase interface {
	// ListProducts は、商品を cursor ページネーションで取得します。
	// 既定は公開済みのみを公開日時順で返し、params.IncludeUnpublished が true のときは未公開も含めて
	// 登録日時順で返します。true の指定は admin のみが通り、未認証は 401、非 admin は 403 を返します。
	ListProducts(ctx context.Context, authn *auth.Authn, params ListProductsParams) (ProductListView, error)
	// CountProducts は、検索条件に一致する商品の件数を取得します。母集団の定義は ListProducts と同一です。
	// params.IncludeUnpublished の指定は admin のみが通り、未認証は 401、非 admin は 403 を返します。
	CountProducts(ctx context.Context, authn *auth.Authn, params CountProductsParams) (ProductCountView, error)
	// GetProduct は、ID から単一商品を取得します。既定では未存在・非公開はいずれも NotFound を返します（存在秘匿）。
	// params.IncludeUnpublished が true のときは未公開も取得でき、その指定は admin のみが通ります
	// （未認証は 401、非 admin は 403）。拒否は商品の存在を調べる前に判定します。
	GetProduct(ctx context.Context, authn *auth.Authn, params GetProductParams) (ProductView, error)
	// UploadProductImage は、admin が商品画像をアップロードし、格納先のオブジェクトパスを返します。
	// 非 admin は 403、非対応形式は 415、サイズ超過は 413、空データは 422 を返します。
	UploadProductImage(ctx context.Context, authn *auth.Authn, params UploadProductImageParams) (ProductImageView, error)
	// CreateProduct は、admin が商品を作成し、作成した商品を返します。未認証は 401、非 admin は 403、
	// 負価格・負在庫・名称長超過などの業務不変条件違反は 422、status / category の不在は整合性異常として 500 を返します。
	CreateProduct(ctx context.Context, authn *auth.Authn, params CreateProductParams) (ProductView, error)
	// UpdateProduct は、admin が商品の属性を部分更新し、更新後の商品を返します。未認証は 401、非 admin は 403、
	// 未存在は 404、読み込み後に他者が更新していた場合は 409、業務不変条件違反は 422 を返します。
	UpdateProduct(ctx context.Context, authn *auth.Authn, id uuid.UUID, params UpdateProductParams) (ProductView, error)
	// DiscontinueProduct は、admin が商品を廃番にし、影響の件数を返します。未認証は 401、非 admin は 403、
	// 未存在は 404、進行中の購入が残っている場合は 409、値引き率が範囲外の場合は 422 を返します。
	// 商品の非公開化と代替クーポンの一括発行は同一トランザクションで行います。
	DiscontinueProduct(ctx context.Context, authn *auth.Authn, id uuid.UUID, params DiscontinueProductParams) (DiscontinueProductView, error)
	// GetDiscontinueImpact は、admin が廃番の影響を実行前に件数で取得します。未認証は 401、非 admin は 403、
	// 未存在は 404 を返します。行をロックしないため実行時の件数と一致する保証はありません。
	GetDiscontinueImpact(ctx context.Context, authn *auth.Authn, id uuid.UUID) (DiscontinueImpactView, error)
	// UpdateProductStock は、admin が商品の在庫を増減し、更新後の商品を返します。未認証は 401、非 admin は 403、
	// 未存在は 404、取得後に他者が更新していた場合は 409、増減後の在庫が保持できる範囲を外れる場合は 422 を返します。
	UpdateProductStock(
		ctx context.Context, authn *auth.Authn, id uuid.UUID, params UpdateProductStockParams,
	) (ProductView, error)
	// ListLowStockProducts は、admin が在庫警告閾値以下まで在庫が減った商品を在庫の少ない順に取得します。
	// 未認証は 401、非 admin は 403 を返します。
	ListLowStockProducts(
		ctx context.Context, authn *auth.Authn, params ListLowStockProductsParams,
	) (ProductLowStockListView, error)
}

type usecase struct {
	tracer         observability.LayerTracer
	txm            tx.Manager
	repo           product.Repository
	categoryRepo   category.Repository
	statusRepo     status.Repository
	storage        objectstorage.Storage
	authorizer     authz.Authorizer
	clock          clock.Clock
	maxUploadBytes int64

	// 廃番のジャーニーが跨ぐ依存。購入は進行中の判定に、クーポンは再実行時の実績に用います。
	purchaseRepo           purchase.Repository
	discontinueCmd         command.CommandService
	discontinueImpactQuery query.DiscontinueImpactQueryService
}

// Deps は、Usecase が必要とする依存です。
type Deps struct {
	Txm                    tx.Manager
	Repo                   product.Repository
	CategoryRepo           category.Repository
	StatusRepo             status.Repository
	Storage                objectstorage.Storage
	Authorizer             authz.Authorizer
	Clock                  clock.Clock
	MaxUploadBytes         int64
	PurchaseRepo           purchase.Repository
	DiscontinueCmd         command.CommandService
	DiscontinueImpactQuery query.DiscontinueImpactQueryService
	Tracer                 observability.TracerFactory
}

// New は、商品に関するユースケース実装を生成します。
func New(deps Deps) Usecase {
	return &usecase{
		tracer:                 deps.Tracer.Usecase(),
		txm:                    deps.Txm,
		repo:                   deps.Repo,
		categoryRepo:           deps.CategoryRepo,
		statusRepo:             deps.StatusRepo,
		storage:                deps.Storage,
		authorizer:             deps.Authorizer,
		clock:                  deps.Clock,
		maxUploadBytes:         deps.MaxUploadBytes,
		purchaseRepo:           deps.PurchaseRepo,
		discontinueCmd:         deps.DiscontinueCmd,
		discontinueImpactQuery: deps.DiscontinueImpactQuery,
	}
}

func parseProductPriceFilter(name, value string) (*money.Price, error) {
	if len(value) > maxProductPriceFilterLength {
		return nil, xerrors.Wrap(apperror.ErrInvalidArgument, name+" is too long")
	}
	parsed, err := decimal.Parse(value)
	if err != nil {
		return nil, xerrors.Wrap(apperror.ErrInvalidArgument, name+" must be a non-negative decimal")
	}
	price, err := money.NewPrice(parsed)
	if err != nil {
		return nil, xerrors.Wrap(apperror.ErrInvalidArgument, name+" must be a non-negative decimal")
	}
	return &price, nil
}

// validateMasterFilter は、マスタ参照の絞り込みが非推奨の ID と後継のコードで二重に指定されていないことを
// 検証します。両方が来た場合にどちらかを優先すると、送ったのに無視された側が静かに効かなくなるため拒否します。
func validateMasterFilter(filter SearchFilter) error {
	if filter.CategoryID != nil && len(filter.CategoryCodes) > 0 {
		return xerrors.Wrap(apperror.ErrInvalidArgument, "categoryId and categoryCodes must not be specified together")
	}
	if filter.StatusID != nil && len(filter.StatusCodes) > 0 {
		return xerrors.Wrap(apperror.ErrInvalidArgument, "statusId and statusCodes must not be specified together")
	}
	return nil
}

func parseProductListRange(filter SearchFilter) (productListRange, error) {
	if err := validateMasterFilter(filter); err != nil {
		return productListRange{}, err
	}

	result := productListRange{minQuantity: filter.MinQuantity, maxQuantity: filter.MaxQuantity}
	if filter.MinPrice != nil {
		minPrice, err := parseProductPriceFilter("minPrice", *filter.MinPrice)
		if err != nil {
			return productListRange{}, err
		}
		result.minPrice = minPrice
	}
	if filter.MaxPrice != nil {
		maxPrice, err := parseProductPriceFilter("maxPrice", *filter.MaxPrice)
		if err != nil {
			return productListRange{}, err
		}
		result.maxPrice = maxPrice
	}
	if result.minPrice != nil && result.maxPrice != nil &&
		result.minPrice.Decimal().Cmp(result.maxPrice.Decimal()) > 0 {
		return productListRange{}, xerrors.Wrap(apperror.ErrInvalidArgument, "minPrice must not exceed maxPrice")
	}
	if result.minQuantity != nil && *result.minQuantity < 0 {
		return productListRange{}, xerrors.Wrap(apperror.ErrInvalidArgument, "minQuantity must be non-negative")
	}
	if result.maxQuantity != nil && *result.maxQuantity < 0 {
		return productListRange{}, xerrors.Wrap(apperror.ErrInvalidArgument, "maxQuantity must be non-negative")
	}
	if result.minQuantity != nil && result.maxQuantity != nil && *result.minQuantity > *result.maxQuantity {
		return productListRange{}, xerrors.Wrap(apperror.ErrInvalidArgument, "minQuantity must not exceed maxQuantity")
	}
	return result, nil
}

func (u *usecase) ListProducts(
	ctx context.Context, authn *auth.Authn, params ListProductsParams,
) (ProductListView, error) {
	if params.Cursor == nil {
		return ProductListView{}, xerrors.Wrap(apperror.ErrInvalidArgument, "cursor must not be nil")
	}

	rangeFilter, err := parseProductListRange(params.SearchFilter)
	if err != nil {
		return ProductListView{}, err
	}

	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if err := u.authorizeUnpublishedRead(ctx, authn, params.IncludeUnpublished); err != nil {
		return ProductListView{}, err
	}

	// 母集団が変わると並び順の軸も変わるため、取得とカーソル生成は同じ枝で揃えます。
	var (
		products product.Products
		encode   func(last *product.Product) string
	)
	if params.IncludeUnpublished {
		products, err = u.findAllPage(ctx, params, rangeFilter)
		encode = encodeAllProductCursor
	} else {
		products, err = u.findPublishedPage(ctx, params, rangeFilter)
		encode = encodeProductCursor
	}
	if err != nil {
		return ProductListView{}, err
	}

	limit := params.Cursor.Limit()
	hasNext := len(products) > limit
	if hasNext {
		products = products[:limit]
	}

	items := make([]ProductView, len(products))
	for i, p := range products {
		items[i] = toProductView(p)
	}

	var nextCursor *string
	if hasNext && len(products) > 0 {
		// len 判定は防御的な安全弁。hasNext は len > limit なので limit >= 1 の下では冗長だが、
		// limit の下限保証は paging.NewCursor 依存であり、ゼロ値 Cursor 混入時の products[-1] panic を防ぐ。
		encoded := encode(products[len(products)-1])
		nextCursor = &encoded
	}

	return ProductListView{Items: items, NextCursor: nextCursor}, nil
}

func (u *usecase) CountProducts(
	ctx context.Context, authn *auth.Authn, params CountProductsParams,
) (ProductCountView, error) {
	rangeFilter, err := parseProductListRange(params.SearchFilter)
	if err != nil {
		return ProductCountView{}, err
	}

	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if err := u.authorizeUnpublishedRead(ctx, authn, params.IncludeUnpublished); err != nil {
		return ProductCountView{}, err
	}

	filter := toDomainSearchFilter(params.SearchFilter, rangeFilter)

	var count int64
	if params.IncludeUnpublished {
		count, err = u.repo.CountAll(ctx, filter)
	} else {
		count, err = u.repo.CountPublished(ctx, filter)
	}
	if err != nil {
		return ProductCountView{}, err
	}

	return ProductCountView{Count: count}, nil
}

// toDomainSearchFilter は、usecase の検索条件を検証済みの範囲条件と合わせてドメインの検索条件へ写像します。
// 一覧と一致件数が同じ母集団を指す保証はこの 1 箇所に集約します。写像を呼び出し側へ展開すると、
// 条件を 1 つ足したときに片方だけへ足せてしまいます。
func toDomainSearchFilter(filter SearchFilter, r productListRange) product.SearchFilter {
	return product.SearchFilter{
		CategoryID:    filter.CategoryID,
		StatusID:      filter.StatusID,
		CategoryCodes: filter.CategoryCodes,
		StatusCodes:   filter.StatusCodes,
		Keyword:       filter.Keyword,
		MinPrice:      r.minPrice,
		MaxPrice:      r.maxPrice,
		MinQuantity:   r.minQuantity,
		MaxQuantity:   r.maxQuantity,
		Discontinued:  filter.Discontinued,
	}
}

// GetProduct は、存在秘匿を Repository が返す NotFound に委ね、usecase 側では公開判定を再実装しません。
// Repository のエラーをそのまま伝播させることで、未存在と非公開が 404 として区別不能に保たれます。
// 未公開を含める指定の可否は商品を引く前に判定するため、拒否から商品の存在有無は分かりません。
func (u *usecase) GetProduct(
	ctx context.Context, authn *auth.Authn, params GetProductParams,
) (ProductView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if err := u.authorizeUnpublishedRead(ctx, authn, params.IncludeUnpublished); err != nil {
		return ProductView{}, err
	}

	if params.IncludeUnpublished {
		p, err := u.repo.FindByID(ctx, params.ID)
		if err != nil {
			return ProductView{}, err
		}

		return toProductView(p), nil
	}

	p, err := u.repo.FindPublishedByID(ctx, params.ID)
	if err != nil {
		return ProductView{}, err
	}
	if err := ensurePublished(product.Products{p}); err != nil {
		return ProductView{}, err
	}

	return toProductView(p), nil
}

// authorizeUnpublishedRead は、未公開商品を含む参照の可否を判定します。
// 既定の可視範囲（公開済みのみ）は認証を要さないため、includeUnpublished が false のときは何も課しません。
// 一覧・一致件数・詳細はいずれも同じ能力を要求するため、判定はこの 1 箇所に集約します。
func (u *usecase) authorizeUnpublishedRead(ctx context.Context, authn *auth.Authn, includeUnpublished bool) error {
	if !includeUnpublished {
		return nil
	}
	if authn == nil {
		return apperror.ErrUnauthenticated
	}

	return u.authorizer.Authorize(
		ctx, authn, authz.ActionProductReadUnpublished, authz.NewResource("product", nil),
	)
}

// findPublishedPage は、公開済み商品のページを (published_at, id) の keyset で取得します。
func (u *usecase) findPublishedPage(
	ctx context.Context, params ListProductsParams, rangeFilter productListRange,
) (product.Products, error) {
	after, err := decodeProductCursor(params.Cursor)
	if err != nil {
		return nil, err
	}

	domainParams := product.ListParams{
		SearchFilter: toDomainSearchFilter(params.SearchFilter, rangeFilter),
		Limit:        params.Cursor.Limit32() + 1,
		Ascending:    params.Ascending,
	}
	if after != nil {
		publishedAt := after.publishedAt
		id := after.id
		domainParams.AfterPublishedAt = &publishedAt
		domainParams.AfterID = &id
	}

	products, err := u.repo.FindPublishedList(ctx, domainParams)
	if err != nil {
		return nil, err
	}
	if err := ensurePublished(products); err != nil {
		return nil, err
	}

	return products, nil
}

// findAllPage は、公開状態を問わない商品のページを (created_at, id) の keyset で取得します。
// 未公開の商品は公開日時を持たないため、ensurePublished による検算は行いません。
func (u *usecase) findAllPage(
	ctx context.Context, params ListProductsParams, rangeFilter productListRange,
) (product.Products, error) {
	after, err := decodeAllProductCursor(params.Cursor)
	if err != nil {
		return nil, err
	}

	domainParams := product.AllListParams{
		SearchFilter: toDomainSearchFilter(params.SearchFilter, rangeFilter),
		Limit:        params.Cursor.Limit32() + 1,
		Ascending:    params.Ascending,
	}
	if after != nil {
		createdAt := after.createdAt
		id := after.id
		domainParams.AfterCreatedAt = &createdAt
		domainParams.AfterID = &id
	}

	return u.repo.FindAllList(ctx, domainParams)
}

// ensurePublished は、Repository が公開中として返した商品がドメイン定義でも公開中であることを確かめ、
// 絞り込みを実行する SQL と Product.IsPublished が食い違っていれば errUnpublishedInPublishedRead を返します。
// 背景: internal/usecase/README.md § Verifying infrastructure against the domain.
func ensurePublished(products product.Products) error {
	for _, p := range products {
		if !p.IsPublished() {
			return xerrors.Wrap(errUnpublishedInPublishedRead, p.ID().String())
		}
	}
	return nil
}

func toProductView(p *product.Product) ProductView {
	return ProductView{
		ID:                    p.ID(),
		Name:                  p.Name(),
		Description:           p.Description(),
		Price:                 p.Price().Decimal(),
		Quantity:              p.Quantity(),
		StockWarningThreshold: p.StockWarningThreshold(),
		StatusID:              p.Status().ID(),
		StatusName:            p.Status().Name(),
		CategoryID:            p.Category().ID(),
		CategoryName:          p.Category().Name(),
		PublishedAt:           p.PublishedAt(),
		DiscontinuedAt:        p.DiscontinuedAt(),
		Images:                toProductImageItemViews(p.Images()),
		Version:               p.Version(),
	}
}

// toProductImageItemViews は、商品画像を出力 DTO へ変換します。並びは集約が保持する表示順のままです。
func toProductImageItemViews(images []product.Image) []ProductImageItemView {
	views := make([]ProductImageItemView, len(images))
	for i, img := range images {
		views[i] = ProductImageItemView{Path: img.ImagePath(), DisplaySort: img.DisplaySort()}
	}
	return views
}
