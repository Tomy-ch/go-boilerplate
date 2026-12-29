package coupon

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/coupon/couponfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed のクーポンと受給者（database/seed/000041_coupons.sql）と、適用範囲の対象にするカテゴリと商品。
const (
	seedBobUserID   = "090f5b51-37ac-4413-b326-1709ae4661f4"
	seedBobFlatAll  = "0193a1c0-0001-7000-8000-000000000001"
	seedBobRateAll  = "0193a1c0-0001-7000-8000-000000000002"
	seedAliceUserID = "0b393ac1-b8a2-4f69-8972-de680aeb0a95"
	seedCategoryID  = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	seedProductID   = "4f29a84e-7197-51df-bcb8-cf4e63c42dd6"
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)

	return id
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したリポジトリ実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			repo, ok := New(testDB, observability.NewNoopTracerFactory(t)).(*repository)
			require.True(t, ok)
			assert.Equal(t, testDB, repo.db)
			assert.NotNil(t, repo.tracer)
		})
	})
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	newID := func(t *testing.T) uuid.UUID {
		t.Helper()
		id, err := uuid.New()
		require.NoError(t, err)

		return id
	}

	newCoupon := func(t *testing.T, discount domaincoupon.Discount, scope domaincoupon.Scope) *domaincoupon.Coupon {
		t.Helper()

		issuedAt := time.Now().UTC().Truncate(time.Microsecond)
		c, err := domaincoupon.New(newID(t), domaincoupon.Attributes{
			UserID:    mustParse(t, seedAliceUserID),
			Discount:  discount,
			Scope:     scope,
			ExpiresAt: issuedAt.Add(24 * time.Hour),
			IssuedAt:  issuedAt,
		})
		require.NoError(t, err)

		return c
	}

	findIssued := func(ctx context.Context, t *testing.T, id uuid.UUID) *domaincoupon.Coupon {
		t.Helper()

		coupons, err := repo.FindByUserID(ctx, mustParse(t, seedAliceUserID))
		require.NoError(t, err)
		for _, c := range coupons {
			if c.ID() == id {
				return c
			}
		}
		require.FailNow(t, "発行したクーポンが保有一覧に現れなかった")

		return nil
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("定額かつ全体のクーポンを未使用として永続化する", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimal.FromInt(500))
			require.NoError(t, err)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindAll, nil)
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				want := newCoupon(t, discount, scope)

				require.NoError(t, repo.Create(ctx, want))

				got := findIssued(ctx, t, want.ID())
				assert.Equal(t, domaincoupon.DiscountKindFlat, got.Discount().Kind())
				assert.True(t, want.Discount().Value().Equal(got.Discount().Value()))
				assert.Equal(t, domaincoupon.ScopeKindAll, got.Scope().Kind())
				assert.Nil(t, got.Scope().TargetID())
				assert.Nil(t, got.UsedAt())
				assert.WithinDuration(t, want.ExpiresAt(), got.ExpiresAt(), time.Millisecond)
				assert.WithinDuration(t, want.IssuedAt(), got.IssuedAt(), time.Millisecond)
			})
		})

		t.Run("定率かつ商品限定のクーポンは適用範囲の対象も往復する", func(t *testing.T) {
			t.Parallel()

			value, err := decimal.Parse("0.15")
			require.NoError(t, err)
			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindRate, value)
			require.NoError(t, err)
			targetID := mustParse(t, seedCategoryID)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindProduct, &targetID)
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				want := newCoupon(t, discount, scope)

				require.NoError(t, repo.Create(ctx, want))

				got := findIssued(ctx, t, want.ID())
				assert.Equal(t, domaincoupon.DiscountKindRate, got.Discount().Kind())
				assert.True(t, want.Discount().Value().Equal(got.Discount().Value()))
				assert.Equal(t, domaincoupon.ScopeKindProduct, got.Scope().Kind())
				require.NotNil(t, got.Scope().TargetID())
				assert.Equal(t, targetID, *got.Scope().TargetID())
			})
		})

		t.Run("渡した値を対応する列へ書き、使用日時はNULLにする", func(t *testing.T) {
			t.Parallel()

			value, err := decimal.Parse("0.15")
			require.NoError(t, err)
			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindRate, value)
			require.NoError(t, err)
			discount, err = discount.WithMaxAmount(2000)
			require.NoError(t, err)
			targetID := mustParse(t, seedProductID)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindProduct, &targetID)
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				minPurchase, usableFrom := int64(5000), time.Date(2099, time.February, 2, 0, 0, 0, 0, time.UTC)
				want, err := domaincoupon.New(newID(t), domaincoupon.Attributes{
					UserID:            mustParse(t, seedAliceUserID),
					Discount:          discount,
					Scope:             scope,
					MinPurchaseAmount: &minPurchase,
					UsableFrom:        &usableFrom,
					ExpiresAt:         time.Date(2099, time.March, 3, 0, 0, 0, 0, time.UTC),
					IssuedAt:          time.Date(2099, time.January, 1, 0, 0, 0, 123456000, time.UTC),
				})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, want))

				row := couponRow(ctx, t, testDB, want.ID())
				assert.Equal(t, &model.Coupon{
					ID:                want.ID(),
					UserID:            mustParse(t, seedAliceUserID),
					DiscountKind:      2,
					DiscountValue:     value,
					DiscountMaxAmount: ptr.To(int64(2000)),
					ScopeKind:         3,
					ScopeTargetID:     &targetID,
					MinPurchaseAmount: &minPurchase,
					UsableFrom:        &usableFrom,
					ExpiresAt:         time.Date(2099, time.March, 3, 0, 0, 0, 0, time.UTC),
					IssuedAt:          time.Date(2099, time.January, 1, 0, 0, 0, 123456000, time.UTC),
					CreatedAt:         row.CreatedAt,
					UpdatedAt:         row.UpdatedAt,
				}, row)
			})
		})

		t.Run("条件の無いカテゴリ限定のクーポンは、カテゴリの種別と対象を書き、条件はNULLにする", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimal.FromInt(500))
			require.NoError(t, err)
			targetID := mustParse(t, seedCategoryID)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindCategory, &targetID)
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				want := newCoupon(t, discount, scope)

				require.NoError(t, repo.Create(ctx, want))

				row := couponRow(ctx, t, testDB, want.ID())
				assert.Equal(t, &model.Coupon{
					ID:            want.ID(),
					UserID:        mustParse(t, seedAliceUserID),
					DiscountKind:  1,
					DiscountValue: decimal.FromInt(500),
					ScopeKind:     2,
					ScopeTargetID: &targetID,
					ExpiresAt:     row.ExpiresAt,
					IssuedAt:      row.IssuedAt,
					CreatedAt:     row.CreatedAt,
					UpdatedAt:     row.UpdatedAt,
				}, row)
			})
		})

		t.Run("有効期限までが1マイクロ秒のクーポンも日時を変えずに読み戻す", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimal.FromInt(500))
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				issuedAt := time.Now().UTC().Truncate(time.Microsecond)
				expiresAt := issuedAt.Add(time.Microsecond)
				want, cerr := domaincoupon.New(newID(t), domaincoupon.Attributes{
					UserID:     mustParse(t, seedAliceUserID),
					Discount:   discount,
					Scope:      domaincoupon.NewAllScope(),
					UsableFrom: &issuedAt,
					ExpiresAt:  expiresAt,
					IssuedAt:   issuedAt,
				})
				require.NoError(t, cerr)

				require.NoError(t, repo.Create(ctx, want))

				got := findIssued(ctx, t, want.ID())
				assert.WithinDuration(t, issuedAt, got.IssuedAt(), 0)
				assert.WithinDuration(t, expiresAt, got.ExpiresAt(), 0)
				require.NotNil(t, got.UsableFrom())
				assert.WithinDuration(t, issuedAt, *got.UsableFrom(), 0)
			})
		})

		t.Run("値引き上限・最低購入額・使用開始を持つクーポンを、使用日時は空のまま登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				value, err := decimal.Parse("0.15")
				require.NoError(t, err)
				discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindRate, value)
				require.NoError(t, err)
				discount, err = discount.WithMaxAmount(2000)
				require.NoError(t, err)
				issuedAt := time.Now().UTC().Truncate(time.Microsecond)
				usableFrom, minPurchase := issuedAt.Add(time.Hour), int64(5000)
				want, err := domaincoupon.New(newID(t), domaincoupon.Attributes{
					UserID:            mustParse(t, seedAliceUserID),
					Discount:          discount,
					Scope:             domaincoupon.NewAllScope(),
					MinPurchaseAmount: &minPurchase,
					UsableFrom:        &usableFrom,
					ExpiresAt:         issuedAt.Add(24 * time.Hour),
					IssuedAt:          issuedAt,
				})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, want))

				got := findIssued(ctx, t, want.ID())
				require.NotNil(t, got.Discount().MaxAmount())
				assert.Equal(t, int64(2000), *got.Discount().MaxAmount())
				require.NotNil(t, got.MinPurchaseAmount())
				assert.Equal(t, minPurchase, *got.MinPurchaseAmount())
				require.NotNil(t, got.UsableFrom())
				assert.WithinDuration(t, usableFrom, *got.UsableFrom(), 0)
				assert.Nil(t, got.UsedAt())
				row, now := couponRow(ctx, t, testDB, want.ID()), transactionTime(ctx, t, testDB)
				assert.Equal(t, now, row.CreatedAt)
				assert.Equal(t, now, row.UpdatedAt)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在籍しない受給者の外部キー違反はErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimal.FromInt(500))
			require.NoError(t, err)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindAll, nil)
			require.NoError(t, err)

			issuedAt := time.Now().UTC()
			c, err := domaincoupon.New(newID(t), domaincoupon.Attributes{
				UserID:    newID(t),
				Discount:  discount,
				Scope:     scope,
				ExpiresAt: issuedAt.Add(24 * time.Hour),
				IssuedAt:  issuedAt,
			})
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				require.ErrorIs(t, repo.Create(ctx, c), apperror.ErrInvalidArgument)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			discount, err := domaincoupon.NewDiscount(domaincoupon.DiscountKindFlat, decimal.FromInt(500))
			require.NoError(t, err)
			scope, err := domaincoupon.NewScope(domaincoupon.ScopeKindAll, nil)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, repo.Create(ctx, newCoupon(t, discount, scope)), apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保有するクーポンを発行日時の降順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindByUserID(ctx, mustParse(t, seedBobUserID))

				require.NoError(t, err)
				require.Len(t, got, 2)
				for _, c := range got {
					assert.Equal(t, mustParse(t, seedBobUserID), c.UserID())
				}
			})
		})

		t.Run("発行日時の降順、同じ日時はIDの降順で並べる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := mustParse(t, seedBobUserID)
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.delete_coupons")).
					Where(q.Coupon.UserID.Eq(userID)).
					Delete()
				require.NoError(t, err)
				issuedAt := time.Now().UTC().Truncate(time.Microsecond)
				// 発行日時の順と ID の順が逆になるように並べる。
				insertCoupons(ctx, t, testDB, couponfixture.Coupon{
					UserID: userID, DiscountValue: decimal.FromInt(5), ExpiresAt: issuedAt.Add(24 * time.Hour),
				}, []couponfixture.Coupon{
					{ID: mustParse(t, "0193a1c0-0009-7000-8000-000000000003"), IssuedAt: issuedAt.Add(-2 * time.Hour)},
					{ID: mustParse(t, "0193a1c0-0009-7000-8000-000000000001"), IssuedAt: issuedAt},
					{ID: mustParse(t, "0193a1c0-0009-7000-8000-000000000002"), IssuedAt: issuedAt},
				})

				got, err := repo.FindByUserID(ctx, userID)

				require.NoError(t, err)
				ids := make([]string, len(got))
				for i, c := range got {
					ids[i] = c.ID().String()
				}
				assert.Equal(t, []string{
					"0193a1c0-0009-7000-8000-000000000002",
					"0193a1c0-0009-7000-8000-000000000001",
					"0193a1c0-0009-7000-8000-000000000003",
				}, ids)
			})
		})

		t.Run("値引きと適用範囲を業務キーからドメインの値へ復元する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindByUserID(ctx, mustParse(t, seedBobUserID))
				require.NoError(t, err)

				kinds := make(map[int]bool, len(got))
				for _, c := range got {
					kinds[c.Discount().Kind().Code()] = true
					assert.Equal(t, domaincoupon.ScopeKindAll, c.Scope().Kind())
					assert.Nil(t, c.Scope().TargetID())
				}
				assert.True(t, kinds[domaincoupon.DiscountKindFlat.Code()])
				assert.True(t, kinds[domaincoupon.DiscountKindRate.Code()])
			})
		})

		t.Run("使用済みのクーポンも母集団に含める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				markUsed(ctx, t, testDB, mustParse(t, seedBobFlatAll))

				got, ferr := repo.FindByUserID(ctx, mustParse(t, seedBobUserID))

				require.NoError(t, ferr)
				assert.Len(t, got, 2)
			})
		})

		t.Run("1枚も保有しない利用者には空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindByUserID(ctx, mustParse(t, "11111111-1111-4111-8111-111111111111"))

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindByUserID(ctx, mustParse(t, seedBobUserID))

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("ドメインが知らない値引き種別コードは再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				q := query.Use(driver.Gorm(ctx, testDB))
				res, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.set_unknown_kind")).
					Where(q.Coupon.ID.Eq(mustParse(t, seedBobFlatAll))).
					UpdateSimple(q.Coupon.DiscountKind.Value(99))
				require.NoError(t, err)
				require.Equal(t, int64(1), res.RowsAffected)

				got, ferr := repo.FindByUserID(ctx, mustParse(t, seedBobUserID))

				assert.Nil(t, got)
				require.ErrorIs(t, ferr, apperror.ErrInternal)
			})
		})
	})
}

