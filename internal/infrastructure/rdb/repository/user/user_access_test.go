package user

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/infrastructure/authz/userrole"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	systemquery "go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	couponrepo "go-boilerplate/internal/infrastructure/rdb/repository/coupon"
	prefecturerepo "go-boilerplate/internal/infrastructure/rdb/repository/prefecture"
	purchaserepo "go-boilerplate/internal/infrastructure/rdb/repository/purchase"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	outboxsq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/outbox"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	couponuc "go-boilerplate/internal/usecase/coupon"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/internal/usecase/tools/paging"
	useruc "go-boilerplate/internal/usecase/user"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seededAdminUserID は、シードの管理者の ID です。
const seededAdminUserID = "550e8400-e29b-41d4-a716-446655440000"

type accessEnv struct {
	db      driver.DatabaseDriver
	users   useruc.Usecase
	coupons couponuc.Usecase
	now     time.Time

	target uuid.UUID
	self   *authbd.Authn
	other  *authbd.Authn
	admin  *authbd.Authn
}

func withAccessEnv(t *testing.T, run func(ctx context.Context, env accessEnv)) {
	t.Helper()

	db := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
		txTime, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		created := txTime.Add(time.Minute)
		env := accessEnv{
			db: db, now: txTime.Add(time.Hour),
			target: userfixture.InsertUser(ctx, t, db, userfixture.User{CreatedAt: created, UpdatedAt: created}),
		}
		env.self = resolvedAuthn(t, env.target)
		env.other = resolvedAuthn(t, userfixture.InsertUser(ctx, t, db, userfixture.User{}))
		env.admin = resolvedAuthn(t, parseUUID(t, seededAdminUserID))

		txm := driver.NewTransactionManager(
			db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t),
		)
		clock := clocktestkit.NewMockClock(t, env.now)
		authorizer := userrole.New(NewRoleRepository(db, tf))
		env.users = useruc.New(useruc.Deps{
			Txm:            txm,
			Clock:          clock,
			Authorizer:     authorizer,
			UserRepo:       New(db, tf),
			UserLock:       NewLockRepository(db, tf),
			PrefectureRepo: prefecturerepo.New(db, tf),
			PurchaseRepo:   purchaserepo.New(db, tf),
			Emit:           outboxuc.NewEmit(outboxsq.New(db, tf), tf),
			Tracer:         tf,
		})
		env.coupons = couponuc.New(couponuc.Deps{
			CouponRepo: couponrepo.New(db, tf),
			UserRepo:   New(db, tf),
			Clock:      clock,
			Txm:        txm,
			Authorizer: authorizer,
			Tracer:     tf,
		})
		run(ctx, env)
	})
}

func resolvedAuthn(t *testing.T, id uuid.UUID) *authbd.Authn {
	t.Helper()

	authn, err := authbd.New(id.String(), authbd.IssuerMock, nil, nil)
	require.NoError(t, err)
	resolved, err := authn.WithUserID(id)
	require.NoError(t, err)
	return resolved
}

func (e accessEnv) readTarget(ctx context.Context, t *testing.T) *model.User {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, e.db))
	row, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_read_target")).Where(q.User.ID.Eq(e.target)).Take()
	require.NoError(t, err)
	return row
}

func (e accessEnv) countEvents(ctx context.Context, t *testing.T) int64 {
	t.Helper()

	q := systemquery.Use(driver.Gorm(ctx, e.db))
	n, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "user.test_count_events")).
		Where(q.Outbox.AggregateID.Eq(e.target.String())).
		Count()
	require.NoError(t, err)
	return n
}

func (e accessEnv) countCoupons(ctx context.Context, t *testing.T) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, e.db))
	n, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "user.test_count_coupons")).
		Where(q.Coupon.UserID.Eq(e.target)).
		Count()
	require.NoError(t, err)
	return n
}

func (e accessEnv) prefectureName(ctx context.Context, t *testing.T) string {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, e.db))
	row, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "user.test_read_prefecture")).
		Where(q.Prefecture.ID.Eq(e.readTarget(ctx, t).PrefectureID)).
		Take()
	require.NoError(t, err)
	return row.Name
}

