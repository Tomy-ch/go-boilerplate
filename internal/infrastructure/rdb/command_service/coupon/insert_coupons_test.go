package coupon

import (
	"context"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/decimal"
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
	usersPerInsert   = 1_000
	isolatedDeadline = 30 * time.Second

	// 生成したモデルには、システムの列の cmin が無い。
	countStatementsSQL = "SELECT COUNT(*) AS coupons, COUNT(DISTINCT cmin::text) AS statements FROM coupons WHERE id = ANY($1)"
)

// couponRow は、coupons の行のうち、発行のときに書く列です。
type couponRow struct {
	UserID            uuid.UUID
	DiscountKind      int
	DiscountValue     decimal.Decimal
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
	rows := make([]*model.User, users)
	for i := range rows {
		id, err := uuid.New()
		require.NoError(t, err)
		e.userIDs = append(e.userIDs, id)
		rows[i] = &model.User{
			ID: id, FirstName: "Bulk", LastName: "Recipient", Email: "bulk-" + id.String() + "@example.com",
			Phone: "0000000000", PrefectureID: parseID(t, seedPrefecture), City: "City", Street: "Street", PostalCode: "000-0000",
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
	defer cancel()
	q := query.Use(driver.Gorm(ctx, e.outside))
	for chunk := range slices.Chunk(rows, usersPerInsert) {
		require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "test.insert_users")).
			Omit(q.User.CreatedAt, q.User.UpdatedAt).
			Create(chunk...))
	}

	return e
}

// countCoupons は、クーポンの枚数を返します。ctx にトランザクションがあれば、db に関わらず、その中で数えます。
func countCoupons(ctx context.Context, t *testing.T, db driver.DatabaseDriver) int {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.count_coupons")).Count()
	require.NoError(t, err)

	return int(count)
}

func readCoupon(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.Coupon {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.read_coupon")).Where(q.Coupon.ID.Eq(id)).Take()
	require.NoError(t, err)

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
	before := readCoupon(ctx, t, e.outside, existing.ID())

	coupons, owners := make(domaincoupon.Coupons, users), make(map[uuid.UUID]uuid.UUID, users)
	for i, userID := range e.userIDs {
		coupons[i] = newCoupon(t, flatAttributes(t, userID))
		owners[coupons[i].ID()] = userID
	}
	require.NoError(t, e.txm.Do(ctx, func(txCtx context.Context) error {
		got, err := InsertCoupons(txCtx, e.db, coupons)
		require.NoError(t, err)
		assert.Equal(t, int64(users), got)
		assert.Equal(t, users+1, countCoupons(txCtx, t, e.db))
		assert.Equal(t, 1, countCoupons(ctx, t, e.outside))
		return nil
	}))

	q := query.Use(driver.Gorm(ctx, e.outside))
	rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.list_coupons")).Find()
	require.NoError(t, err)
	paired := 0
	for _, row := range rows {
		if owner, ok := owners[row.ID]; ok && owner == row.UserID {
			paired++
		}
	}
	assert.Equal(t, users, paired)
	assert.Equal(t, users+1, countCoupons(ctx, t, e.outside))
	assert.Equal(t, before, readCoupon(ctx, t, e.outside, existing.ID()))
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
		DiscountValue:     c.Discount().Value(),
		DiscountMaxAmount: c.Discount().MaxAmount(),
		ScopeKind:         c.Scope().Kind().Code(),
		ScopeTargetID:     c.Scope().TargetID(),
		MinPurchaseAmount: c.MinPurchaseAmount(),
		UsableFrom:        c.UsableFrom(),
		ExpiresAt:         c.ExpiresAt(),
		IssuedAt:          c.IssuedAt(),
	}
}

func readCouponRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) couponRow {
	t.Helper()

	row := readCoupon(ctx, t, db, id)
	require.Nil(t, row.UsedAt)

	return couponRow{
		UserID:            row.UserID,
		DiscountKind:      int(row.DiscountKind),
		DiscountValue:     row.DiscountValue,
		DiscountMaxAmount: row.DiscountMaxAmount,
		ScopeKind:         int(row.ScopeKind),
		ScopeTargetID:     row.ScopeTargetID,
		MinPurchaseAmount: row.MinPurchaseAmount,
		UsableFrom:        ptr.Map(row.UsableFrom, time.Time.UTC),
		ExpiresAt:         row.ExpiresAt.UTC(),
		IssuedAt:          row.IssuedAt.UTC(),
	}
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
					assert.Equal(t, toCouponRow(c), readCouponRow(ctx, t, testDB, c.ID()))
				}
			})
		})

		t.Run("同じトランザクションで登録した、まだ確定していない利用者へも発行する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID, err := uuid.New()
				require.NoError(t, err)
				insertUser(ctx, t, testDB, userID, false)
				want := newCoupon(t, flatAttributes(t, userID))

				got, err := InsertCoupons(ctx, testDB, domaincoupon.Coupons{want})

				require.NoError(t, err)
				assert.Equal(t, int64(1), got)
				assert.Equal(t, toCouponRow(want), readCouponRow(ctx, t, testDB, want.ID()))
			})
		})

		t.Run("行ごとに引数を使うと送れない枚数でも、1 度に書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 11 列 × 6,000 行は、1 文で送れる引数の上限（65,535 個）を超える。
				const count = 6000
				userID, err := uuid.New()
				require.NoError(t, err)
				insertUser(ctx, t, testDB, userID, false)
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
				var inserted struct{ Coupons, Statements int }
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.count_statements"), testDB).
					Raw(countStatementsSQL, ids).Scan(&inserted).Error)
				assert.Equal(t, count, inserted.Coupons)
				assert.Equal(t, 1, inserted.Statements)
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
			before := readCoupon(ctx, t, e.outside, existing.ID())
			again, err := domaincoupon.New(existing.ID(), flatAttributes(t, e.userIDs[1]))
			require.NoError(t, err)

			got, err := InsertCoupons(ctx, e.db, domaincoupon.Coupons{newCoupon(t, flatAttributes(t, e.userIDs[1])), again})

			require.ErrorIs(t, err, apperror.ErrConflict)
			assert.Zero(t, got)
			assert.Equal(t, before, readCoupon(ctx, t, e.outside, existing.ID()))
			assert.Equal(t, 1, countCoupons(ctx, t, e.outside))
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
