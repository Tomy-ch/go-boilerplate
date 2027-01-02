package product

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
)

type searchPage struct {
	ascending bool
	afterAt   *time.Time
	afterID   *uuid.UUID
}

func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}

func productConditions(q *query.Query, f product.SearchFilter) []gen.Condition {
	var out []gen.Condition
	if f.CategoryID != nil {
		out = append(out, q.Product.CategoryID.Eq(*f.CategoryID))
	}
	if f.StatusID != nil {
		out = append(out, q.Product.StatusID.Eq(*f.StatusID))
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
			field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Name.RawExpr(), "%"+*f.Keyword+"%"),
			field.NewUnsafeFieldRaw("? ILIKE ?", q.Product.Description.RawExpr(), "%"+*f.Keyword+"%"),
		))
	}
	return out
}

func categoryCodeConditions(q *query.Query, ctx context.Context, codes []int16) []gen.Condition {
	var out []gen.Condition
	if len(codes) > 0 {
		out = append(out, gen.Exists(q.ProductCategory.WithContext(ctx).
			Where(q.ProductCategory.ID.EqCol(q.Product.CategoryID), q.ProductCategory.Code.In(codes...))))
	}
	return out
}

func statusCodeConditions(q *query.Query, ctx context.Context, codes []int16) []gen.Condition {
	var out []gen.Condition
	if len(codes) > 0 {
		out = append(out, gen.Exists(q.ProductStatus.WithContext(ctx).
			Where(q.ProductStatus.ID.EqCol(q.Product.StatusID), q.ProductStatus.Code.In(codes...))))
	}
	return out
}

// afterPublished は、境目の日時と ID が両方あるとき、公開日時の並びで続きのページに入る商品の条件を返します。
// この条件は、公開日の無い商品を除きます。
// 日時の範囲を単独の条件にするのは、1 回の索引の走査の範囲にできるようにするためです。
func afterPublished(q *query.Query, p searchPage) []gen.Condition {
	var out []gen.Condition
	if p.afterAt != nil && p.afterID != nil {
		if p.ascending {
			out = append(out,
				q.Product.PublishedAt.Gte(*p.afterAt),
				field.Or(q.Product.PublishedAt.Gt(*p.afterAt), q.Product.ID.Gt(*p.afterID)),
			)
		} else {
			out = append(out,
				q.Product.PublishedAt.Lte(*p.afterAt),
				field.Or(q.Product.PublishedAt.Lt(*p.afterAt), q.Product.ID.Lt(*p.afterID)),
			)
		}
	}
	return out
}

// afterCreated は、境目の日時と ID が両方あるとき、登録日時の並びで続きのページに入る商品の条件を返します。
// 条件の形の理由は afterPublished と同じです。
func afterCreated(q *query.Query, p searchPage) []gen.Condition {
	var out []gen.Condition
	if p.afterAt != nil && p.afterID != nil {
		if p.ascending {
			out = append(out,
				q.Product.CreatedAt.Gte(*p.afterAt),
				field.Or(q.Product.CreatedAt.Gt(*p.afterAt), q.Product.ID.Gt(*p.afterID)),
			)
		} else {
			out = append(out,
				q.Product.CreatedAt.Lte(*p.afterAt),
				field.Or(q.Product.CreatedAt.Lt(*p.afterAt), q.Product.ID.Lt(*p.afterID)),
			)
		}
	}
	return out
}

func publishedOrder(q *query.Query, ascending bool) []field.Expr {
	var out []field.Expr
	if ascending {
		out = append(out, q.Product.PublishedAt, q.Product.ID)
	} else {
		out = append(out, q.Product.PublishedAt.Desc(), q.Product.ID.Desc())
	}
	return out
}

func createdOrder(q *query.Query, ascending bool) []field.Expr {
	var out []field.Expr
	if ascending {
		out = append(out, q.Product.CreatedAt, q.Product.ID)
	} else {
		out = append(out, q.Product.CreatedAt.Desc(), q.Product.ID.Desc())
	}
	return out
}