func Test_repository_LockByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	requireRowLocked := newRequireRowLocked(testDB)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDで1枚取得する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.LockByID(ctx, mustParse(t, seedBobRateAll))

				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, mustParse(t, seedBobRateAll), got.ID())
				assert.Equal(t, domaincoupon.DiscountKindRate, got.Discount().Kind())
			})
		})

		t.Run("取得した行をトランザクションの終わりまでロックする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.LockByID(ctx, mustParse(t, seedBobRateAll))

				require.NoError(t, err)
				requireRowLocked(t, mustParse(t, seedBobRateAll))
			})
		})

		t.Run("使用済みのクーポンも取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				markUsed(ctx, t, testDB, mustParse(t, seedBobRateAll))

				got, lerr := repo.LockByID(ctx, mustParse(t, seedBobRateAll))

				require.NoError(t, lerr)
				require.NotNil(t, got)
				assert.True(t, got.IsUsed())
			})
		})

		t.Run("受給者で絞らないため他人のクーポンも取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.LockByID(ctx, mustParse(t, seedBobRateAll))

				require.NoError(t, err)
				require.NotNil(t, got)
				assert.False(t, got.IsHeldBy(mustParse(t, seedAliceUserID)))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.LockByID(ctx, mustParse(t, "22222222-2222-4222-8222-222222222222"))

				assert.Nil(t, got)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.LockByID(ctx, mustParse(t, seedBobRateAll))

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_UpdateUsed(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	usedAt := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未使用のクーポンを使用済みにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.UpdateUsed(ctx, mustParse(t, seedBobFlatAll), usedAt))

				got, err := repo.LockByID(ctx, mustParse(t, seedBobFlatAll))
				require.NoError(t, err)
				require.NotNil(t, got.UsedAt())
				assert.True(t, usedAt.Equal(*got.UsedAt()))
			})
		})

		t.Run("対象のクーポンの使用日時と更新日時だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id, other := mustParse(t, seedBobFlatAll), mustParse(t, seedBobRateAll)
				ageCoupon(ctx, t, testDB, id)
				before := couponRow(ctx, t, testDB, id)
				otherBefore := couponRow(ctx, t, testDB, other)

				require.NoError(t, repo.UpdateUsed(ctx, id, usedAt))

				after := couponRow(ctx, t, testDB, id)
				assert.Equal(t, transactionTime(ctx, t, testDB), after.UpdatedAt)
				before.UsedAt, before.UpdatedAt = after.UsedAt, after.UpdatedAt
				assert.Equal(t, before, after)
				assert.Equal(t, otherBefore, couponRow(ctx, t, testDB, other))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既に使用済みの場合、ErrUsedConcurrentlyを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.UpdateUsed(ctx, mustParse(t, seedBobRateAll), usedAt))

				err := repo.UpdateUsed(ctx, mustParse(t, seedBobRateAll), usedAt.Add(time.Hour))

				require.ErrorIs(t, err, domaincoupon.ErrUsedConcurrently)
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("存在しないIDもErrUsedConcurrentlyを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				err := repo.UpdateUsed(ctx, mustParse(t, "33333333-3333-4333-8333-333333333333"), usedAt)

				require.ErrorIs(t, err, domaincoupon.ErrUsedConcurrently)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := repo.UpdateUsed(ctx, mustParse(t, seedBobFlatAll), usedAt)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_UpdateUnused(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	usedAt := time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使用済みのクーポンを未使用へ戻す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.UpdateUsed(ctx, mustParse(t, seedBobFlatAll), usedAt))

				require.NoError(t, repo.UpdateUnused(ctx, mustParse(t, seedBobFlatAll)))

				got, err := repo.LockByID(ctx, mustParse(t, seedBobFlatAll))
				require.NoError(t, err)
				assert.Nil(t, got.UsedAt())
			})
		})

		t.Run("使用済みかどうかの判定も含めて1つの文で未使用へ戻す", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{db: observed, tracer: observability.NewMockInfraLayerTracer(t)}
			errRollback := xerrors.New("rollback")

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				id := mustParse(t, seedBobFlatAll)
				require.NoError(t, observedRepo.UpdateUsed(ctx, id, usedAt))
				queries = nil

				require.NoError(t, observedRepo.UpdateUnused(ctx, id))

				assert.Equal(t, []testkit.ObservedQuery{{Name: "coupon.update_unused", Status: "success"}}, queries)
				got, err := observedRepo.LockByID(ctx, id)
				require.NoError(t, err)
				assert.Nil(t, got.UsedAt())
				return errRollback
			})

			require.ErrorIs(t, err, errRollback)
		})

		t.Run("対象のクーポンの使用日時と更新日時だけを変え、ほかの使用済みのクーポンは戻さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id, other := mustParse(t, seedBobFlatAll), mustParse(t, seedBobRateAll)
				require.NoError(t, repo.UpdateUsed(ctx, id, usedAt))
				require.NoError(t, repo.UpdateUsed(ctx, other, usedAt))
				ageCoupon(ctx, t, testDB, id)
				before := couponRow(ctx, t, testDB, id)
				otherBefore := couponRow(ctx, t, testDB, other)

				require.NoError(t, repo.UpdateUnused(ctx, id))

				after := couponRow(ctx, t, testDB, id)
				assert.Equal(t, transactionTime(ctx, t, testDB), after.UpdatedAt)
				before.UsedAt, before.UpdatedAt = after.UsedAt, after.UpdatedAt
				assert.Equal(t, before, after)
				assert.Equal(t, otherBefore, couponRow(ctx, t, testDB, other))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未使用の場合、ErrNotUsedを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				err := repo.UpdateUnused(ctx, mustParse(t, seedBobRateAll))

				require.ErrorIs(t, err, domaincoupon.ErrNotUsed)
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("存在しないIDもErrNotUsedを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				err := repo.UpdateUnused(ctx, mustParse(t, "44444444-4444-4444-8444-444444444444"))

				require.ErrorIs(t, err, domaincoupon.ErrNotUsed)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := repo.UpdateUnused(ctx, mustParse(t, seedBobFlatAll))

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_rowToCoupon(t *testing.T) {
	t.Parallel()

	// validRow は、再構築に成功する定額のクーポンの行を組み立てます。
	validRow := func(t *testing.T) *model.Coupon {
		t.Helper()

		discountKind, err := safecast.IntToInt16(domaincoupon.DiscountKindFlat.Code())
		require.NoError(t, err)
		scopeKind, err := safecast.IntToInt16(domaincoupon.ScopeKindAll.Code())
		require.NoError(t, err)
		issuedAt := time.Now().UTC().Truncate(time.Microsecond)
		row := &model.Coupon{
			ID:            mustParse(t, seedBobFlatAll),
			UserID:        mustParse(t, seedAliceUserID),
			DiscountKind:  discountKind,
			DiscountValue: decimal.FromInt(500),
			ScopeKind:     scopeKind,
			ExpiresAt:     issuedAt.Add(24 * time.Hour),
			IssuedAt:      issuedAt,
		}
		_, err = rowToCoupon(row)
		require.NoError(t, err)

		return row
	}

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ドメインが知らない適用範囲種別コードは再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				q := query.Use(driver.Gorm(ctx, testDB))
				res, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.set_unknown_kind")).
					Where(q.Coupon.ID.Eq(mustParse(t, seedBobFlatAll))).
					UpdateSimple(q.Coupon.ScopeKind.Value(99))
				require.NoError(t, err)
				require.Equal(t, int64(1), res.RowsAffected)

				got, lerr := repo.LockByID(ctx, mustParse(t, seedBobFlatAll))

				assert.Nil(t, got)
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("全体の適用範囲に対象IDが入っている場合は再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				q := query.Use(driver.Gorm(ctx, testDB))
				res, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.set_scope_target")).
					Where(q.Coupon.ID.Eq(mustParse(t, seedBobFlatAll))).
					UpdateSimple(q.Coupon.ScopeTargetID.Value(mustParse(t, seedCategoryID)))
				require.NoError(t, err)
				require.Equal(t, int64(1), res.RowsAffected)

				got, lerr := repo.LockByID(ctx, mustParse(t, seedBobFlatAll))

				assert.Nil(t, got)
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("値引きの値が0の場合は再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)
			row.DiscountValue = decimal.FromInt(0)

			_, err := rowToCoupon(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("定額のクーポンに値引き上限が入っている場合は再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			maxAmount := int64(2000)
			row := validRow(t)
			row.DiscountMaxAmount = &maxAmount

			_, err := rowToCoupon(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("有効期限が発行日時と同じ場合は再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)
			row.ExpiresAt = row.IssuedAt

			_, err := rowToCoupon(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func couponRow(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) *model.Coupon {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, testDB))
	row, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.read_coupon")).
		Where(q.Coupon.ID.Eq(id)).
		Take()
	require.NoError(t, err)
	for _, at := range []*time.Time{
		row.UsableFrom, &row.ExpiresAt, row.UsedAt, &row.IssuedAt, &row.CreatedAt, &row.UpdatedAt,
	} {
		if at != nil {
			*at = at.UTC()
		}
	}

	return row
}

func transactionTime(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) time.Time {
	t.Helper()

	now, err := testkit.TransactionTime(ctx, testDB)
	require.NoError(t, err)

	return now.UTC()
}

func markUsed(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, testDB))
	res, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.mark_used")).
		Where(q.Coupon.ID.Eq(id)).
		UpdateSimple(q.Coupon.UsedAt.Value(transactionTime(ctx, t, testDB)))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected)
}

// ageCoupon は、行の更新日時を過去に戻します。
// 更新日時の既定値もトランザクションの開始日時なので、戻さないと更新が書いたことを確かめられません。
func ageCoupon(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, testDB))
	res, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "test.age_coupon")).
		Where(q.Coupon.ID.Eq(id)).
		UpdateSimple(q.Coupon.UpdatedAt.Value(transactionTime(ctx, t, testDB).Add(-24 * time.Hour)))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected)
}

// insertCoupons は、利用者・値引きの値・期限を common にそろえて、coupons を順に入れます。
func insertCoupons(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, common couponfixture.Coupon, coupons []couponfixture.Coupon) {
	t.Helper()

	for _, c := range coupons {
		c.UserID, c.DiscountValue, c.ExpiresAt = common.UserID, common.DiscountValue, common.ExpiresAt
		couponfixture.InsertCoupon(ctx, t, testDB, c)
	}
}

// newRequireRowLocked は、coupons の行が FOR UPDATE でロックされていることを、別の接続から確かめる関数を返します。
// FOR KEY SHARE は FOR UPDATE とだけ衝突するため、それより弱いロックでは失敗します。
// 確かめは、行を押さえているトランザクションの ctx ではなく、試験そのものの ctx で行います。
func newRequireRowLocked(testDB driver.DatabaseDriver) func(t *testing.T, id uuid.UUID) {
	return func(t *testing.T, id uuid.UUID) {
		t.Helper()

		var pgErr *pgconn.PgError
		require.ErrorAs(t, testkit.TryKeyShareLock(t.Context(), testDB, "coupons", id), &pgErr)
		require.Equal(t, "55P03", pgErr.Code)
	}
}
