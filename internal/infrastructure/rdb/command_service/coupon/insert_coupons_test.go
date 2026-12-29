package coupon

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/tx"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	seedAliceUserID = "0b393ac1-b8a2-4f69-8972-de680aeb0a95"
	seedBobUserID   = "090f5b51-37ac-4413-b326-1709ae4661f4"
	seedCategoryID  = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"

	manyUsers        = 10_000
	isolatedDeadline = 30 * time.Second
)

// couponRow は、coupons の行のうち、発行のときに書く列です。
type couponRow struct {
	UserID            uuid.UUID
	DiscountKind      int
	DiscountValue     string
	DiscountMaxAmount *int64
	ScopeKind         int
	ScopeTargetID     *uuid.UUID
	MinPurchaseAmount *int64
	UsableFrom        *time.Time
	ExpiresAt         time.Time
	IssuedAt          time.Time
}

type isolatedCoupons struct {
	db  driver.DatabaseDriver
	txm tx.Manager
	// outside は、db とは別の接続です。
	outside driver.DatabaseDriver
	userIDs []uuid.UUID
}

func ignoreStatements(testkit.StatementRecord) {
	// 送った文を見ない試験で使う。
}

func newIsolatedCoupons(
	t *testing.T, users int, observe func(testkit.StatementRecord), edits ...func(*config.Loader),
) isolatedCoupons {
	t.Helper()

	schema := testkit.NewIsolatedSchema(t, "users", "coupons")
	logger := logging.NewTestLogger(t)
	e := isolatedCoupons{db: schema.Open(t, logger, observe, edits...), outside: schema.Open(t, logger, ignoreStatements)}
	e.txm = driver.NewTransactionManager(
		e.db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logger, system.NewSleeper(),
	)
	for range users {
		id, err := uuid.New()
		require.NoError(t, err)
		e.userIDs = append(e.userIDs, id)
	}
	ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
	defer cancel()
	_, err := e.outside.Exec(ctx, "INSERT INTO users "+
		"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code) "+
		"SELECT id, 'Bulk', 'Recipient', 'bulk-' || id || '@example.com', '0000000000', $2, 'City', 'Street', '000-0000' "+
		"FROM UNNEST($1::uuid[]) AS u (id)", e.userIDs, seedPrefecture)
	require.NoError(t, err)

	return e
}

func (e isolatedCoupons) countCoupons(ctx context.Context, t *testing.T, db driver.DBTX) int {
	t.Helper()
	var count int
	require.NoError(t, db.QueryRow(ctx, "SELECT COUNT(*) FROM coupons").Scan(&count))

	return count
}

func (e isolatedCoupons) couponJSON(ctx context.Context, t *testing.T, id uuid.UUID) string {
	t.Helper()
	var row string
	require.NoError(t, e.outside.QueryRow(ctx, "SELECT to_jsonb(c)::text FROM coupons AS c WHERE id = $1", id).Scan(&row))

	return row
}

func requireInsertedPerUser(t *testing.T, users int) {
	t.Helper()

	e := newIsolatedCoupons(t, users, ignoreStatements)
	ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
	defer cancel()
	existing := newCoupon(t, flatAttributes(t, e.userIDs[0]))
	_, err := InsertCoupons(ctx, e.db, domaincoupon.Coupons{existing})
	require.NoError(t, err)
	before := e.couponJSON(ctx, t, existing.ID())

	coupons, ids := make(domaincoupon.Coupons, users), make([]uuid.UUID, users)
	for i, userID := range e.userIDs {
		coupons[i] = newCoupon(t, flatAttributes(t, userID))
		ids[i] = coupons[i].ID()
	}
	require.NoError(t, e.txm.Do(ctx, func(txCtx context.Context) error {
		got, err := InsertCoupons(txCtx, e.db, coupons)
		require.NoError(t, err)
		assert.Equal(t, int64(users), got)
		assert.Equal(t, users+1, e.countCoupons(txCtx, t, driver.New(txCtx, e.db)))
		assert.Equal(t, 1, e.countCoupons(ctx, t, e.outside))
		return nil
	}))

	var paired int
	require.NoError(t, e.outside.QueryRow(ctx,
		"SELECT COUNT(*) FROM coupons JOIN UNNEST($1::uuid[], $2::uuid[]) AS w (id, user_id) USING (id, user_id)", ids, e.userIDs,
	).Scan(&paired))
	assert.Equal(t, users, paired)
	assert.Equal(t, users+1, e.countCoupons(ctx, t, e.outside))
	assert.Equal(t, before, e.couponJSON(ctx, t, existing.ID()))
}

