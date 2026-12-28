package user

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_repository_FindByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	seededID, err := uuid.Parse("eaabee3e-3b7a-4f61-8fa9-030944625e92")
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("存在するIDでユーザーが取得できる", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindByID(ctx, seededID)
				require.NoError(t, err)
				assert.Equal(t, seededID, got.ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("存在しないIDの場合_NotFoundが返る", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				missing := uuidtestkit.NewTestFromSalt(t, "missing-user")
				_, err := repo.FindByID(ctx, missing)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}

func Test_repository_Update(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	_ = testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{tracer: lt, db: testDB}

	firstID, err := uuid.Parse("eaabee3e-3b7a-4f61-8fa9-030944625e92")
	require.NoError(t, err)
	lastID, err := uuid.Parse("550e8400-e29b-41d4-a716-446655440000")
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("プロフィール更新が永続化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)

				err = u.UpdateProfile(user.Profile{
					FirstName:    "UpdatedFirst",
					LastName:     u.LastName(),
					Email:        u.Email(),
					Phone:        u.Phone(),
					PrefectureID: u.PrefectureID(),
					City:         u.City(),
					Street:       u.Street(),
					Building:     u.Building(),
					PostalCode:   u.PostalCode(),
				}, time.Now())
				require.NoError(t, err)
				require.NoError(t, repo.Update(ctx, u))

				got, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				assert.Equal(t, "UpdatedFirst", got.FirstName())
			})
		})

		t.Run("建物名を値ありからNULLへ更新できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				profile := user.Profile{
					FirstName: u.FirstName(), LastName: u.LastName(), Email: u.Email(), Phone: u.Phone(),
					PrefectureID: u.PrefectureID(), City: u.City(), Street: u.Street(),
					Building: new("更新前の棟"), PostalCode: u.PostalCode(),
				}
				require.NoError(t, u.UpdateProfile(profile, time.Now()))
				require.NoError(t, repo.Update(ctx, u))
				before, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				require.Equal(t, new("更新前の棟"), before.Building())

				profile.Building = nil
				require.NoError(t, u.UpdateProfile(profile, time.Now()))
				require.NoError(t, repo.Update(ctx, u))

				got, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				assert.Nil(t, got.Building())
			})
		})

		t.Run("各列に渡した値が入り、ほかのユーザーと作成日時は変わらない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				other, err := repo.FindByID(ctx, lastID)
				require.NoError(t, err)
				updatedAt := time.Date(2098, time.January, 2, 3, 4, 5, 0, time.UTC)
				want := user.Profile{
					FirstName: "名", LastName: "姓", Email: "update-columns@example.com", Phone: "111",
					PrefectureID: other.PrefectureID(), City: "市", Street: "番地", Building: new("棟"), PostalCode: "222-2222",
				}
				require.NoError(t, u.UpdateProfile(want, updatedAt))

				require.NoError(t, repo.Update(ctx, u))

				got, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				assert.Equal(t, want, user.Profile{
					FirstName: got.FirstName(), LastName: got.LastName(), Email: got.Email(), Phone: got.Phone(),
					PrefectureID: got.PrefectureID(), City: got.City(), Street: got.Street(), Building: got.Building(), PostalCode: got.PostalCode(),
				})
				assert.True(t, updatedAt.Equal(got.UpdatedAt()))
				assert.Equal(t, u.CreatedAt(), got.CreatedAt())
				otherAfter, err := repo.FindByID(ctx, lastID)
				require.NoError(t, err)
				assert.Equal(t, other, otherAfter)
			})
		})

		t.Run("退会時に渡した削除日時を、マイクロ秒まで保って保存する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				deletedAt := time.Date(2098, time.March, 4, 5, 6, 7, 123456000, time.UTC)
				require.NoError(t, u.MarkAsDeleted(deletedAt))

				require.NoError(t, repo.Update(ctx, u))

				var got time.Time
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx, "SELECT deleted_at FROM users WHERE id = $1", firstID).Scan(&got))
				assert.True(t, deletedAt.Equal(got))
			})
		})

		t.Run("論理削除すると以降FindByIDの対象外になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				require.NoError(t, u.MarkAsDeleted(time.Now()))
				require.NoError(t, repo.Update(ctx, u))

				_, err = repo.FindByID(ctx, firstID)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メールアドレス重複でErrConflictが返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				other, err := repo.FindByID(ctx, lastID)
				require.NoError(t, err)

				err = target.UpdateProfile(user.Profile{
					FirstName:    target.FirstName(),
					LastName:     target.LastName(),
					Email:        other.Email(),
					Phone:        target.Phone(),
					PrefectureID: target.PrefectureID(),
					City:         target.City(),
					Street:       target.Street(),
					Building:     target.Building(),
					PostalCode:   target.PostalCode(),
				}, time.Now())
				require.NoError(t, err)

				err = repo.Update(ctx, target)
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("退会済みのユーザーのUpdateはErrNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				require.NoError(t, u.MarkAsDeleted(time.Now()))
				require.NoError(t, repo.Update(ctx, u))

				require.ErrorIs(t, repo.Update(ctx, u), apperror.ErrNotFound)
			})
		})

		t.Run("存在しないIDのUpdateはErrNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				prefID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344") // シード済み都道府県
				require.NoError(t, err)
				now := time.Now()

				u, err := user.New(uuidtestkit.NewTestFromSalt(t, "missing-update"), user.Attributes{
					FirstName:    "X",
					LastName:     "Y",
					Email:        "missing-update@example.com",
					Phone:        "09000000000",
					PrefectureID: prefID,
					City:         "City",
					Street:       "Street",
					PostalCode:   "100-0001",
					CreatedAt:    now,
					UpdatedAt:    now,
				})
				require.NoError(t, err)

				err = repo.Update(ctx, u)
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}
