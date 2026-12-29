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
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	conditionProbeSmall  = "eeeeeeee-8888-4000-8000-000000000001"
	conditionProbeMiddle = "eeeeeeee-8888-4000-8000-000000000002"
	conditionProbeLarge  = "eeeeeeee-8888-4000-8000-000000000003"
	conditionOutsider    = "eeeeeeee-8888-4000-8000-000000000004"
)

var conditionProbeAt = time.Date(2099, time.April, 1, 0, 0, 0, 0, time.UTC)

// findUserRow は、利用者の行を、日時を UTC にそろえて返します。
func findUserRow(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) (model.User, error) {
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_take_row")).Where(q.User.ID.Eq(id)).Take()
	if err != nil {
		return model.User{}, err
	}
	row.CreatedAt, row.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	if row.DeletedAt != nil {
		row.DeletedAt = new(row.DeletedAt.UTC())
	}

	return *row, nil
}

// takeUserRow は、findUserRow の行から、DB が値を決める search_text を空にして返します。
func takeUserRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) model.User {
	t.Helper()

	row, err := findUserRow(ctx, db, id)
	require.NoError(t, err)
	row.SearchText = nil

	return row
}

func clearLastName(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	result, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_clear_last_name")).
		Where(q.User.ID.Eq(id)).
		UpdateSimple(q.User.LastName.Value(""))
	require.NoError(t, err)
	require.Equal(t, int64(1), result.RowsAffected)
}

// insertInvalidUser は、苗字が空の利用者を入れます。deletedAt が nil なら在籍中です。
func insertInvalidUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, deletedAt *time.Time) {
	t.Helper()

	id, err := uuid.Parse("07e5b6d3-0000-4000-8000-000000000000")
	require.NoError(t, err)
	userfixture.InsertUser(ctx, t, db, userfixture.User{ID: id, DeletedAt: deletedAt})
	clearLastName(ctx, t, db, id)
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &repository{
		tracer: tf.Infra(),
		db:     testDB,
	}
	actual := New(testDB, tf)
	assert.Equal(t, expected, actual)
}

// insertFilledUser は、退会済みの利用者を、作成日時の降順で先頭に来るように入れます。
func insertFilledUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver) *user.User {
	t.Helper()

	id, err := uuid.Parse("eeeeeeee-8888-4000-8000-000000000031")
	require.NoError(t, err)
	prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
	require.NoError(t, err)
	createdAt := time.Date(2999, time.January, 2, 3, 4, 5, 6000, time.UTC)
	want, err := user.New(id, user.Attributes{
		FirstName: "FilledFirst", LastName: "FilledLast", Email: "filled@example.com", Phone: "0312345678",
		PrefectureID: prefectureID, City: "FilledCity", Street: "FilledStreet", Building: new("FilledBuilding"),
		PostalCode: "123-4567", CreatedAt: createdAt, UpdatedAt: createdAt.Add(time.Hour), DeletedAt: new(createdAt.Add(2 * time.Hour)),
	})
	require.NoError(t, err)
	userfixture.InsertUser(ctx, t, db, userfixture.User{
		ID: want.ID(), FirstName: want.FirstName(), LastName: want.LastName(), Email: want.Email(), Phone: want.Phone(),
		PrefectureID: want.PrefectureID(), City: want.City(), Street: want.Street(), Building: want.Building(),
		PostalCode: want.PostalCode(), DeletedAt: want.DeletedAt(), CreatedAt: want.CreatedAt(), UpdatedAt: want.UpdatedAt(),
	})
	return want
}

func assertSameUser(t *testing.T, want, got *user.User) {
	t.Helper()

	assert.Equal(t, want.ID(), got.ID())
	assert.Equal(t, want.FirstName(), got.FirstName())
	assert.Equal(t, want.LastName(), got.LastName())
	assert.Equal(t, want.Email(), got.Email())
	assert.Equal(t, want.Phone(), got.Phone())
	assert.Equal(t, want.PrefectureID(), got.PrefectureID())
	assert.Equal(t, want.City(), got.City())
	assert.Equal(t, want.Street(), got.Street())
	assert.Equal(t, want.Building(), got.Building())
	assert.Equal(t, want.PostalCode(), got.PostalCode())
	assert.True(t, want.CreatedAt().Equal(got.CreatedAt()))
	assert.True(t, want.UpdatedAt().Equal(got.UpdatedAt()))
	require.NotNil(t, got.DeletedAt())
	assert.True(t, want.DeletedAt().Equal(*got.DeletedAt()))
}

