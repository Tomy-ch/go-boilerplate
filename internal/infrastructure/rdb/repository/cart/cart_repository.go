// Package cart は、カートリポジトリ（cart.Repository）の RDB 実装を提供します。
package cart

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/cart"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

type repository struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、cart.Repository の RDB 実装を生成して返します。
func New(
	db driver.DatabaseDriver,
	tf observability.TracerFactory,
) cart.Repository {
	return &repository{
		db:     db,
		tracer: tf.Infra(),
	}
}

// FindBySessionToken は、セッショントークンからカートを明細込みで再構築して返します。
// 存在しない場合は NotFound を返します。
func (r *repository) FindBySessionToken(ctx context.Context, token cart.SessionToken) (*cart.Cart, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.find_by_session_token")).
		Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.CartItem.ID)).
		Where(q.Cart.SessionToken.Eq(token.Value())).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToCart(row, row.Items)
}

// FindGuestCartRef は、トークンに対応するカートの ID と有効期限を取得します。
func (r *repository) FindGuestCartRef(ctx context.Context, token cart.SessionToken) (cart.GuestCartRef, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	var rows []struct {
		ID        uuid.UUID `gorm:"column:id"`
		ExpiresAt time.Time `gorm:"column:expires_at"`
	}
	err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.find_guest_cart_ref")).
		Select(q.Cart.ID, q.Cart.ExpiresAt).
		Where(q.Cart.SessionToken.Eq(token.Value())).
		Scan(&rows)
	if err != nil {
		return cart.GuestCartRef{}, pgerror.NormalizeError(err)
	}
	if len(rows) == 0 {
		return cart.GuestCartRef{}, xerrors.Wrap(apperror.ErrNotFound, "cart not found")
	}
	return cart.GuestCartRef{ID: rows[0].ID, ExpiresAt: rows[0].ExpiresAt}, nil
}

// FindByOwnerID は、所有者からカートを明細込みで再構築して返します。
// 存在しない場合は NotFound を返します。
func (r *repository) FindByOwnerID(ctx context.Context, userID uuid.UUID) (*cart.Cart, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.find_by_owner_id")).
		Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.CartItem.ID)).
		Where(q.Cart.UserID.Eq(userID)).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToCart(row, row.Items)
}

// LockByID は、カート行を悲観ロック（FOR UPDATE）して明細込みで再構築して返します。
// 存在しない場合は NotFound を返します。
func (r *repository) LockByID(ctx context.Context, id uuid.UUID) (*cart.Cart, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	row, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.lock_by_id")).
		Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.CartItem.ID)).
		Where(q.Cart.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return rowToCart(row, row.Items)
}

// LockByIDs は、カート行を ID 昇順にまとめて悲観ロック（FOR UPDATE）し、明細込みで再構築して返します。
// 不存在の ID は結果に現れないため、返る件数は引数より少なくなり得ます。
func (r *repository) LockByIDs(ctx context.Context, ids []uuid.UUID) (cart.Carts, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	rows, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.lock_by_ids")).
		Preload(q.Cart.Items.Order(q.CartItem.AddedAt, q.CartItem.ID)).
		Where(q.Cart.ID.In(ids...)).
		Order(q.Cart.ID).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	carts := make(cart.Carts, 0, len(rows))
	for _, row := range rows {
		entity, rerr := rowToCart(row, row.Items)
		if rerr != nil {
			return nil, rerr
		}
		carts = append(carts, entity)
	}
	return carts, nil
}

// CreateOwnerIfAbsent は、所有者のカートが無ければ空のカートを 1 件登録し、確定した行を返します。
// 一意インデックスが単一文の中で裁定するため、既にある場合も一意制約違反を上げず、既存の行が返ります。
// 明細は書きません（作るのは空のカートだけです）。
// 返るカートの行は tx の終わりまでロックされるため、呼び出し側は LockByID を重ねずに更新できます。
func (r *repository) CreateOwnerIfAbsent(ctx context.Context, c *cart.Cart) (*cart.Cart, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	row, err := r.ensureOwnerCartRow(ctx, c)
	if err != nil {
		return nil, err
	}
	return r.reconstruct(ctx, row)
}

// EnsureOwnerCartID は、所有者のカートを確保し、確定した ID を返します。
func (r *repository) EnsureOwnerCartID(ctx context.Context, c *cart.Cart) (uuid.UUID, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	row, err := r.ensureOwnerCartRow(ctx, c)
	if err != nil {
		return uuid.UUID{}, err
	}
	return row.ID, nil
}

