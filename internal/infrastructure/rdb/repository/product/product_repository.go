// Package product は、商品リポジトリ（product.Repository）の RDB 実装を提供します。
package product

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

const productNotFoundMessage = "product was not found"

type (
	repository struct {
		db     driver.DatabaseDriver
		tracer observability.LayerTracer
	}

	// productRow は、商品行と固定参照マスタ JOIN で解決したステータス名・カテゴリ名をまとめた変換元です。
	productRow struct {
		model.Product

		StatusName   string `gorm:"column:status_name"`
		CategoryName string `gorm:"column:category_name"`
	}

	productCounts struct {
		TotalCount     int64 `gorm:"column:total_count"`
		PublishedCount int64 `gorm:"column:published_count"`
	}
)

// New は、product.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) product.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

func (r *repository) FindPublishedList(ctx context.Context, params product.ListParams) (product.Products, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, params.Limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	page := searchPage{ascending: params.Ascending, afterAt: params.AfterPublishedAt, afterID: params.AfterID}
	var rows []productRow
	err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_published_list")).
		Select(q.Product.ALL, q.ProductStatus.Name.As("status_name"), q.ProductCategory.Name.As("category_name")).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(q.Product.PublishedAt.IsNotNull()).
		Where(productConditions(q, params.SearchFilter)...).
		Where(categoryCodeConditions(q, params.CategoryCodes)...).
		Where(statusCodeConditions(q, params.StatusCodes)...).
		Where(afterPublished(q, page)...).
		Order(publishedOrder(q, page.ascending)...).
		Limit(int(params.Limit)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return r.buildProducts(ctx, rows)
}

func (r *repository) CountPublished(ctx context.Context, filter product.SearchFilter) (int64, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	if len(filter.CategoryCodes) == 0 && len(filter.StatusCodes) == 0 {
		count, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.count_published")).
			Where(q.Product.PublishedAt.IsNotNull()).
			Where(productConditions(q, filter)...).
			Count()
		if err != nil {
			return 0, pgerror.NormalizeError(err)
		}
		return count, nil
	}

	count, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.count_published")).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(q.Product.PublishedAt.IsNotNull()).
		Where(productConditions(q, filter)...).
		Where(categoryCodeConditions(q, filter.CategoryCodes)...).
		Where(statusCodeConditions(q, filter.StatusCodes)...).
		Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return count, nil
}

func (r *repository) FindAllList(ctx context.Context, params product.AllListParams) (product.Products, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, params.Limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	page := searchPage{ascending: params.Ascending, afterAt: params.AfterCreatedAt, afterID: params.AfterID}
	var rows []productRow
	err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_all_list")).
		Select(q.Product.ALL, q.ProductStatus.Name.As("status_name"), q.ProductCategory.Name.As("category_name")).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(productConditions(q, params.SearchFilter)...).
		Where(categoryCodeConditions(q, params.CategoryCodes)...).
		Where(statusCodeConditions(q, params.StatusCodes)...).
		Where(afterCreated(q, page)...).
		Order(createdOrder(q, page.ascending)...).
		Limit(int(params.Limit)).
		Scan(&rows)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return r.buildProducts(ctx, rows)
}

func (r *repository) CountAll(ctx context.Context, filter product.SearchFilter) (int64, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	if len(filter.CategoryCodes) == 0 && len(filter.StatusCodes) == 0 {
		count, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.count_all")).
			Where(productConditions(q, filter)...).
			Count()
		if err != nil {
			return 0, pgerror.NormalizeError(err)
		}
		return count, nil
	}

	count, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.count_all")).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(productConditions(q, filter)...).
		Where(categoryCodeConditions(q, filter.CategoryCodes)...).
		Where(statusCodeConditions(q, filter.StatusCodes)...).
		Count()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return count, nil
}

func (r *repository) FindAllLowStock(ctx context.Context, limit int32) (product.Products, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return nil, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_all_low_stock")).
		Joins(q.Product.Status, q.Product.Category).
		Preload(q.Product.Images.On(q.ProductImage.DeletedAt.IsNull()).Order(q.ProductImage.ProductID, q.ProductImage.DisplaySort)).
		Where(q.Product.StockWarningThreshold.IsNotNull(), q.Product.Quantity.LteCol(q.Product.StockWarningThreshold)).
		Order(q.Product.Quantity, q.Product.ID).
		Limit(int(limit)).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return relatedRowsToProducts(rows)
}

func (r *repository) FindPublishedByID(ctx context.Context, id uuid.UUID) (*product.Product, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_published_by_id")).
		Joins(q.Product.Status, q.Product.Category).
		Preload(q.Product.Images.On(q.ProductImage.DeletedAt.IsNull()).Order(q.ProductImage.DisplaySort)).
		Where(q.Product.ID.Eq(id), q.Product.PublishedAt.IsNotNull()).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return relatedRowToProduct(row)
}

func (r *repository) FindByID(ctx context.Context, id uuid.UUID) (*product.Product, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_by_id")).
		Joins(q.Product.Status, q.Product.Category).
		Preload(q.Product.Images.On(q.ProductImage.DeletedAt.IsNull()).Order(q.ProductImage.DisplaySort)).
		Where(q.Product.ID.Eq(id)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return relatedRowToProduct(row)
}

func (r *repository) FindByIDs(ctx context.Context, ids []uuid.UUID) (product.Products, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.find_by_ids")).
		Joins(q.Product.Status, q.Product.Category).
		Preload(q.Product.Images.On(q.ProductImage.DeletedAt.IsNull()).Order(q.ProductImage.ProductID, q.ProductImage.DisplaySort)).
		Where(daoexpr.EqAny(q.Product.ID, ids)).
		Order(q.Product.ID).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return relatedRowsToProducts(rows)
}

func (r *repository) LockByID(ctx context.Context, id uuid.UUID) (*product.Product, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.lock_by_id")).
		Select(q.Product.ID).
		Where(q.Product.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return nil, xerrors.Wrap(apperror.ErrNotFound, productNotFoundMessage)
	}

	return r.FindByID(ctx, id)
}

func (r *repository) LockByIDs(ctx context.Context, ids []uuid.UUID) (product.Products, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.lock_by_ids")).
		Select(q.Product.ID).
		Where(daoexpr.EqAny(q.Product.ID, ids)).
		Order(q.Product.ID).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	lockedIDs := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		lockedIDs[i] = row.ID
	}

	return r.FindByIDs(ctx, lockedIDs)
}

func (r *repository) UpdateStock(ctx context.Context, p *product.Product) (int, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	quantity, err := safecast.IntToInt32(p.Quantity())
	if err != nil {
		return 0, xerrors.Wrap(err, "invalid product quantity")
	}
	currentVersion, err := safecast.IntToInt32(p.Version())
	if err != nil {
		return 0, xerrors.Wrap(err, "invalid product version")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	var updated model.Product
	result, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.update_stock")).
		Returning(&updated, "lock_version").
		Where(q.Product.ID.Eq(p.ID()), q.Product.LockVersion.Eq(currentVersion)).
		UpdateSimple(
			q.Product.Quantity.Value(quantity),
			q.Product.LockVersion.Add(1),
			q.Product.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		// ロックなしで呼ばれた場合の二重防御です。到達しないからと外してはなりません
		// （詳細: docs/spec/domain/product.md の Product.UpdateStock）。
		return 0, xerrors.Wrap(product.ErrVersionConflict, "product was updated by another transaction")
	}

	return int(updated.LockVersion), nil
}

func (r *repository) Create(ctx context.Context, p *product.Product) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	quantity, err := safecast.IntToInt32(p.Quantity())
	if err != nil {
		return xerrors.Wrap(err, "invalid product quantity")
	}
	stockWarningThreshold, err := safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())
	if err != nil {
		return xerrors.Wrap(err, "invalid product stockWarningThreshold")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	err = q.Product.WithContext(driver.WithQueryName(ctx, "product.create")).
		Omit(q.Product.LockVersion, q.Product.UpdatedAt).
		Create(&model.Product{
			ID:                    p.ID(),
			Name:                  p.Name(),
			Description:           p.Description(),
			Price:                 p.Price().Decimal(),
			Quantity:              quantity,
			StockWarningThreshold: stockWarningThreshold,
			StatusID:              p.Status().ID(),
			CategoryID:            p.Category().ID(),
			PublishedAt:           p.PublishedAt(),
			DiscontinuedAt:        p.DiscontinuedAt(),
			CreatedAt:             p.CreatedAt(),
		})
	if err != nil {
		return pgerror.NormalizeError(err)
	}

	return r.insertImages(ctx, p)
}

func (r *repository) Update(ctx context.Context, p *product.Product) (int, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	quantity, err := safecast.IntToInt32(p.Quantity())
	if err != nil {
		return 0, xerrors.Wrap(err, "invalid product quantity")
	}
	stockWarningThreshold, err := safecast.IntPtrToInt32Ptr(p.StockWarningThreshold())
	if err != nil {
		return 0, xerrors.Wrap(err, "invalid product stockWarningThreshold")
	}
	currentVersion, err := safecast.IntToInt32(p.Version())
	if err != nil {
		return 0, xerrors.Wrap(err, "invalid product version")
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	var updated model.Product
	result, err := q.Product.WithContext(driver.WithQueryName(ctx, "product.update")).
		Returning(&updated, "lock_version").
		Where(q.Product.ID.Eq(p.ID()), q.Product.LockVersion.Eq(currentVersion)).
		UpdateSimple(
			q.Product.Name.Value(p.Name()),
			daoexpr.ValueOrNull(q.Product.Description, p.Description()),
			q.Product.Price.Value(p.Price().Decimal()),
			q.Product.Quantity.Value(quantity),
			daoexpr.ValueOrNull(q.Product.StockWarningThreshold, stockWarningThreshold),
			q.Product.StatusID.Value(p.Status().ID()),
			q.Product.CategoryID.Value(p.Category().ID()),
			daoexpr.ValueOrNull(q.Product.PublishedAt, p.PublishedAt()),
			daoexpr.ValueOrNull(q.Product.DiscontinuedAt, p.DiscontinuedAt()),
			q.Product.LockVersion.Add(1),
			q.Product.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	if result.RowsAffected == 0 {
		// 対象行なしはリトライ対象と混同してはなりません
		// （詳細: docs/spec/domain/product.md の Product.Update）。
		return 0, xerrors.Wrap(product.ErrVersionConflict, "product was updated by another transaction")
	}

	if err = r.syncImages(ctx, p); err != nil {
		return 0, err
	}

	return int(updated.LockVersion), nil
}

func (r *repository) Count(ctx context.Context) (product.Counts, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	var counts productCounts
	q := query.Use(driver.Gorm(ctx, r.db))
	err := q.Product.WithContext(driver.WithQueryName(ctx, "product.count")).
		Select(q.Product.ID.Count().As("total_count"), q.Product.PublishedAt.Count().As("published_count")).
		Scan(&counts)
	if err != nil {
		return product.Counts{}, pgerror.NormalizeError(err)
	}

	return product.Counts{Total: counts.TotalCount, Published: counts.PublishedCount}, nil
}

// insertImages は、p が保持する画像を登録します。
func (r *repository) insertImages(ctx context.Context, p *product.Product) error {
	rows, err := toImageRows(p)
	if err != nil || len(rows) == 0 {
		return err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.create_images")).
		Omit(q.ProductImage.DeletedAt, q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
		Create(rows...))
}

// syncImages は、商品が現在参照している画像を p が保持する集合へ一致させます。
// 集合から外れた行を論理削除してから、まだ無い行を登録します。生存行の (product_id, display_sort) は部分
// UNIQUE インデックスが一意に保つため、この順序でなければ表示順を使い回した登録が 23505 で失敗します。
func (r *repository) syncImages(ctx context.Context, p *product.Product) error {
	rows, err := toImageRows(p)
	if err != nil {
		return err
	}
	if err = r.removeImagesExcept(ctx, p.ID(), rows); err != nil || len(rows) == 0 {
		return err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.create_images_if_absent")).
		Clauses(clause.OnConflict{OnConstraint: "product_images_id_primary", DoNothing: true}).
		Omit(q.ProductImage.DeletedAt, q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
		Create(rows...))
}

func (r *repository) removeImagesExcept(ctx context.Context, id uuid.UUID, kept []*model.ProductImage) error {
	keptIDs := make([]uuid.UUID, len(kept))
	for i, img := range kept {
		keptIDs[i] = img.ID
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	if len(keptIDs) > 0 {
		_, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.remove_images")).
			Where(q.ProductImage.ProductID.Eq(id), q.ProductImage.DeletedAt.IsNull(), q.ProductImage.ID.NotIn(keptIDs...)).
			UpdateSimple(
				q.ProductImage.DeletedAt.SetCol(field.NewTime("", "").Now()),
				q.ProductImage.UpdatedAt.SetCol(field.NewTime("", "").Now()),
			)
		return pgerror.NormalizeError(err)
	}

	_, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.remove_images")).
		Where(q.ProductImage.ProductID.Eq(id), q.ProductImage.DeletedAt.IsNull()).
		UpdateSimple(
			q.ProductImage.DeletedAt.SetCol(field.NewTime("", "").Now()),
			q.ProductImage.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	return pgerror.NormalizeError(err)
}

func toImageRows(p *product.Product) ([]*model.ProductImage, error) {
	images := p.Images()
	rows := make([]*model.ProductImage, len(images))
	for i, img := range images {
		displaySort, err := safecast.IntToInt16(img.DisplaySort())
		if err != nil {
			return nil, xerrors.Wrap(err, "invalid product image displaySort")
		}
		rows[i] = &model.ProductImage{ID: img.ID(), ProductID: p.ID(), ImagePath: img.ImagePath(), DisplaySort: displaySort}
	}
	return rows, nil
}

// findImagesByProductIDs は、商品 ID ごとの画像を表示順の昇順で返します。
// 置き換えで論理削除された画像は含みません。
func (r *repository) findImagesByProductIDs(
	ctx context.Context, ids []uuid.UUID,
) (map[uuid.UUID][]product.Image, error) {
	images := make(map[uuid.UUID][]product.Image, len(ids))
	if len(ids) == 0 {
		return images, nil
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.find_images")).
		Where(q.ProductImage.ProductID.In(ids...), q.ProductImage.DeletedAt.IsNull()).
		Order(q.ProductImage.ProductID, q.ProductImage.DisplaySort).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	// 商品 ID を第1ソートキーにして、同じ商品の画像を1つの連続した区間にまとめます。
	for start := 0; start < len(rows); {
		productID := rows[start].ProductID
		end := start + 1
		for end < len(rows) && rows[end].ProductID == productID {
			end++
		}
		productImages := make([]product.Image, end-start)
		for i, img := range rows[start:end] {
			productImages[i] = rowToProductImage(img)
		}
		images[productID] = productImages
		start = end
	}

	return images, nil
}

// buildProducts は、商品行の集合を画像込みのドメインエンティティ列へ変換します。
// 画像は行数によらず 1 度の問い合わせでまとめて取得します。
func (r *repository) buildProducts(ctx context.Context, rows []productRow) (product.Products, error) {
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	imagesByProductID, err := r.findImagesByProductIDs(ctx, ids)
	if err != nil {
		return nil, err
	}

	products := make(product.Products, len(rows))
	for i, row := range rows {
		p, perr := rowToProduct(row, imagesByProductID[row.ID])
		if perr != nil {
			return nil, perr
		}
		products[i] = p
	}

	return products, nil
}

func relatedRowsToProducts(rows []*model.Product) (product.Products, error) {
	products := make(product.Products, len(rows))
	for i, row := range rows {
		p, err := relatedRowToProduct(row)
		if err != nil {
			return nil, err
		}
		products[i] = p
	}
	return products, nil
}

func relatedRowToProduct(row *model.Product) (*product.Product, error) {
	if row.Status == nil || row.Category == nil {
		return nil, xerrors.Wrap(apperror.ErrInternal, "required product reference master is missing")
	}
	images := make([]product.Image, len(row.Images))
	for i, img := range row.Images {
		images[i] = rowToProductImage(img)
	}
	return rowToProduct(productRow{
		Product: *row, StatusName: row.Status.Name, CategoryName: row.Category.Name,
	}, images)
}

func rowToProductImage(img *model.ProductImage) product.Image {
	return product.NewImage(img.ID, product.ImageAttributes{
		ImagePath: img.ImagePath, DisplaySort: int(img.DisplaySort),
	})
}

// rowToProduct は、商品行（マスタ JOIN 込み）と画像をドメインエンティティへ変換します。
func rowToProduct(row productRow, images []product.Image) (*product.Product, error) {
	price, err := money.NewPrice(row.Price)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	status, err := product.NewStatusRef(row.StatusID, row.StatusName)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	category, err := product.NewCategoryRef(row.CategoryID, row.CategoryName)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	entity, err := product.Reconstruct(row.ID, product.Attributes{
		Name:                  row.Name,
		Description:           row.Description,
		Price:                 price,
		Quantity:              int(row.Quantity),
		StockWarningThreshold: ptr.Map(row.StockWarningThreshold, func(v int32) int { return int(v) }),
		Status:                status,
		Category:              category,
		PublishedAt:           row.PublishedAt,
		DiscontinuedAt:        row.DiscontinuedAt,
		Images:                images,
	}, int(row.LockVersion), row.CreatedAt)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}