func Test_repository_FindByActive(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	firstUserID, err := uuid.Parse("eaabee3e-3b7a-4f61-8fa9-030944625e92")
	require.NoError(t, err)

	lastUserID, err := uuid.Parse("550e8400-e29b-41d4-a716-446655440000")
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("activeがnilの場合", func(t *testing.T) {
			t.Parallel()

			t.Run("limitとoffsetを指定した場合、作成順で複数件が取得できる", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(100)
					offset := int32(0)

					actual, err := repo.FindByActive(ctx, nil, limit, offset)
					require.NoError(t, err)

					actualFirst := actual[0]
					actualLast := actual[len(actual)-1]

					assert.Equal(t, firstUserID, actualFirst.ID())
					assert.Equal(t, lastUserID, actualLast.ID())
				})
			})

			t.Run("limit=1でoffset=0の場合先頭のユーザーが取得できる", func(t *testing.T) {
				t.Parallel()

				expectedLength := 1

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(1)
					offset := int32(0)

					actual, err := repo.FindByActive(ctx, nil, limit, offset)
					require.NoError(t, err)
					assert.Len(t, actual, expectedLength)

					assert.Equal(t, firstUserID, actual[0].ID())
				})
			})

			t.Run("limit=1でoffset=49の場合、末尾のユーザーが取得できる", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(1)
					offset := int32(49)

					all, getAllUsersErr := repo.FindByActive(ctx, nil, limit, offset)
					require.NoError(t, getAllUsersErr)
					require.Len(t, all, 1)

					assert.Equal(t, lastUserID, all[0].ID())
				})
			})

			t.Run("limitの件数までを返す", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					actual, err := repo.FindByActive(ctx, nil, 2, 0)
					require.NoError(t, err)
					require.Len(t, actual, 2)
					assert.NotEmpty(t, actual[0].ID())
				})
			})

			t.Run("limit=0の場合、空配列になる", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(0)
					offset := int32(0)
					actual, err := repo.FindByActive(ctx, nil, limit, offset)
					require.NoError(t, err)
					require.Empty(t, actual)
				})
			})

			t.Run("登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					want := insertTiedUsers(ctx, t, testDB).all

					actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
						return repo.FindByActive(ctx, nil, limit, offset)
					})

					assert.Equal(t, want, actual)
				})
			})
		})

		t.Run("activeがtrueの場合", func(t *testing.T) {
			t.Parallel()

			t.Run("limitとoffsetを指定した場合、作成順で複数件が取得できる", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(100)
					offset := int32(0)

					actual, err := repo.FindByActive(ctx, new(true), limit, offset)
					require.NoError(t, err)

					actualFirst := actual[0]
					actualLast := actual[len(actual)-1]

					assert.Equal(t, firstUserID, actualFirst.ID())
					assert.Equal(t, lastUserID, actualLast.ID())
				})
			})

			t.Run("登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					want := insertTiedUsers(ctx, t, testDB).active

					actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
						return repo.FindByActive(ctx, new(true), limit, offset)
					})

					assert.Equal(t, want, actual)
				})
			})

			t.Run("未削除のユーザーだけを返す", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					actual, err := repo.FindByActive(ctx, new(true), 100, 0)
					require.NoError(t, err)
					require.NotEmpty(t, actual)
					for _, u := range actual {
						assert.Nil(t, u.DeletedAt())
					}
				})
			})
		})

		t.Run("activeがfalseの場合", func(t *testing.T) {
			t.Parallel()

			t.Run("limitとoffsetを指定した場合、作成順で複数件が取得できる", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					limit := int32(100)
					offset := int32(0)

					firstUserID, err := uuid.Parse("d711970c-8e86-4875-8a34-e90bd79096a5")
					require.NoError(t, err)

					lastUserID, err := uuid.Parse("e99b0380-522c-4636-a2b6-452acdd7c4ff")
					require.NoError(t, err)

					actual, err := repo.FindByActive(ctx, new(false), limit, offset)
					require.NoError(t, err)

					actualFirst := actual[0]
					actualLast := actual[len(actual)-1]

					assert.Equal(t, firstUserID, actualFirst.ID())
					assert.Equal(t, lastUserID, actualLast.ID())
				})
			})

			t.Run("登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					want := insertTiedUsers(ctx, t, testDB).deleted

					actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
						return repo.FindByActive(ctx, new(false), limit, offset)
					})

					assert.Equal(t, want, actual)
				})
			})

			t.Run("すべての列に値のあるユーザーを、どの値も欠けずに返す", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					want := insertFilledUser(ctx, t, testDB)
					actual, err := repo.FindByActive(ctx, new(false), 1, 0)
					require.NoError(t, err)
					require.Len(t, actual, 1)
					assertSameUser(t, want, actual[0])
				})
			})

			t.Run("削除済みのユーザーだけを返す", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					actual, err := repo.FindByActive(ctx, new(false), 100, 0)
					require.NoError(t, err)
					require.NotEmpty(t, actual)
					for _, u := range actual {
						assert.NotNil(t, u.DeletedAt())
					}
				})
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByActive(ctx, nil, -1, 0)
				require.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("offsetが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByActive(ctx, nil, 10, -1)
				require.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("activeがtrueでlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByActive(ctx, new(true), -1, 0)
				require.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("activeがfalseでlimitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByActive(ctx, new(false), -1, 0)
				require.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("キャンセル済みコンテキストでは、どのactiveでもErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			all, err := repo.FindByActive(ctx, nil, 1, 0)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, all)
			active, err := repo.FindByActive(ctx, new(true), 1, 0)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, active)
			deleted, err := repo.FindByActive(ctx, new(false), 1, 0)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, deleted)
		})

		t.Run("無効なユーザーが挿入されていてもDomain化の時にエラーになる", func(t *testing.T) {
			t.Parallel()

			t.Run("activeがnilの場合", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					insertInvalidUser(ctx, t, testDB, nil)

					res, actualErr := repo.FindByActive(ctx, nil, 100, 0)
					require.Nil(t, res)
					require.ErrorIs(t, actualErr, apperror.ErrInternal)
				})
			})

			t.Run("activeがtrueの場合", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					insertInvalidUser(ctx, t, testDB, nil)

					res, actualErr := repo.FindByActive(ctx, new(true), 100, 0)
					require.Nil(t, res)
					require.ErrorIs(t, actualErr, apperror.ErrInternal)
				})
			})

			t.Run("activeがfalseの場合", func(t *testing.T) {
				t.Parallel()

				txm.WithinTx(func(ctx context.Context) {
					insertInvalidUser(ctx, t, testDB, new(time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)))

					res, actualErr := repo.FindByActive(ctx, new(false), 100, 0)
					require.Nil(t, res)
					require.ErrorIs(t, actualErr, apperror.ErrInternal)
				})
			})
		})
	})
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した値を対応する列へ書き、削除日時はNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID, err := uuid.Parse("123e4567-e89b-12d3-a456-426614174000")
				require.NoError(t, err)
				prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
				require.NoError(t, err)
				userEntity, err := user.New(userID, user.Attributes{
					FirstName:    "Alice",
					LastName:     "Smith",
					Email:        "alice.smith@example.com",
					Phone:        "5555555555",
					PrefectureID: prefectureID,
					City:         "新宿区",
					Street:       "5-5-5",
					Building:     new("Building X"),
					PostalCode:   "160-0022",
					CreatedAt:    time.Date(2020, time.January, 2, 3, 4, 5, 123456000, time.UTC),
					UpdatedAt:    time.Date(2021, time.February, 3, 4, 5, 6, 0, time.UTC),
				})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, userEntity))

				assert.Equal(t, model.User{
					ID:           userID,
					FirstName:    "Alice",
					LastName:     "Smith",
					Email:        "alice.smith@example.com",
					Phone:        "5555555555",
					PrefectureID: prefectureID,
					City:         "新宿区",
					Street:       "5-5-5",
					Building:     new("Building X"),
					PostalCode:   "160-0022",
					CreatedAt:    time.Date(2020, time.January, 2, 3, 4, 5, 123456000, time.UTC),
					UpdatedAt:    time.Date(2021, time.February, 3, 4, 5, 6, 0, time.UTC),
				}, takeUserRow(ctx, t, testDB, userID))
				// NULL を許す列が増えても構造体の比較は通るので、列の一覧も固定する。
				columns, err := testkit.ColumnNames(ctx, testDB, model.TableNameUser)
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{
					"id", "first_name", "last_name", "email", "phone", "prefecture_id", "city", "street", "building",
					"postal_code", "deleted_at", "created_at", "updated_at", "search_text",
				}, columns)
			})
		})

		t.Run("渡した作成日時と更新日時がそのまま入り、建物名が無ければNULLになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := uuidtestkit.NewTestFromSalt(t, "create_timestamps")
				prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
				require.NoError(t, err)
				createdAt := time.Date(2020, time.January, 2, 3, 4, 5, 123456000, time.UTC)
				updatedAt := createdAt.Add(time.Hour)
				userEntity, err := user.New(userID, user.Attributes{
					FirstName: "時刻", LastName: "確認", Email: "create-timestamps@example.com", Phone: "000",
					PrefectureID: prefectureID, City: "市", Street: "1", PostalCode: "000-0000",
					CreatedAt: createdAt, UpdatedAt: updatedAt,
				})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, userEntity))

				got, err := repo.FindByID(ctx, userID)
				require.NoError(t, err)
				assert.True(t, createdAt.Equal(got.CreatedAt()))
				assert.True(t, updatedAt.Equal(got.UpdatedAt()))
				assert.Nil(t, got.Building())
				assert.Nil(t, got.DeletedAt())
			})
		})

		t.Run("作成日時と更新日時がゼロ値でも、DBの既定の時刻に置き換えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID := uuidtestkit.NewTestFromSalt(t, "create_zero_timestamps")
				prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
				require.NoError(t, err)
				userEntity, err := user.New(userID, user.Attributes{
					FirstName: "時刻", LastName: "ゼロ", Email: "create-zero-timestamps@example.com", Phone: "000",
					PrefectureID: prefectureID, City: "市", Street: "1", PostalCode: "000-0000",
				})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, userEntity))

				got, err := repo.FindByID(ctx, userID)
				require.NoError(t, err)
				assert.True(t, got.CreatedAt().IsZero())
				assert.True(t, got.UpdatedAt().IsZero())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("重複するメールアドレスの場合、エラーになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				now := time.Now()
				userID, err := uuid.Parse("123e4567-e89b-12d3-a456-426614174000")
				require.NoError(t, err)
				prefectureID, err := uuid.Parse("a03aaec4-3bd6-4bfb-8e47-2fbfa026d344")
				require.NoError(t, err)

				userEntity, err := user.New(userID, user.Attributes{
					FirstName:    "John",
					LastName:     "Doe",
					Email:        "john.doe@example.com",
					Phone:        "5555555555",
					PrefectureID: prefectureID,
					City:         "新宿区",
					Street:       "5-5-5",
					Building:     new("Building X"),
					PostalCode:   "160-0022",
					CreatedAt:    now,
					UpdatedAt:    now,
				})
				require.NoError(t, err)

				createErr := repo.Create(ctx, userEntity)
				require.ErrorIs(t, createErr, apperror.ErrConflict)
			})
		})
	})
}

