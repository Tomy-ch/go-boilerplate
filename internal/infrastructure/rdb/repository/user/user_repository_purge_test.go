package user

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// purgeCutoff は、シード済みの論理削除ユーザーを候補に含めないよう、その削除日時より前に置いています。
var purgeCutoff = time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC)

func parseUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

// insertPurgeUser は、deletedAt が nil のとき未削除のユーザーを挿入します。
func insertPurgeUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id string, deletedAt *time.Time) uuid.UUID {
	t.Helper()

	return userfixture.InsertUser(ctx, t, db, userfixture.User{
		ID: parseUUID(t, id), FirstName: "Purge", Email: "purge-" + id + "@example.com", DeletedAt: deletedAt,
	})
}

func countCoupons(ctx context.Context, t *testing.T, db driver.DatabaseDriver, userID uuid.UUID) int64 {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	count, err := q.Coupon.WithContext(driver.WithQueryName(ctx, "user.test_count_coupons")).
		Where(q.Coupon.UserID.Eq(userID)).
		Count()
	require.NoError(t, err)
	return count
}

func Test_repository_FindDeletedBefore(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: lt, db: testDB}

	// ID の昇順が keyset の前進順になるよう、末尾だけが異なる固定 ID を用意する。
	oldest := "eeeeeeee-0000-4000-8000-000000000001"
	middle := "eeeeeeee-0000-4000-8000-000000000002"
	newest := "eeeeeeee-0000-4000-8000-000000000003"
	withinRetention := "eeeeeeee-0000-4000-8000-000000000004"
	notDeleted := "eeeeeeee-0000-4000-8000-000000000005"
	atCutoff := "eeeeeeee-0000-4000-8000-000000000006"

	deletedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	afterCutoff := time.Date(2010, time.January, 1, 0, 0, 0, 0, time.UTC)

	insertFixtures := func(ctx context.Context, t *testing.T) (uuid.UUID, uuid.UUID, uuid.UUID) {
		t.Helper()
		oldestID := insertPurgeUser(ctx, t, testDB, oldest, &deletedAt)
		middleID := insertPurgeUser(ctx, t, testDB, middle, &deletedAt)
		newestID := insertPurgeUser(ctx, t, testDB, newest, &deletedAt)
		insertPurgeUser(ctx, t, testDB, withinRetention, &afterCutoff)
		insertPurgeUser(ctx, t, testDB, notDeleted, nil)
		return oldestID, middleID, newestID
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cutoffより古い論理削除済みユーザーだけをID昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, newestID := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{oldestID, middleID, newestID}, got)
			})
		})

		t.Run("retention内の論理削除済みユーザーと未削除ユーザーは返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFixtures(ctx, t)
				withinID, err := uuid.Parse(withinRetention)
				require.NoError(t, err)
				notDeletedID, err := uuid.Parse(notDeleted)
				require.NoError(t, err)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.NotContains(t, got, withinID)
				assert.NotContains(t, got, notDeletedID)
			})
		})

		t.Run("afterIDを指定するとその境界より後ろだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, newestID := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, &oldestID, 100)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{middleID, newestID}, got)
			})
		})

		t.Run("limitで取得件数を打ち切る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				oldestID, middleID, _ := insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 2)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{oldestID, middleID}, got)
			})
		})

		t.Run("limit=0なら候補があっても空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertFixtures(ctx, t)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 0)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("削除日時の順がIDの順と逆でも、IDの昇順で全候補をたどれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				later := deletedAt.Add(time.Hour)
				latest := deletedAt.Add(2 * time.Hour)
				firstID := insertPurgeUser(ctx, t, testDB, oldest, &latest)
				secondID := insertPurgeUser(ctx, t, testDB, middle, &later)
				thirdID := insertPurgeUser(ctx, t, testDB, newest, &deletedAt)

				firstPage, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 2)
				require.NoError(t, err)
				require.Equal(t, []uuid.UUID{firstID, secondID}, firstPage)

				secondPage, err := repo.FindDeletedBefore(ctx, purgeCutoff, &secondID, 2)
				require.NoError(t, err)
				assert.Equal(t, []uuid.UUID{thirdID}, secondPage)
			})
		})

		t.Run("候補が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertPurgeUser(ctx, t, testDB, notDeleted, nil)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("cutoffちょうどに削除されたユーザーは候補に含まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				atCutoffID := insertPurgeUser(ctx, t, testDB, atCutoff, &purgeCutoff)

				got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
				require.NoError(t, err)

				assert.NotContains(t, got, atCutoffID)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindDeletedBefore(ctx, purgeCutoff, nil, 100)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limitが負数の場合、ErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			got, err := repo.FindDeletedBefore(context.Background(), purgeCutoff, nil, -1)
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}