func TestUserAccess_GetUser(t *testing.T) {
	t.Parallel()

	get := func(ctx context.Context, env accessEnv, authn *authbd.Authn) (useruc.UserView, error) {
		return env.users.GetUser(ctx, authn, env.target)
	}
	assertGets := func(t *testing.T, pick func(accessEnv) *authbd.Authn) {
		t.Helper()
		withAccessEnv(t, func(ctx context.Context, env accessEnv) {
			actual, err := get(ctx, env, pick(env))
			require.NoError(t, err)
			assert.Equal(t, env.target, actual.ID)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人は、自分を取得できる", func(t *testing.T) {
			t.Parallel()
			assertGets(t, func(e accessEnv) *authbd.Authn { return e.self })
		})

		t.Run("管理者は、利用者を取得できる", func(t *testing.T) {
			t.Parallel()
			assertGets(t, func(e accessEnv) *authbd.Authn { return e.admin })
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の利用者には、利用者を返さず ErrForbidden を返す", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				actual, err := get(ctx, env, env.other)
				require.ErrorIs(t, err, authz.ErrForbidden)
				assert.Empty(t, actual)
			})
		})
	})
}

func TestUserAccess_UpdateUser(t *testing.T) {
	t.Parallel()

	update := func(ctx context.Context, t *testing.T, env accessEnv, authn *authbd.Authn, firstName string) error {
		t.Helper()
		_, err := env.users.UpdateUser(ctx, authn, env.target, &useruc.UpdateProfileParams{
			FirstName: firstName, LastName: "Changed", Email: "changed-" + env.target.String() + "@example.com",
			Phone: "1111111111", PostalCode: "111-1111", PrefectureName: env.prefectureName(ctx, t),
			City: "Changed", Street: "Changed",
		})
		return err
	}
	assertUpdates := func(t *testing.T, pick func(accessEnv) *authbd.Authn) {
		t.Helper()
		withAccessEnv(t, func(ctx context.Context, env accessEnv) {
			require.NoError(t, update(ctx, t, env, pick(env), "Updated"))
			assert.Equal(t, "Updated", env.readTarget(ctx, t).FirstName)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人は、自分を更新できる", func(t *testing.T) {
			t.Parallel()
			assertUpdates(t, func(e accessEnv) *authbd.Authn { return e.self })
		})

		t.Run("管理者は、利用者を更新できる", func(t *testing.T) {
			t.Parallel()
			assertUpdates(t, func(e accessEnv) *authbd.Authn { return e.admin })
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の利用者には ErrForbidden を返し、行を変えない", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				before := env.readTarget(ctx, t)
				require.ErrorIs(t, update(ctx, t, env, env.other, "ByOther"), authz.ErrForbidden)
				assert.Equal(t, before, env.readTarget(ctx, t))
			})
		})
	})
}

func TestUserAccess_UpdateUserPartially(t *testing.T) {
	t.Parallel()

	patch := func(ctx context.Context, env accessEnv, authn *authbd.Authn, firstName string) error {
		_, err := env.users.UpdateUserPartially(ctx, authn, env.target, &useruc.PatchParamsDTO{FirstName: &firstName})
		return err
	}
	assertPatches := func(t *testing.T, pick func(accessEnv) *authbd.Authn) {
		t.Helper()
		withAccessEnv(t, func(ctx context.Context, env accessEnv) {
			require.NoError(t, patch(ctx, env, pick(env), "Updated"))
			assert.Equal(t, "Updated", env.readTarget(ctx, t).FirstName)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人は、自分の一部を更新できる", func(t *testing.T) {
			t.Parallel()
			assertPatches(t, func(e accessEnv) *authbd.Authn { return e.self })
		})

		t.Run("管理者は、利用者の一部を更新できる", func(t *testing.T) {
			t.Parallel()
			assertPatches(t, func(e accessEnv) *authbd.Authn { return e.admin })
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の利用者には ErrForbidden を返し、行を変えない", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				before := env.readTarget(ctx, t)
				require.ErrorIs(t, patch(ctx, env, env.other, "ByOther"), authz.ErrForbidden)
				assert.Equal(t, before, env.readTarget(ctx, t))
			})
		})
	})
}

