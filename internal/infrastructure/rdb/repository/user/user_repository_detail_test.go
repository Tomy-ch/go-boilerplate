package user

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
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
		t.Run("存在するIDのユーザーを、全ての項目を写して返す", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				row := takeUserRow(ctx, t, testDB, seededID)

				got, err := repo.FindByID(ctx, seededID)

				require.NoError(t, err)
				assert.Equal(t, seededID, got.ID())
				assert.Equal(t, "Ivy", got.FirstName())
				assert.Equal(t, "Clark", got.LastName())
				assert.Equal(t, "ivy.clark@example.com", got.Email())
				assert.Equal(t, "8888888888", got.Phone())
				assert.Equal(t, "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344", got.PrefectureID().String())
				assert.Equal(t, "鹿児島市", got.City())
				assert.Equal(t, "7-7-7", got.Street())
				assert.Equal(t, new("Building G"), got.Building())
				assert.Equal(t, "890-0001", got.PostalCode())
				assert.Nil(t, got.DeletedAt())
				assert.True(t, row.CreatedAt.Equal(got.CreatedAt()))
				assert.True(t, row.UpdatedAt.Equal(got.UpdatedAt()))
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
				// 作成日時は書かない列なので、集約と違う値を行に入れて確かめる。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err = q.User.WithContext(driver.WithQueryName(ctx, "user.test_set_times")).
					Where(q.User.ID.Eq(firstID)).
					UpdateSimple(
						q.User.CreatedAt.Value(time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)),
						q.User.UpdatedAt.Value(time.Date(2021, time.February, 3, 4, 5, 6, 0, time.UTC)),
					)
				require.NoError(t, err)
				prefectureID, err := uuid.Parse("71e69706-5c1a-4cef-a7cb-c44b8b79c89b")
				require.NoError(t, err)
				require.NotEqual(t, prefectureID, u.PrefectureID())
				otherBefore := takeUserRow(ctx, t, testDB, lastID)
				require.NoError(t, u.UpdateProfile(user.Profile{
					FirstName: "名", LastName: "姓", Email: "update-columns@example.com", Phone: "111",
					PrefectureID: prefectureID, City: "市", Street: "番地", Building: new("棟"), PostalCode: "222-2222",
				}, time.Date(2098, time.January, 2, 3, 4, 5, 0, time.UTC)))

				require.NoError(t, repo.Update(ctx, u))

				assert.Equal(t, model.User{
					ID:           firstID,
					FirstName:    "名",
					LastName:     "姓",
					Email:        "update-columns@example.com",
					Phone:        "111",
					PrefectureID: prefectureID,
					City:         "市",
					Street:       "番地",
					Building:     new("棟"),
					PostalCode:   "222-2222",
					CreatedAt:    time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC),
					UpdatedAt:    time.Date(2098, time.January, 2, 3, 4, 5, 0, time.UTC),
				}, takeUserRow(ctx, t, testDB, firstID))
				assert.Equal(t, otherBefore, takeUserRow(ctx, t, testDB, lastID))
			})
		})

		t.Run("退会時に渡した削除日時を、マイクロ秒まで保って保存し、ほかの列は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				deletedAt := time.Date(2098, time.March, 4, 5, 6, 7, 123456000, time.UTC)
				require.NoError(t, u.MarkAsDeleted(deletedAt))

				want := takeUserRow(ctx, t, testDB, firstID)
				want.DeletedAt, want.UpdatedAt = &deletedAt, deletedAt

				require.NoError(t, repo.Update(ctx, u))

				assert.Equal(t, want, takeUserRow(ctx, t, testDB, firstID))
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

		t.Run("存在しない都道府県のUpdateはErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				u, err := repo.FindByID(ctx, firstID)
				require.NoError(t, err)
				require.NoError(t, u.UpdateProfile(user.Profile{
					FirstName:    u.FirstName(),
					LastName:     u.LastName(),
					Email:        u.Email(),
					Phone:        u.Phone(),
					PrefectureID: uuidtestkit.NewTestFromSalt(t, "missing-prefecture"),
					City:         u.City(),
					Street:       u.Street(),
					Building:     u.Building(),
					PostalCode:   u.PostalCode(),
				}, time.Now()))

				require.ErrorIs(t, repo.Update(ctx, u), apperror.ErrInvalidArgument)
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
