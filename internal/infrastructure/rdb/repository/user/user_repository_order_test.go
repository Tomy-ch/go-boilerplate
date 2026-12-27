package user

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tiedUserFirstName = "Tiebreak"
	tiedUserPageSize  = 2
)

type tiedUserIDs struct {
	all, active, deleted []uuid.UUID
}

func tiedUserID(t *testing.T, n int) uuid.UUID {
	t.Helper()

	id, err := uuid.Parse(fmt.Sprintf("ffffffff-0000-4000-8000-%012d", n))
	require.NoError(t, err)
	return id
}

func insertTiedUser(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, createdAt time.Time, deletedAt *time.Time) {
	t.Helper()

	_, err := db.Exec(ctx,
		"INSERT INTO users "+
			"(id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code, created_at, updated_at, deleted_at) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)",
		id,
		tiedUserFirstName,
		"User",
		"tied-"+id.String()+"@example.com",
		"0000000000",
		"a03aaec4-3bd6-4bfb-8e47-2fbfa026d344",
		"City",
		"Street",
		"000-0000",
		createdAt,
		createdAt,
		deletedAt,
	)
	require.NoError(t, err)
}

// insertTiedUsers は、登録日時が同じユーザーを挿入し、期待する並びを返します。
// 並びの指定が欠けたときに期待と食い違うよう、ID の小さい順に挿入し、登録日時の古い行に大きい ID を割り当てます。
func insertTiedUsers(ctx context.Context, t *testing.T, db driver.DBTX) tiedUserIDs {
	t.Helper()

	tied := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	older := tied.Add(-time.Hour)

	for n := 1; n <= 12; n++ {
		createdAt := tied
		if n > 10 {
			createdAt = older
		}
		var deletedAt *time.Time
		if n%2 == 0 {
			deletedAt = &createdAt
		}
		insertTiedUser(ctx, t, db, tiedUserID(t, n), createdAt, deletedAt)
	}

	ids := func(ns ...int) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(ns))
		for _, n := range ns {
			out = append(out, tiedUserID(t, n))
		}
		return out
	}

	return tiedUserIDs{
		all:     ids(10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 12, 11),
		active:  ids(9, 7, 5, 3, 1, 11),
		deleted: ids(10, 8, 6, 4, 2, 12),
	}
}

func collectPagedUserIDs(t *testing.T, total int, fetch func(limit, offset int32) (user.Users, error)) []uuid.UUID {
	t.Helper()

	ids := make([]uuid.UUID, 0, total)
	for offset := int32(0); int(offset) < total; offset += tiedUserPageSize {
		page, err := fetch(tiedUserPageSize, offset)
		require.NoError(t, err)
		require.Len(t, page, tiedUserPageSize)
		for _, u := range page {
			ids = append(ids, u.ID())
		}
	}
	return ids
}

// 直列化を占有したままの Test_repository_SearchByKeyword の中では WithinTx が進まないため、関数を分けています。
func Test_repository_SearchByKeyword_tiedCreatedAt(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("activeがnilの場合、登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertTiedUsers(ctx, t, driver.New(ctx, testDB)).all

				actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
					return repo.SearchByKeyword(ctx, []string{tiedUserFirstName}, nil, limit, offset)
				})

				assert.Equal(t, want, actual)
			})
		})

		t.Run("activeがtrueの場合、登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertTiedUsers(ctx, t, driver.New(ctx, testDB)).active

				actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
					return repo.SearchByKeyword(ctx, []string{tiedUserFirstName}, new(true), limit, offset)
				})

				assert.Equal(t, want, actual)
			})
		})

		t.Run("activeがfalseの場合、登録日時が同じユーザーがページをまたいでも、重複と欠落なくID降順で返る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertTiedUsers(ctx, t, driver.New(ctx, testDB)).deleted

				actual := collectPagedUserIDs(t, len(want), func(limit, offset int32) (user.Users, error) {
					return repo.SearchByKeyword(ctx, []string{tiedUserFirstName}, new(false), limit, offset)
				})

				assert.Equal(t, want, actual)
			})
		})
	})
}