func Test_repository_CountByActive(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("active=trueの場合、アクティブなユーザーの件数が取得できる", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.CountByActive(ctx, new(true))
				require.NoError(t, err)
				assert.Equal(t, int64(45), got)
			})
		})
		t.Run("active=falseの場合、非アクティブなユーザーの件数が取得できる", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.CountByActive(ctx, new(false))
				require.NoError(t, err)
				assert.Equal(t, int64(5), got)
			})
		})
		t.Run("active=nilの場合、全ユーザーの件数が取得できる", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.CountByActive(ctx, nil)
				require.NoError(t, err)
				assert.Equal(t, int64(50), got)
			})
		})

		t.Run("同じトランザクションの確定前の在籍中と退会済みの行を件数に反映する", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				insertPurgeUser(ctx, t, testDB, "eeeeeeee-8888-4000-8000-000000000001", nil)
				insertPurgeUser(ctx, t, testDB, "eeeeeeee-8888-4000-8000-000000000002", nil)
				insertPurgeUser(ctx, t, testDB, "eeeeeeee-8888-4000-8000-000000000003", new(time.Now()))

				active, err := repo.CountByActive(ctx, new(true))
				require.NoError(t, err)
				deleted, err := repo.CountByActive(ctx, new(false))
				require.NoError(t, err)
				all, err := repo.CountByActive(ctx, nil)
				require.NoError(t, err)

				assert.Equal(t, int64(47), active)
				assert.Equal(t, int64(6), deleted)
				assert.Equal(t, int64(53), all)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			got, err := repo.CountByActive(ctx, new(true))
			assert.Zero(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_rowToUser(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ユーザー行をドメインエンティティへ変換する", func(t *testing.T) {
			t.Parallel()

			id := uuidtestkit.NewTestFromSalt(t, "row_to_user_id")
			prefectureID := uuidtestkit.NewTestFromSalt(t, "row_to_user_prefecture_id")
			createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			updatedAt := time.Date(2026, time.February, 3, 4, 5, 6, 0, time.UTC)
			deletedAt := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)

			// 同型の氏名・住所・監査時刻は、取り違えを検出できるよう異なる値で対応を固定する。
			got, err := rowToUser(&model.User{
				ID:           id,
				FirstName:    "太郎",
				LastName:     "山田",
				Email:        "taro@example.com",
				Phone:        "09012345678",
				PrefectureID: prefectureID,
				City:         "渋谷区",
				Street:       "1-2-3",
				Building:     ptr.To("サンプルビル 101"),
				PostalCode:   "150-0001",
				CreatedAt:    createdAt,
				UpdatedAt:    updatedAt,
				DeletedAt:    ptr.To(deletedAt),
			})
			require.NoError(t, err)
			assert.Equal(t, id, got.ID())
			assert.Equal(t, "太郎", got.FirstName())
			assert.Equal(t, "山田", got.LastName())
			assert.Equal(t, "taro@example.com", got.Email())
			assert.Equal(t, "09012345678", got.Phone())
			assert.Equal(t, prefectureID, got.PrefectureID())
			assert.Equal(t, "渋谷区", got.City())
			assert.Equal(t, "1-2-3", got.Street())
			require.NotNil(t, got.Building())
			assert.Equal(t, "サンプルビル 101", *got.Building())
			assert.Equal(t, "150-0001", got.PostalCode())
			assert.Equal(t, createdAt, got.CreatedAt())
			assert.Equal(t, updatedAt, got.UpdatedAt())
			require.NotNil(t, got.DeletedAt())
			assert.Equal(t, deletedAt, *got.DeletedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再構築時の検証失敗はErrInternalへ正規化され元の分類は露出しない", func(t *testing.T) {
			t.Parallel()

			// ゼロ値の行は ID が nil のため domain 構築が失敗する。
			entity, err := rowToUser(&model.User{})
			require.Error(t, err)
			require.Nil(t, entity)
			require.ErrorIs(t, err, apperror.ErrInternal)
			require.NotErrorIs(t, err, apperror.ErrValidation)
			require.NotErrorIs(t, err, user.ErrInvalidID)
		})
	})
}

