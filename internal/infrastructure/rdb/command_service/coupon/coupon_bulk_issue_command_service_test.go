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
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/rdb/testkit/pgcount"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/coupon/command"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の FK 対象。
const seedPrefecture = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"

var errRollbackForTest = xerrors.New("rollback for test")

// requireBulkIssue は、users 人への一括発行を、取り消す tx と確定する tx で 1 度ずつ行います。
// 往復は、同じ接続で文の準備が済んだ 2 度目だけを数えます。
func requireBulkIssue(t *testing.T, users int, statements []string, counts pgcount.Counts) {
	t.Helper()

	var (
		sent []string
		pids []uint32
	)
	observe := func(r testkit.StatementRecord) {
		sent = append(sent, r.Operation+" "+r.Name)
		pids = append(pids, r.PID)
	}
	counter := pgcount.Start(t)
	e := newIsolatedCoupons(t, users, observe, counter.Route, func(l *config.Loader) {
		l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1
	})
	svc := &commandService{db: e.db, tracer: observability.NewMockInfraLayerTracer(t)}
	params := newBulkIssueParams(t)
	scope, err := domaincoupon.NewProductScope(uuidtestkit.NewTestFromSalt(t, "bulk_issue_product"))
	require.NoError(t, err)
	params.Scope = scope
	ctx, cancel := context.WithTimeout(t.Context(), isolatedDeadline)
	defer cancel()
	issue := func(result error) error {
		return e.txm.Do(ctx, func(txCtx context.Context) error {
			got, err := svc.IssuePromotionalCoupons(txCtx, params)
			require.NoError(t, err)
			assert.Equal(t, command.IssuePromotionalCouponsResult{
				RecipientCount: int64(users), IssuedCouponCount: int64(users),
			}, got)
			assert.Zero(t, countCoupons(ctx, t, e.outside))
			return result
		})
	}

	require.ErrorIs(t, issue(errRollbackForTest), errRollbackForTest)
	assert.Equal(t, slices.Concat([]string{"begin unknown"}, statements, []string{"rollback unknown"}), sent)
	sent = nil
	counter.Reset()
	require.NoError(t, issue(nil))
	gotCounts := counter.Snapshot()

	assert.Equal(t, slices.Concat([]string{"begin unknown"}, statements, []string{"commit unknown"}), sent)
	assert.NotContains(t, pids, uint32(0))
	assert.Len(t, slices.Compact(pids), 1)
	assert.Equal(t, counts, gotCounts)
	scopeKind, err := safecast.IntToInt16(scope.Kind().Code())
	require.NoError(t, err)
	q := query.Use(driver.Gorm(ctx, e.outside))
	var recipients []struct {
		UserID uuid.UUID `gorm:"column:user_id"`
	}
	require.NoError(t, q.Coupon.WithContext(driver.WithQueryName(ctx, "test.list_recipients")).
		Distinct(q.Coupon.UserID).
		Where(q.Coupon.ScopeKind.Eq(scopeKind), q.Coupon.ScopeTargetID.Eq(*scope.TargetID())).
		Scan(&recipients))
	assert.Len(t, recipients, users)
	assert.Equal(t, users, countCoupons(ctx, t, e.outside))
}

// insertUser は、受給者となるユーザーを挿入します。
// deleted が true のときは退会済みとして挿入し、受給者から外れることを確かめられるようにします。
func insertUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, deleted bool) {
	t.Helper()

	user := userfixture.User{ID: id}
	if deleted {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		user.DeletedAt = &now
	}
	userfixture.InsertUser(ctx, t, db, user)
}

// countActiveUsers は、退会していない利用者の数を返します。seed を含む母集団なので、
// 発行結果は必ずこの値との相対で確かめます。
func countActiveUsers(ctx context.Context, t *testing.T, db driver.DatabaseDriver) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.User.WithContext(driver.WithQueryName(ctx, "test.count_active_users")).
		Where(q.User.DeletedAt.IsNull()).
		Count()
	require.NoError(t, err)

	return count
}