func TestUserAccess_DeleteUser(t *testing.T) {
	t.Parallel()

	assertWithdraws := func(t *testing.T, pick func(accessEnv) *authbd.Authn) {
		t.Helper()
		withAccessEnv(t, func(ctx context.Context, env accessEnv) {
			require.NoError(t, env.users.DeleteUser(ctx, pick(env), env.target))
			row := env.readTarget(ctx, t)
			require.NotNil(t, row.DeletedAt)
			assert.True(t, env.now.Equal(*row.DeletedAt))
			assert.Equal(t, int64(1), env.countEvents(ctx, t))
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人は退会できる", func(t *testing.T) {
			t.Parallel()
			assertWithdraws(t, func(e accessEnv) *authbd.Authn { return e.self })
		})

		t.Run("管理者は利用者を退会させられる", func(t *testing.T) {
			t.Parallel()
			assertWithdraws(t, func(e accessEnv) *authbd.Authn { return e.admin })
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の利用者には ErrForbidden を返し、行もイベントも変えない", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				before := env.readTarget(ctx, t)
				require.ErrorIs(t, env.users.DeleteUser(ctx, env.other, env.target), authz.ErrForbidden)
				assert.Equal(t, before, env.readTarget(ctx, t))
				assert.Zero(t, env.countEvents(ctx, t))
			})
		})
	})
}

func TestUserAccess_ListUsersFeed(t *testing.T) {
	t.Parallel()

	list := func(ctx context.Context, t *testing.T, env accessEnv, authn *authbd.Authn) (*useruc.UserFeedView, error) {
		t.Helper()
		cursor, err := paging.NewCursor(nil, new(1))
		require.NoError(t, err)
		return env.users.ListUsersFeed(ctx, authn, cursor)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("管理者は一覧を取得できる", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				actual, err := list(ctx, t, env, env.admin)
				require.NoError(t, err)
				require.Len(t, actual.Items, 1)
				assert.Equal(t, env.target, actual.Items[0].ID)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("管理者でなければ、一覧を返さず ErrForbidden を返す", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				actual, err := list(ctx, t, env, env.other)
				require.ErrorIs(t, err, authz.ErrForbidden)
				assert.Nil(t, actual)
			})
		})
	})
}

func TestUserAccess_IssueCoupon(t *testing.T) {
	t.Parallel()

	issue := func(ctx context.Context, env accessEnv, authn *authbd.Authn) error {
		_, err := env.coupons.IssueCoupon(ctx, authn, couponuc.IssueCouponParams{
			UserID:        env.target,
			DiscountKind:  coupon.DiscountKindFlat.Name(),
			DiscountValue: decimal.FromInt(500),
			ScopeKind:     coupon.ScopeKindAll.Name(),
			ExpiresAt:     env.now.Add(24 * time.Hour),
		})
		return err
	}
	assertRefused := func(t *testing.T, pick func(accessEnv) *authbd.Authn) {
		t.Helper()
		withAccessEnv(t, func(ctx context.Context, env accessEnv) {
			require.ErrorIs(t, issue(ctx, env, pick(env)), authz.ErrForbidden)
			assert.Zero(t, env.countCoupons(ctx, t))
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("管理者は利用者へ発行できる", func(t *testing.T) {
			t.Parallel()

			withAccessEnv(t, func(ctx context.Context, env accessEnv) {
				require.NoError(t, issue(ctx, env, env.admin))
				assert.Equal(t, int64(1), env.countCoupons(ctx, t))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取る本人には ErrForbidden を返し、発行しない", func(t *testing.T) {
			t.Parallel()
			assertRefused(t, func(e accessEnv) *authbd.Authn { return e.self })
		})

		t.Run("別の利用者には ErrForbidden を返し、発行しない", func(t *testing.T) {
			t.Parallel()
			assertRefused(t, func(e accessEnv) *authbd.Authn { return e.other })
		})
	})
}