func Test_rowsToUsers(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空スライスは空の列を返す", func(t *testing.T) {
			t.Parallel()

			got, err := rowsToUsers([]*model.User{})

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変換失敗があれば nil とエラーを返す", func(t *testing.T) {
			t.Parallel()

			// ゼロ値の行は ID が nil で rowToUser が失敗する。
			got, err := rowsToUsers([]*model.User{{}})

			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
			require.NoError(t, checkLimit(context.Background(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrCanceled)
		})
	})
}

func Test_checkPage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitとoffsetが0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkPage(context.Background(), 0, 0))
			require.NoError(t, checkPage(context.Background(), 1, 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("limitだけが負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkPage(context.Background(), -1, 0), apperror.ErrInternal)
		})

		t.Run("offsetだけが負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkPage(context.Background(), 0, -1), apperror.ErrInternal)
		})

		t.Run("offsetが負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkPage(ctx, 0, -1), apperror.ErrCanceled)
		})
	})
}

// insertConditionProbes は、在籍中・退会済み・在籍中の 3 人を ID の小さい順に、同じ登録日時で入れ、その ID を返します。
func insertConditionProbes(ctx context.Context, t *testing.T, db driver.DatabaseDriver) []uuid.UUID {
	t.Helper()

	probes := []uuid.UUID{
		insertPurgeUser(ctx, t, db, conditionProbeSmall, nil),
		insertPurgeUser(ctx, t, db, conditionProbeMiddle, &conditionProbeAt),
		insertPurgeUser(ctx, t, db, conditionProbeLarge, nil),
	}
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_set_created_at")).
		Where(q.User.ID.In(probes...)).
		UpdateSimple(q.User.CreatedAt.Value(conditionProbeAt))
	require.NoError(t, err)
	return probes
}

