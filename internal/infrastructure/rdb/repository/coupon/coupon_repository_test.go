package coupon

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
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
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'")
				require.NoError(t, err)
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

				assert.JSONEq(t, `{
					"id": "`+want.ID().String()+`",
					"user_id": "0b393ac1-b8a2-4f69-8972-de680aeb0a95",
					"discount_kind": 2,
					"discount_value": 0.15,
					"discount_max_amount": 2000,
					"scope_kind": 3,
					"scope_target_id": "4f29a84e-7197-51df-bcb8-cf4e63c42dd6",
					"min_purchase_amount": 5000,
					"usable_from": "2099-02-02T00:00:00+00:00",
					"expires_at": "2099-03-03T00:00:00+00:00",
					"used_at": null,
					"issued_at": "2099-01-01T00:00:00.123456+00:00"
				}`, couponRowJSON(ctx, t, drv, want.ID(), "created_at", "updated_at"))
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

				assert.JSONEq(t, `{
					"id": "`+want.ID().String()+`",
					"user_id": "0b393ac1-b8a2-4f69-8972-de680aeb0a95",
					"discount_kind": 1,
					"discount_value": 500,
					"discount_max_amount": null,
					"scope_kind": 2,
					"scope_target_id": "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2",
					"min_purchase_amount": null,
					"usable_from": null,
					"used_at": null
				}`, couponRowJSON(ctx, t, driver.New(ctx, testDB), want.ID(), "expires_at", "issued_at", "created_at", "updated_at"))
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
				var stamped bool
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx,
					"SELECT created_at = NOW() AND updated_at = NOW() FROM coupons WHERE id = $1", want.ID()).Scan(&stamped))
				assert.True(t, stamped)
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
				drv := driver.New(ctx, testDB)
				userID := mustParse(t, seedBobUserID)
				_, err := drv.Exec(ctx, "DELETE FROM coupons WHERE user_id = $1", userID)
				require.NoError(t, err)
				issuedAt := time.Now().UTC().Truncate(time.Microsecond)
				// 発行日時の順と ID の順が逆になるように並べる。
				_, err = drv.Exec(ctx,
					"INSERT INTO coupons (id, user_id, discount_kind, discount_value, scope_kind, expires_at, issued_at) VALUES "+
						"('0193a1c0-0009-7000-8000-000000000003', $1, 1, '5.00', 1, $2, $3), "+
						"('0193a1c0-0009-7000-8000-000000000001', $1, 1, '5.00', 1, $2, $4), "+
						"('0193a1c0-0009-7000-8000-000000000002', $1, 1, '5.00', 1, $2, $4)",
					userID, issuedAt.Add(24*time.Hour), issuedAt.Add(-2*time.Hour), issuedAt)
				require.NoError(t, err)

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
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "UPDATE coupons SET used_at = NOW() WHERE id = $1", seedBobFlatAll)
				require.NoError(t, err)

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
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "UPDATE coupons SET discount_kind = 99 WHERE id = $1", seedBobFlatAll)
				require.NoError(t, err)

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
				requireRowLocked(ctx, t, testDB, mustParse(t, seedBobRateAll))
			})
		})

		t.Run("使用済みのクーポンも取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "UPDATE coupons SET used_at = NOW() WHERE id = $1", seedBobRateAll)
				require.NoError(t, err)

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
				drv := driver.New(ctx, testDB)
				id, other := mustParse(t, seedBobFlatAll), mustParse(t, seedBobRateAll)
				ageCoupon(ctx, t, drv, id)
				before := couponRowJSON(ctx, t, drv, id, "used_at", "updated_at")
				otherBefore := couponRowJSON(ctx, t, drv, other)

				require.NoError(t, repo.UpdateUsed(ctx, id, usedAt))

				assert.True(t, couponUpdatedNow(ctx, t, drv, id))
				assert.JSONEq(t, before, couponRowJSON(ctx, t, drv, id, "used_at", "updated_at"))
				assert.JSONEq(t, otherBefore, couponRowJSON(ctx, t, drv, other))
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
				drv := driver.New(ctx, testDB)
				id, other := mustParse(t, seedBobFlatAll), mustParse(t, seedBobRateAll)
				require.NoError(t, repo.UpdateUsed(ctx, id, usedAt))
				require.NoError(t, repo.UpdateUsed(ctx, other, usedAt))
				ageCoupon(ctx, t, drv, id)
				before := couponRowJSON(ctx, t, drv, id, "used_at", "updated_at")
				otherBefore := couponRowJSON(ctx, t, drv, other)

				require.NoError(t, repo.UpdateUnused(ctx, id))

				assert.True(t, couponUpdatedNow(ctx, t, drv, id))
				assert.JSONEq(t, before, couponRowJSON(ctx, t, drv, id, "used_at", "updated_at"))
				assert.JSONEq(t, otherBefore, couponRowJSON(ctx, t, drv, other))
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
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "UPDATE coupons SET scope_kind = 99 WHERE id = $1", seedBobFlatAll)
				require.NoError(t, err)

				got, lerr := repo.LockByID(ctx, mustParse(t, seedBobFlatAll))

				assert.Nil(t, got)
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("全体の適用範囲に対象IDが入っている場合は再構築エラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx,
					"UPDATE coupons SET scope_target_id = $1 WHERE id = $2", seedCategoryID, seedBobFlatAll)
				require.NoError(t, err)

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

// couponRowJSON は、coupons の行を、除く列を外した JSON で返します。
func couponRowJSON(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, except ...string) string {
	t.Helper()

	var row string
	require.NoError(t, db.QueryRow(ctx,
		"SELECT (to_jsonb(r) - COALESCE($2::text[], '{}'))::text FROM coupons AS r WHERE id = $1", id, except).Scan(&row))

	return row
}

// ageCoupon は、行の更新日時を過去に戻します。
// 更新日時の既定値もトランザクションの開始日時なので、戻さないと更新が書いたことを確かめられません。
func ageCoupon(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) {
	t.Helper()

	_, err := db.Exec(ctx, "UPDATE coupons SET updated_at = NOW() - INTERVAL '1 day' WHERE id = $1", id)
	require.NoError(t, err)
}

// couponUpdatedNow は、行の更新日時がトランザクションの開始日時と一致するかを返します。
func couponUpdatedNow(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) bool {
	t.Helper()

	var updated bool
	require.NoError(t, db.QueryRow(ctx, "SELECT updated_at = NOW() FROM coupons WHERE id = $1", id).Scan(&updated))

	return updated
}

// requireRowLocked は、coupons の行が FOR UPDATE でロックされていることを、別の接続から確かめます。
// FOR KEY SHARE は FOR UPDATE とだけ衝突するため、それより弱いロックでは失敗します。
func requireRowLocked(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	var locked uuid.UUID
	err := testDB.QueryRow(ctx, "SELECT id FROM coupons WHERE id = $1 FOR KEY SHARE NOWAIT", id).Scan(&locked)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "55P03", pgErr.Code)
}