func (r *repository) ensureOwnerCartRow(ctx context.Context, c *cart.Cart) (*model.Cart, error) {
	q := query.Use(driver.Gorm(ctx, r.db))
	row := &model.Cart{ID: c.ID(), UserID: c.OwnerID(), ExpiresAt: c.ExpiresAt()}
	err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.create_owner_if_absent")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Clauses(
			clause.OnConflict{
				OnConstraint: "carts_user_id_unique",
				DoUpdates:    clause.Assignments(map[string]any{"user_id": clause.Column{Table: "excluded", Name: "user_id"}}),
			},
			clause.Returning{},
		).
		Create(row)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return row, nil
}

// Create は、カートを明細込みで新規登録します。
// user_id / session_token の一意制約違反は Conflict へ正規化されます。
func (r *repository) Create(ctx context.Context, c *cart.Cart) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.create")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Create(&model.Cart{
			ID:           c.ID(),
			UserID:       c.OwnerID(),
			SessionToken: sessionTokenValue(c),
			ExpiresAt:    c.ExpiresAt(),
		})
	if err != nil {
		return pgerror.NormalizeError(err)
	}

	return r.insertItems(ctx, c)
}

// Update は、カートを明細込みで現在の状態へ一致させます。存在しない場合は NotFound を返します。
//
// 複数の文に分かれるため、呼び出し元は ctx にトランザクションを載せてください
// （internal/infrastructure/rdb/README.md の Centralized Transaction Boundary Management）。
// 境界が無いまま呼ぶと、親行だけが確定した状態が残りえます。
func (r *repository) Update(ctx context.Context, c *cart.Cart) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	result, uerr := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.update")).
		Where(q.Cart.ID.Eq(c.ID())).
		UpdateSimple(
			daoexpr.ValueOrNull(q.Cart.UserID, c.OwnerID()),
			daoexpr.ValueOrNull(q.Cart.SessionToken, sessionTokenValue(c)),
			q.Cart.ExpiresAt.Value(c.ExpiresAt()),
			q.Cart.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	if err := pgerror.NormalizeExecResult(result.RowsAffected, uerr); err != nil {
		return err
	}

	items := c.Items()
	productIDs := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		quantity, cerr := safecast.IntToInt32(item.Quantity())
		if cerr != nil {
			return xerrors.Wrap(cerr, "invalid cart item quantity")
		}
		uerr := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart.upsert_item")).
			Omit(q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
			Clauses(clause.OnConflict{
				OnConstraint: "cart_items_cart_id_product_id_unique",
				DoUpdates: clause.Assignments(map[string]any{
					"quantity":        clause.Column{Table: "excluded", Name: "quantity"},
					"last_seen_price": clause.Column{Table: "excluded", Name: "last_seen_price"},
					"updated_at":      field.NewTime("", "").Now(),
				}),
			}).
			Create(&model.CartItem{
				ID:            item.ID(),
				CartID:        c.ID(),
				ProductID:     item.ProductID(),
				Quantity:      quantity,
				LastSeenPrice: lastSeenPriceValue(item),
				AddedAt:       item.AddedAt(),
			})
		if uerr != nil {
			return pgerror.NormalizeError(uerr)
		}
		productIDs = append(productIDs, item.ProductID())
	}

	if len(productIDs) > 0 {
		_, derr := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart.delete_items_except")).
			Where(q.CartItem.CartID.Eq(c.ID()), q.CartItem.ProductID.NotIn(productIDs...)).
			Delete()
		if derr != nil {
			return pgerror.NormalizeError(derr)
		}
		return nil
	}

	_, derr := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart.delete_items_except")).
		Where(q.CartItem.CartID.Eq(c.ID())).
		Delete()
	if derr != nil {
		return pgerror.NormalizeError(derr)
	}
	return nil
}

// Delete は、カートを明細ごと削除します。存在しない場合もエラーとしません。
func (r *repository) Delete(ctx context.Context, id uuid.UUID) error {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	_, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.delete")).
		Where(q.Cart.ID.Eq(id)).
		Delete()
	if err != nil {
		return pgerror.NormalizeError(err)
	}
	return nil
}

// DeleteExpired は、有効期限を過ぎたカートを最大 limit 件削除し、削除件数を返します。
// 期限の条件は、cart.Cart の IsExpired と同じ意味に保ちます。
func (r *repository) DeleteExpired(ctx context.Context, now time.Time, limit int32) (int, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	if err := checkLimit(ctx, limit); err != nil {
		return 0, err
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	c := q.Cart.As("c")
	result, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart.delete_expired")).
		Where(
			q.Cart.Columns(q.Cart.ID).In(c.WithContext(ctx).
				Select(c.ID).
				Where(c.ExpiresAt.Lt(now)).
				Order(c.ExpiresAt, c.ID).
				Limit(int(limit))),
			q.Cart.ExpiresAt.Lt(now),
		).
		Delete()
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}

	// 削除件数は limit（int32）を超えないため、int への変換で失われる桁はない。
	return int(result.RowsAffected), nil
}