func idStringsOf(rows []*model.User) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID.String()
	}
	return ids
}

func Test_activeConditions(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, active *bool) []string {
		t.Helper()
		var ids []string
		txm.WithinTx(func(ctx context.Context) {
			probes := insertConditionProbes(ctx, t, testDB)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_conditions")).
				Where(q.User.ID.In(probes...)).
				Where(activeConditions(q, active)...).
				Order(q.User.ID).
				Find()
			require.NoError(t, err)
			ids = idStringsOf(rows)
		})
		return ids
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilなら絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall, conditionProbeMiddle, conditionProbeLarge}, matched(t, nil))
		})

		t.Run("trueなら在籍中だけに絞る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall, conditionProbeLarge}, matched(t, new(true)))
		})

		t.Run("falseなら退会済みだけに絞る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeMiddle}, matched(t, new(false)))
		})
	})
}

func Test_keywordConditions(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, keywords ...string) []string {
		t.Helper()
		var ids []string
		txm.WithinTx(func(ctx context.Context) {
			probes := insertConditionProbes(ctx, t, testDB)
			insertPurgeUser(ctx, t, testDB, conditionOutsider, nil)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_conditions")).
				Where(q.User.ID.In(probes...)).
				Where(keywordConditions(q, keywords)...).
				Order(q.User.ID).
				Find()
			require.NoError(t, err)
			ids = idStringsOf(rows)
		})
		return ids
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("語が無ければ、前の条件を満たす行をすべて返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall, conditionProbeMiddle, conditionProbeLarge}, matched(t))
		})

		t.Run("語が1つなら、前の条件も満たす行だけに絞る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeMiddle}, matched(t, conditionProbeMiddle))
			assert.Empty(t, matched(t, conditionOutsider))
		})

		t.Run("語が複数なら、前の条件を満たし、いずれかの語に一致する行に絞る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{conditionProbeSmall, conditionProbeLarge},
				matched(t, conditionProbeSmall, conditionOutsider, conditionProbeLarge),
			)
		})
	})
}

