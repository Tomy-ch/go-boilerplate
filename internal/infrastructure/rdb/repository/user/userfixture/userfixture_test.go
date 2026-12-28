package userfixture

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const userID = "f1f1f1f1-0000-4000-8000-000000000001"

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)

	return id
}

func TestInsertUser(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	readUser := func(ctx context.Context, t *testing.T, id uuid.UUID) *model.User {
		t.Helper()
		q := query.Use(driver.Gorm(ctx, testDB))
		row, err := q.User.WithContext(driver.WithQueryName(ctx, "userfixture_test.read_user")).
			Where(q.User.ID.Eq(id)).Take()
		require.NoError(t, err)

		return row
	}

	deleteOnCleanup := func(t *testing.T, ids *[]uuid.UUID) {
		t.Helper()
		t.Cleanup(func() {
			ctx := context.Background()
			q := query.Use(driver.Gorm(ctx, testDB))
			_, err := q.User.WithContext(driver.WithQueryName(ctx, "userfixture_test.delete_left")).Where(q.User.ID.In(*ids...)).Delete()
			assert.NoError(t, err)
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した値を、同じ名前の列に入れ、IDを返す", func(t *testing.T) {
			t.Parallel()

			createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 6000, time.UTC)
			deleteOnCleanup(t, &[]uuid.UUID{mustParse(t, userID)})
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				id := InsertUser(ctx, t, testDB, User{
					ID: mustParse(t, userID), FirstName: "First", LastName: "Last", Email: "mail@example.com", Phone: "0312345678",
					PrefectureID: mustParse(t, "e60e8b94-8505-4fef-ab41-8712860a08f7"), City: "Town", Street: "Road", Building: new("Tower"),
					PostalCode: "123-4567", DeletedAt: new(createdAt.Add(2 * time.Hour)),
					CreatedAt: createdAt, UpdatedAt: createdAt.Add(time.Hour),
				})

				got := readUser(ctx, t, id)

				assert.Equal(t, userID, id.String())
				assert.Equal(t, userID, got.ID.String())
				assert.Equal(t, "First", got.FirstName)
				assert.Equal(t, "Last", got.LastName)
				assert.Equal(t, "mail@example.com", got.Email)
				assert.Equal(t, "0312345678", got.Phone)
				assert.Equal(t, "e60e8b94-8505-4fef-ab41-8712860a08f7", got.PrefectureID.String())
				assert.Equal(t, "Town", got.City)
				assert.Equal(t, "Road", got.Street)
				assert.Equal(t, new("Tower"), got.Building)
				assert.Equal(t, "123-4567", got.PostalCode)
				require.NotNil(t, got.DeletedAt)
				assert.Equal(t, "2026-01-02T05:04:05.000006Z", got.DeletedAt.UTC().Format(time.RFC3339Nano))
				assert.Equal(t, "2026-01-02T03:04:05.000006Z", got.CreatedAt.UTC().Format(time.RFC3339Nano))
				assert.Equal(t, "2026-01-02T04:04:05.000006Z", got.UpdatedAt.UTC().Format(time.RFC3339Nano))
			})
		})

		t.Run("項目を省くと、退会していない別々の利用者を、トランザクションの時刻で作る", func(t *testing.T) {
			t.Parallel()

			var ids []uuid.UUID
			deleteOnCleanup(t, &ids)
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				ids = append(ids, InsertUser(ctx, t, testDB, User{}))
				ids = append(ids, InsertUser(ctx, t, testDB, User{}))

				require.NotEqual(t, ids[0], ids[1])
				got := readUser(ctx, t, ids[0])
				assert.Nil(t, got.DeletedAt)
				assert.Equal(t, "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344", got.PrefectureID.String())
				assert.True(t, now.Equal(got.CreatedAt))
				assert.True(t, now.Equal(got.UpdatedAt))
			})

			q := query.Use(driver.Gorm(t.Context(), testDB))
			left, err := q.User.WithContext(driver.WithQueryName(t.Context(), "userfixture_test.count_left")).
				Where(q.User.ID.In(ids...)).Count()
			require.NoError(t, err)
			assert.Zero(t, left, "渡したトランザクションの外で行を確定させている")
		})
	})
}

func Test_complete(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成日時だけを渡すと、更新日時だけをいまの時刻で埋める", func(t *testing.T) {
			t.Parallel()

			createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)

				got := complete(ctx, t, testDB, User{CreatedAt: createdAt})

				assert.Equal(t, createdAt, got.CreatedAt)
				assert.Equal(t, now, got.UpdatedAt)
			})
		})
	})
}
