// Package pgsearch は、条件の有無で形が変わる商品検索を GORM Gen で書いた試作です。
package pgsearch

import (
	"context"
	"time"

	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

type (
	// Filter は、一覧と件数が共有する母集団です。
	Filter struct {
		product.SearchFilter

		// Published が真なら、公開済みの商品だけを対象とし、一覧を公開日時で並べます。偽なら登録日時で並べます。
		Published bool
	}

	// Page は、一覧の向きと位置です。AfterAt と AfterID は、先頭ページでは両方とも nil です。
	Page struct {
		Ascending bool
		AfterAt   *time.Time
		AfterID   *uuid.UUID
		Limit     int
	}
)

// List は、f に一致する商品を、日時と ID の順で p.Limit 件まで返します。
func List(ctx context.Context, db *gorm.DB, f Filter, p Page) ([]*model.Product, error) {
	q := query.Use(db)
	rows, err := q.Product.WithContext(ctx).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(conditions(q, f)...).
		Where(after(q, f.Published, p)...).
		Order(order(q, f.Published, p.Ascending)...).
		Limit(p.Limit).
		Find()
	return rows, xerrors.Wrap(err, "failed to list products")
}

// Count は、f に一致する商品の件数を返します。
func Count(ctx context.Context, db *gorm.DB, f Filter) (int64, error) {
	q := query.Use(db)
	n, err := q.Product.WithContext(ctx).
		Join(q.ProductStatus, q.Product.StatusID.EqCol(q.ProductStatus.ID)).
		Join(q.ProductCategory, q.Product.CategoryID.EqCol(q.ProductCategory.ID)).
		Where(conditions(q, f)...).
		Count()
	return n, xerrors.Wrap(err, "failed to count products")
}

func conditions(q *query.Query, f Filter) []gen.Condition {
	var out []gen.Condition
	if f.Published {
		out = append(out, q.Product.PublishedAt.IsNotNull())
	}
	if f.CategoryID != nil {
		out = append(out, q.Product.CategoryID.Eq(*f.CategoryID))
	}
	if f.StatusID != nil {
		out = append(out, q.Product.StatusID.Eq(*f.StatusID))
	}
	if len(f.CategoryCodes) > 0 {
		out = append(out, q.ProductCategory.Code.In(f.CategoryCodes...))
	}
	if len(f.StatusCodes) > 0 {
		out = append(out, q.ProductStatus.Code.In(f.StatusCodes...))
	}
	if f.MinPrice != nil {
		out = append(out, q.Product.Price.Gte(f.MinPrice.Decimal()))
	}
	if f.MaxPrice != nil {
		out = append(out, q.Product.Price.Lte(f.MaxPrice.Decimal()))
	}
	if f.MinQuantity != nil {
		out = append(out, q.Product.Quantity.Gte(*f.MinQuantity))
	}
	if f.MaxQuantity != nil {
		out = append(out, q.Product.Quantity.Lte(*f.MaxQuantity))
	}
	if f.Discontinued != nil {
		if *f.Discontinued {
			out = append(out, q.Product.DiscontinuedAt.IsNotNull())
		} else {
			out = append(out, q.Product.DiscontinuedAt.IsNull())
		}
	}
	if f.Keyword != nil {
		out = append(out, field.Or(
			field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.RawExpr(), pattern(*f.Keyword)),
			field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Description.RawExpr(), pattern(*f.Keyword)),
		))
	}
	return out
}

// pattern は、keyword を含む文字列に一致する ILIKE の型を返します。keyword の中の % と _ は、今の検索と同じく、任意の文字に一致します。
func pattern(keyword string) string { return "%" + keyword + "%" }

func after(q *query.Query, published bool, p Page) []gen.Condition {
	var out []gen.Condition
	if p.AfterAt != nil && p.AfterID != nil {
		if published && p.Ascending {
			out = append(out, field.Or(
				q.Product.PublishedAt.Gt(*p.AfterAt),
				field.And(q.Product.PublishedAt.Eq(*p.AfterAt), q.Product.ID.Gt(*p.AfterID)),
			))
		} else if published {
			out = append(out, field.Or(
				q.Product.PublishedAt.Lt(*p.AfterAt),
				field.And(q.Product.PublishedAt.Eq(*p.AfterAt), q.Product.ID.Lt(*p.AfterID)),
			))
		} else if p.Ascending {
			out = append(out, field.Or(
				q.Product.CreatedAt.Gt(*p.AfterAt),
				field.And(q.Product.CreatedAt.Eq(*p.AfterAt), q.Product.ID.Gt(*p.AfterID)),
			))
		} else {
			out = append(out, field.Or(
				q.Product.CreatedAt.Lt(*p.AfterAt),
				field.And(q.Product.CreatedAt.Eq(*p.AfterAt), q.Product.ID.Lt(*p.AfterID)),
			))
		}
	}
	return out
}

func order(q *query.Query, published, ascending bool) []field.Expr {
	var out []field.Expr
	if published && ascending {
		out = append(out, q.Product.PublishedAt, q.Product.ID)
	} else if published {
		out = append(out, q.Product.PublishedAt.Desc(), q.Product.ID.Desc())
	} else if ascending {
		out = append(out, q.Product.CreatedAt, q.Product.ID)
	} else {
		out = append(out, q.Product.CreatedAt.Desc(), q.Product.ID.Desc())
	}
	return out
}