func Test_feedAfter(t *testing.T) {
	t.Parallel()

	middleID, err := uuid.Parse(conditionProbeMiddle)
	require.NoError(t, err)
	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, after *user.FeedCursor) []string {
		t.Helper()
		var ids []string
		txm.WithinTx(func(ctx context.Context) {
			probes := insertConditionProbes(ctx, t, testDB)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_conditions")).
				Where(q.User.ID.In(probes...)).
				Where(feedAfter(q, after)...).
				Order(q.User.ID).
				Find()
			require.NoError(t, err)
			ids = idStringsOf(rows)
		})
		return ids
	}

	cursorAt := func(at time.Time) *user.FeedCursor {
		cursor := user.NewFeedCursor(at, middleID)
		return &cursor
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カーソルが無ければ絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall, conditionProbeMiddle, conditionProbeLarge}, matched(t, nil))
		})

		t.Run("登録日時が同じなら、カーソルより小さいIDだけに絞る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall}, matched(t, cursorAt(conditionProbeAt)))
		})

		t.Run("登録日時がカーソルより前なら、IDに関わらず含める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{conditionProbeSmall, conditionProbeMiddle, conditionProbeLarge},
				matched(t, cursorAt(conditionProbeAt.Add(time.Microsecond))),
			)
		})

		t.Run("登録日時がカーソルより後なら、IDに関わらず除く", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, matched(t, cursorAt(conditionProbeAt.Add(-time.Microsecond))))
		})
	})
}

func Test_idAfter(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(t *testing.T, id *uuid.UUID) []string {
		t.Helper()
		var ids []string
		txm.WithinTx(func(ctx context.Context) {
			probes := insertConditionProbes(ctx, t, testDB)
			q := query.Use(driver.Gorm(ctx, testDB))
			rows, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_conditions")).
				Where(q.User.ID.In(probes...)).
				Where(idAfter(q, id)...).
				Order(q.User.ID).
				Find()
			require.NoError(t, err)
			ids = idStringsOf(rows)
		})
		return ids
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("境界が無ければ絞り込まない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{conditionProbeSmall, conditionProbeMiddle, conditionProbeLarge}, matched(t, nil))
		})

		t.Run("境界より大きいIDだけに絞り、境界そのものは除く", func(t *testing.T) {
			t.Parallel()

			middleID, err := uuid.Parse(conditionProbeMiddle)
			require.NoError(t, err)

			assert.Equal(t, []string{conditionProbeLarge}, matched(t, &middleID))
		})
	})
}
