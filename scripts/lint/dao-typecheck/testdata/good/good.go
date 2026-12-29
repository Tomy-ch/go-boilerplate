package good

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/model"
	"go-boilerplate/scripts/lint/dao-typecheck/testdata/dao/pg/query"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var claim = func(ctx context.Context, db *gorm.DB, statuses []string) ([]*model.Outbox, error) {
	q := query.Use(db)
	o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
	return o.WithContext(driver.WithQueryName(ctx, "good")).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "SKIP LOCKED"}).
		Select(o.ID, o.MessageID, o.Attempts).
		Where(o.Status.In(statuses...), o.NextAttemptAt.LteCol(field.NewTime("", "").Now()), o.LastError.IsNull()).
		Not(gen.Exists(earlier.WithContext(driver.WithQueryName(ctx, "good")).Select(earlier.ID).Where(
			earlier.OrderingKey.EqCol(o.OrderingKey),
			earlier.OrderingSequence.LtCol(o.OrderingSequence),
			earlier.Status.NotIn("published", "dead"),
		))).
		Order(o.ID, o.CreatedAt.Desc()).Limit(10).Find()
}

var next = func(ctx context.Context, db *gorm.DB, id string) (int64, error) {
	q := query.Use(db)
	row := &model.RealtimeStreamSequence{StreamID: id, LastSequence: 1}
	err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "good")).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "stream_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"last_sequence": q.RealtimeStreamSequence.LastSequence.Add(1),
		}),
	}, clause.Returning{Columns: []clause.Column{{Name: "last_sequence"}}}).Create(row)
	return row.LastSequence, err
}

var change = func(ctx context.Context, db *gorm.DB, id uuid.UUID, version int32, price decimal.Decimal, at time.Time) (int64, error) {
	q := query.Use(db)
	res, err := q.Product.WithContext(driver.WithQueryName(ctx, "good")).
		Where(q.Product.ID.Eq(id), q.Product.LockVersion.Eq(version), q.Product.Price.Gte(price)).
		UpdateSimple(
			q.Product.Price.Value(price), q.Product.LockVersion.Add(1),
			q.Product.PublishedAt.Value(at), q.Product.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, res.Error
}

var upsert = func(ctx context.Context, db *gorm.DB, item *model.CartItem) error {
	q := query.Use(db)
	return q.CartItem.WithContext(driver.WithQueryName(ctx, "good")).Clauses(clause.OnConflict{
		OnConstraint: "cart_items_cart_id_product_id_unique",
		DoUpdates: clause.Assignments(map[string]any{
			"quantity":        clause.Column{Table: "excluded", Name: "quantity"},
			"last_seen_price": item.LastSeenPrice,
			"updated_at":      field.NewTime("", "").Now(),
		}),
	}, clause.Returning{Columns: []clause.Column{}}).Create(item)
}

var once = func(ctx context.Context, db *gorm.DB, key *model.IdempotencyKey) error {
	q := query.Use(db)
	return q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "good")).Clauses(clause.OnConflict{
		OnConstraint: "idempotency_keys_scope_key_unique", DoNothing: true,
	}).Create(key)
}

var self = func(ctx context.Context, db *gorm.DB) ([]*model.Product, error) {
	q := query.Use(db)
	p := q.Product.As("p")
	return q.Product.WithContext(driver.WithQueryName(ctx, "good")).Join(p, p.ID.EqCol(q.Product.ID)).Where(q.Product.LockVersion.EqCol(p.LockVersion.Add(1))).Find()
}

var joined = func(ctx context.Context, db *gorm.DB) ([]*model.Product, error) {
	q := query.Use(db)
	return q.Product.WithContext(driver.WithQueryName(ctx, "good")).Omit(q.Product.Description).
		Join(q.ProductImage, q.ProductImage.ProductID.EqCol(q.Product.ID)).Order(q.Product.Name.Asc()).Find()
}