// checkLimit は、負の件数を断ります。GORM は、負の件数では LIMIT を書かないため、期限切れの行をすべて消します。
func checkLimit(ctx context.Context, limit int32) error {
	if limit >= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return pgerror.NormalizeError(err)
	}
	return xerrors.Wrap(apperror.ErrInternal, "limit must not be negative")
}

// reconstruct は、カート行と明細行から集約を再構築します。
func (r *repository) reconstruct(ctx context.Context, row *model.Cart) (*cart.Cart, error) {
	q := query.Use(driver.Gorm(ctx, r.db))
	itemRows, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart.find_items")).
		Where(q.CartItem.CartID.Eq(row.ID)).
		Order(q.CartItem.AddedAt, q.CartItem.ID).
		Find()
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}

	return rowToCart(row, itemRows)
}

func rowToCart(row *model.Cart, itemRows []*model.CartItem) (*cart.Cart, error) {
	items, err := toCartItems(itemRows)
	if err != nil {
		return nil, err
	}

	token, err := toSessionToken(row.SessionToken)
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}

	entity, err := cart.Reconstruct(row.ID, cart.Attributes{
		OwnerID:      row.UserID,
		SessionToken: token,
		Items:        items,
		ExpiresAt:    row.ExpiresAt,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	})
	if err != nil {
		return nil, pgerror.NormalizeReconstructError(err)
	}
	return entity, nil
}

// toCartItems は、明細行を値オブジェクトへ変換します。
func toCartItems(rows []*model.CartItem) ([]cart.CartItem, error) {
	items := make([]cart.CartItem, 0, len(rows))
	for _, row := range rows {
		price, err := toPrice(row.LastSeenPrice)
		if err != nil {
			return nil, pgerror.NormalizeReconstructError(err)
		}

		items = append(items, cart.NewCartItem(row.ID, cart.CartItemAttributes{
			ProductID:     row.ProductID,
			Quantity:      int(row.Quantity),
			AddedAt:       row.AddedAt,
			LastSeenPrice: price,
		}))
	}
	return items, nil
}

// toSessionToken は、列の値をセッショントークンへ変換します。NULL の場合は nil を返します。
func toSessionToken(value *string) (*cart.SessionToken, error) {
	if value == nil {
		return nil, nil //nolint:nilnil // 所有者が確定したカートはトークンを持たない
	}
	token, err := cart.NewSessionToken(*value)
	if err != nil {
		return nil, err
	}
	return &token, nil
}

// toPrice は、列の値を価格へ変換します。NULL の場合は nil を返します。
func toPrice(value *decimal.Decimal) (*money.Price, error) {
	if value == nil {
		return nil, nil //nolint:nilnil // 未提示の価格は NULL で表される
	}
	price, err := money.NewPrice(*value)
	if err != nil {
		return nil, err
	}
	return &price, nil
}

func (r *repository) insertItems(ctx context.Context, c *cart.Cart) error {
	items := c.Items()
	if len(items) == 0 {
		return nil
	}
	rows := make([]*model.CartItem, len(items))
	for i, item := range items {
		quantity, err := safecast.IntToInt32(item.Quantity())
		if err != nil {
			return xerrors.Wrap(err, "invalid cart item quantity")
		}
		rows[i] = &model.CartItem{
			ID:            item.ID(),
			CartID:        c.ID(),
			ProductID:     item.ProductID(),
			Quantity:      quantity,
			LastSeenPrice: lastSeenPriceValue(item),
			AddedAt:       item.AddedAt(),
		}
	}

	q := query.Use(driver.Gorm(ctx, r.db))
	return pgerror.NormalizeError(q.CartItem.WithContext(driver.WithQueryName(ctx, "cart.create_items")).
		Omit(q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
		Create(rows...))
}

// sessionTokenValue は、集約のセッショントークンを列の値へ変換します。
func sessionTokenValue(c *cart.Cart) *string {
	token := c.SessionToken()
	if token == nil {
		return nil
	}
	value := token.Value()
	return &value
}

// lastSeenPriceValue は、明細の提示価格を列の値へ変換します。
func lastSeenPriceValue(item cart.CartItem) *decimal.Decimal {
	price := item.LastSeenPrice()
	if price == nil {
		return nil
	}
	value := price.Decimal()
	return &value
}