func parseID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)

	return id
}

func newCoupon(t *testing.T, attrs domaincoupon.Attributes) *domaincoupon.Coupon {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	c, err := domaincoupon.New(id, attrs)
	require.NoError(t, err)

	return c
}

// flatAttributes は、条件を持たない定額のクーポンの属性です。
func flatAttributes(t *testing.T, userID uuid.UUID) domaincoupon.Attributes {
	t.Helper()
	discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimaltestkit.MustParse(t, "500"))
	require.NoError(t, err)
	issuedAt := time.Now().UTC().Truncate(time.Microsecond)

	return domaincoupon.Attributes{
		UserID:    userID,
		Discount:  discount,
		Scope:     domaincoupon.NewAllScope(),
		ExpiresAt: issuedAt.Add(24 * time.Hour),
		IssuedAt:  issuedAt,
	}
}

func toCouponRow(c *domaincoupon.Coupon) couponRow {
	return couponRow{
		UserID:            c.UserID(),
		DiscountKind:      c.Discount().Kind().Code(),
		DiscountValue:     c.Discount().Value().String(),
		DiscountMaxAmount: c.Discount().MaxAmount(),
		ScopeKind:         c.Scope().Kind().Code(),
		ScopeTargetID:     c.Scope().TargetID(),
		MinPurchaseAmount: c.MinPurchaseAmount(),
		UsableFrom:        c.UsableFrom(),
		ExpiresAt:         c.ExpiresAt(),
		IssuedAt:          c.IssuedAt(),
	}
}

func readCouponRow(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) couponRow {
	t.Helper()
	var r couponRow
	require.NoError(t, db.QueryRow(ctx,
		"SELECT user_id, discount_kind, discount_value::text, discount_max_amount, scope_kind, scope_target_id, "+
			"min_purchase_amount, usable_from, expires_at, issued_at FROM coupons WHERE id = $1 AND used_at IS NULL", id,
	).Scan(
		&r.UserID, &r.DiscountKind, &r.DiscountValue, &r.DiscountMaxAmount, &r.ScopeKind, &r.ScopeTargetID,
		&r.MinPurchaseAmount, &r.UsableFrom, &r.ExpiresAt, &r.IssuedAt,
	))
	r.UsableFrom = ptr.Map(r.UsableFrom, time.Time.UTC)
	r.ExpiresAt, r.IssuedAt = r.ExpiresAt.UTC(), r.IssuedAt.UTC()

	return r
}