// newBulkIssueParams は、既定の発行条件（定率 15% / 全体 / 30 日有効）を組み立てます。
func newBulkIssueParams(t *testing.T) command.IssuePromotionalCouponsParams {
	t.Helper()
	discount, err := domaincoupon.NewRateDiscount(decimaltestkit.MustParse(t, "0.15"))
	require.NoError(t, err)

	// timestamptz はマイクロ秒までしか保たないため、往復で一致させるにはそこへ丸めて渡す。
	issuedAt := time.Now().Truncate(time.Microsecond)

	return command.IssuePromotionalCouponsParams{
		Scope:     domaincoupon.NewAllScope(),
		Discount:  discount,
		ExpiresAt: issuedAt.Add(30 * 24 * time.Hour),
		IssuedAt:  issuedAt,
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したコマンドサービス実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			svc, ok := New(testDB, observability.NewNoopTracerFactory(t)).(*commandService)
			require.True(t, ok)
			assert.Equal(t, testDB, svc.db)
			assert.NotNil(t, svc.tracer)
		})
	})
}

func Test_commandService_IssuePromotionalCoupons(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	svc := &commandService{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	couponsOf := func(ctx context.Context, t *testing.T, userID uuid.UUID) []*model.Coupon {
		t.Helper()

		q := query.Use(driver.Gorm(ctx, testDB))
		rows, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.list_coupons_of_user")).
			Where(q.Coupon.UserID.Eq(userID)).
			Find()
		require.NoError(t, err)

		return rows
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会していない利用者へ1人1枚を発行し件数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := uuidtestkit.NewTestFromSalt(t, "bulk_cs_user_a")
				userB := uuidtestkit.NewTestFromSalt(t, "bulk_cs_user_b")
				insertUser(ctx, t, testDB, userA, false)
				insertUser(ctx, t, testDB, userB, false)

				want := countActiveUsers(ctx, t, testDB)

				got, err := svc.IssuePromotionalCoupons(ctx, newBulkIssueParams(t))

				require.NoError(t, err)
				assert.Equal(t, want, got.RecipientCount)
				assert.Equal(t, want, got.IssuedCouponCount)
				assert.Len(t, couponsOf(ctx, t, userA), 1)
				assert.Len(t, couponsOf(ctx, t, userB), 1)
			})
		})

		t.Run("退会済みの利用者は受給者にならない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				active := uuidtestkit.NewTestFromSalt(t, "bulk_cs_active")
				withdrawn := uuidtestkit.NewTestFromSalt(t, "bulk_cs_withdrawn")
				insertUser(ctx, t, testDB, active, false)
				insertUser(ctx, t, testDB, withdrawn, true)

				want := countActiveUsers(ctx, t, testDB)

				got, err := svc.IssuePromotionalCoupons(ctx, newBulkIssueParams(t))

				require.NoError(t, err)
				assert.Equal(t, want, got.RecipientCount)
				assert.Len(t, couponsOf(ctx, t, active), 1)
				assert.Empty(t, couponsOf(ctx, t, withdrawn))
			})
		})

		t.Run("発行したクーポンは条件を共有しつつ受給者ごとに別のidを持つ", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userA := uuidtestkit.NewTestFromSalt(t, "bulk_cs_shape_a")
				userB := uuidtestkit.NewTestFromSalt(t, "bulk_cs_shape_b")
				insertUser(ctx, t, testDB, userA, false)
				insertUser(ctx, t, testDB, userB, false)

				params := newBulkIssueParams(t)
				discount, err := params.Discount.WithMaxAmount(2000)
				require.NoError(t, err)
				params.Discount = discount
				_, err = svc.IssuePromotionalCoupons(ctx, params)
				require.NoError(t, err)

				ids := make(map[uuid.UUID]struct{})
				for _, userID := range []uuid.UUID{userA, userB} {
					coupons := couponsOf(ctx, t, userID)
					require.Len(t, coupons, 1)
					id := coupons[0].ID
					ids[id] = struct{}{}
					assert.Equal(t, couponRow{
						UserID:            userID,
						DiscountKind:      params.Discount.Kind().Code(),
						DiscountValue:     params.Discount.Value(),
						DiscountMaxAmount: ptr.To(int64(2000)),
						ScopeKind:         params.Scope.Kind().Code(),
						ExpiresAt:         params.ExpiresAt.UTC(),
						IssuedAt:          params.IssuedAt.UTC(),
					}, readCouponRow(ctx, t, testDB, id))
				}
				assert.Len(t, ids, 2)
			})
		})

		t.Run("適用範囲がカテゴリの場合、対象IDを保持して発行する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				user := uuidtestkit.NewTestFromSalt(t, "bulk_cs_category_user")
				insertUser(ctx, t, testDB, user, false)

				categoryID, err := uuid.Parse("5dd52d84-78eb-4a52-ba0b-2e11c95c2af2")
				require.NoError(t, err)
				scope, err := domaincoupon.NewCategoryScope(categoryID)
				require.NoError(t, err)

				params := newBulkIssueParams(t)
				params.Scope = scope

				_, err = svc.IssuePromotionalCoupons(ctx, params)
				require.NoError(t, err)

				coupons := couponsOf(ctx, t, user)
				require.Len(t, coupons, 1)
				assert.Equal(t, &categoryID, coupons[0].ScopeTargetID)
			})
		})

		t.Run("受給者が1人なら、取得と登録を1文ずつ送り、開始と確定を含む4往復で全員へ1枚ずつ発行する", func(t *testing.T) {
			t.Parallel()
			requireBulkIssue(t, 1, []string{"select coupon.find_bulk_issue_recipients", "insert coupon.insert_all"},
				pgcount.Counts{RoundTrips: 4, Binds: []int{0, 11}})
		})

		t.Run("受給者が3人でも、1人のときと同じ文・往復・引数の数で全員へ1枚ずつ発行する", func(t *testing.T) {
			t.Parallel()
			requireBulkIssue(t, 3, []string{"select coupon.find_bulk_issue_recipients", "insert coupon.insert_all"},
				pgcount.Counts{RoundTrips: 4, Binds: []int{0, 11}})
		})

		t.Run("受給者が10,000人でも、1人のときと同じ文・往復・引数の数で全員へ1枚ずつ発行する", func(t *testing.T) {
			t.Parallel()
			requireBulkIssue(t, manyUsers, []string{"select coupon.find_bulk_issue_recipients", "insert coupon.insert_all"},
				pgcount.Counts{RoundTrips: 4, Binds: []int{0, 11}})
		})

		t.Run("受給者が0人なら、取得の1文だけを送り、開始と確定を含む3往復で終わる", func(t *testing.T) {
			t.Parallel()
			requireBulkIssue(t, 0, []string{"select coupon.find_bulk_issue_recipients"},
				pgcount.Counts{RoundTrips: 3, Binds: []int{0}})
		})

		t.Run("受給者が 0 人の場合は挿入せず件数 0 を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// seed が確定済みユーザーを持つため、母集団を 0 にするには全員を退会させる必要がある。
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err = q.User.WithContext(driver.WithQueryName(ctx, "test.withdraw_all_users")).
					Where(q.User.DeletedAt.IsNull()).
					UpdateSimple(q.User.DeletedAt.Value(now))
				require.NoError(t, err)

				before := countCoupons(ctx, t, testDB)

				got, err := svc.IssuePromotionalCoupons(ctx, newBulkIssueParams(t))

				require.NoError(t, err)
				assert.Zero(t, got.RecipientCount)
				assert.Zero(t, got.IssuedCouponCount)
				assert.Equal(t, before, countCoupons(ctx, t, testDB))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := svc.IssuePromotionalCoupons(ctx, newBulkIssueParams(t))

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("受給者を取得した後にキャンセルされた場合、ErrCanceledを返し発行の件数を返さない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var queries []testkit.ObservedQuery
			observedDB := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) {
				queries = append(queries, q)
				cancel()
			})
			observed := &commandService{db: observedDB, tracer: observability.NewMockInfraLayerTracer(t)}

			got, err := observed.IssuePromotionalCoupons(ctx, newBulkIssueParams(t))

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Zero(t, got)
			require.NotEmpty(t, queries)
			assert.Equal(t, testkit.ObservedQuery{Name: "coupon.find_bulk_issue_recipients", Status: "success"}, queries[0])
		})

		t.Run("値引きが未設定の場合、ドメインの検証に落ちて発行しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				user := uuidtestkit.NewTestFromSalt(t, "bulk_cs_invalid_discount")
				insertUser(ctx, t, testDB, user, false)

				params := newBulkIssueParams(t)
				params.Discount = domaincoupon.Discount{}

				_, err := svc.IssuePromotionalCoupons(ctx, params)

				require.ErrorIs(t, err, domaincoupon.ErrInvalidDiscount)
				assert.Empty(t, couponsOf(ctx, t, user))
			})
		})

		t.Run("有効期限が発行日時より後でない場合、ドメインの検証に落ちて発行しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				user := uuidtestkit.NewTestFromSalt(t, "bulk_cs_invalid_expires")
				insertUser(ctx, t, testDB, user, false)

				params := newBulkIssueParams(t)
				params.ExpiresAt = params.IssuedAt

				_, err := svc.IssuePromotionalCoupons(ctx, params)

				require.ErrorIs(t, err, domaincoupon.ErrInvalidExpiresAt)
				assert.Empty(t, couponsOf(ctx, t, user))
			})
		})
	})
}