func TestInsertCoupons(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の違うクーポンを混ぜて渡しても、それぞれの値のまま書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				plain := flatAttributes(t, parseID(t, seedAliceUserID))

				conditional := flatAttributes(t, parseID(t, seedBobUserID))
				discount, err := domaincoupon.NewRateDiscount(decimaltestkit.MustParse(t, "0.15"))
				require.NoError(t, err)
				conditional.Discount, err = discount.WithMaxAmount(2000)
				require.NoError(t, err)
				conditional.Scope, err = domaincoupon.NewCategoryScope(parseID(t, seedCategoryID))
				require.NoError(t, err)
				minPurchase, usableFrom := int64(5000), conditional.IssuedAt.Add(time.Hour)
				conditional.MinPurchaseAmount, conditional.UsableFrom = &minPurchase, &usableFrom
				conditional.ExpiresAt = conditional.IssuedAt.Add(48 * time.Hour)

				later := flatAttributes(t, parseID(t, seedAliceUserID))
				later.Discount = discount
				later.IssuedAt = later.IssuedAt.Add(time.Minute)
				later.ExpiresAt = later.IssuedAt.Add(72 * time.Hour)

				coupons := domaincoupon.Coupons{newCoupon(t, plain), newCoupon(t, conditional), newCoupon(t, later)}

				got, err := InsertCoupons(ctx, testDB, coupons)

				require.NoError(t, err)
				assert.Equal(t, int64(3), got)
				for _, c := range coupons {
					assert.Equal(t, toCouponRow(c), readCouponRow(ctx, t, driver.New(ctx, testDB), c.ID()))
				}
			})
		})

		t.Run("同じトランザクションで登録した、まだ確定していない利用者へも発行する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				userID, err := uuid.New()
				require.NoError(t, err)
				insertUser(ctx, t, drv, userID, false)
				want := newCoupon(t, flatAttributes(t, userID))

				got, err := InsertCoupons(ctx, testDB, domaincoupon.Coupons{want})

				require.NoError(t, err)
				assert.Equal(t, int64(1), got)
				assert.Equal(t, toCouponRow(want), readCouponRow(ctx, t, drv, want.ID()))
			})
		})

		t.Run("行ごとに引数を使うと送れない枚数でも、1 度に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 11 列 × 6,000 行は、1 文で送れる引数の上限（65,535 個）を超える。
				const count = 6000
				drv := driver.New(ctx, testDB)
				userID, err := uuid.New()
				require.NoError(t, err)
				insertUser(ctx, t, drv, userID, false)
				attrs := flatAttributes(t, userID)
				coupons := make(domaincoupon.Coupons, count)
				ids := make([]uuid.UUID, count)
				for i := range coupons {
					coupons[i] = newCoupon(t, attrs)
					ids[i] = coupons[i].ID()
				}

				got, err := InsertCoupons(ctx, testDB, coupons)

				require.NoError(t, err)
				assert.Equal(t, int64(count), got)
				// cmin は、同じトランザクションの中で行を入れた文の番号なので、2 つ以上の文に分けると値も分かれる。
				// 利用者はまだ確定していないため、別のトランザクションからは登録できない。
				var rows, statements int
				require.NoError(t, drv.QueryRow(ctx,
					"SELECT COUNT(*), COUNT(DISTINCT cmin::text) FROM coupons WHERE id = ANY($1)", ids).Scan(&rows, &statements))
				assert.Equal(t, count, rows)
				assert.Equal(t, 1, statements)
			})
		})

		t.Run("3人へ1枚ずつ登録し、組を保ち、確定するまで外から見えず、前からの行を変えない", func(t *testing.T) {
			t.Parallel()
			requireInsertedPerUser(t, 3)
		})

		t.Run("10,000人へ1枚ずつ登録し、組を保ち、確定するまで外から見えず、前からの行を変えない", func(t *testing.T) {
			t.Parallel()
			requireInsertedPerUser(t, manyUsers)
		})

		t.Run("1 枚も無い場合は、SQLを送らずに0を返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := InsertCoupons(ctx, testDB, nil)

			require.NoError(t, err)
			assert.Zero(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない受給者を含む場合、ErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				unknown, err := uuid.New()
				require.NoError(t, err)

				got, err := InsertCoupons(ctx, testDB, domaincoupon.Coupons{
					newCoupon(t, flatAttributes(t, parseID(t, seedAliceUserID))),
					newCoupon(t, flatAttributes(t, unknown)),
				})

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				assert.Zero(t, got)
			})
		})

		t.Run("既にあるIDのクーポンを新しいクーポンに混ぜるとErrConflictを返し、1枚も登録せず前からの行も変えない", func(t *testing.T) {
			t.Parallel()

			e := newIsolatedCoupons(t, 2, ignoreStatements)
			ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
			defer cancel()
			existing := newCoupon(t, flatAttributes(t, e.userIDs[0]))
			_, err := InsertCoupons(ctx, e.db, domaincoupon.Coupons{existing})
			require.NoError(t, err)
			before := e.couponJSON(ctx, t, existing.ID())
			again, err := domaincoupon.New(existing.ID(), flatAttributes(t, e.userIDs[1]))
			require.NoError(t, err)

			got, err := InsertCoupons(ctx, e.db, domaincoupon.Coupons{newCoupon(t, flatAttributes(t, e.userIDs[1])), again})

			require.ErrorIs(t, err, apperror.ErrConflict)
			assert.Zero(t, got)
			assert.Equal(t, before, e.couponJSON(ctx, t, existing.ID()))
			assert.Equal(t, 1, e.countCoupons(ctx, t, e.outside))
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := InsertCoupons(ctx, testDB, domaincoupon.Coupons{
				newCoupon(t, flatAttributes(t, parseID(t, seedAliceUserID))),
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
