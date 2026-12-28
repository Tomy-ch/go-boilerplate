// Package userfixture は、DB を使う試験が前提にする利用者の行を作ります。
package userfixture

import (
	"cmp"
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/require"
)

const seedPrefectureID = "a03aaec4-3bd6-4bfb-8e47-2fbfa026d344"

// User は、作る利用者の列の値です。ゼロ値の項目は、DB の制約を満たす値で埋めます。
type User struct {
	ID           uuid.UUID
	FirstName    string
	LastName     string
	Email        string
	Phone        string
	PrefectureID uuid.UUID
	City         string
	Street       string
	Building     *string
	PostalCode   string
	DeletedAt    *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// InsertUser は、ctx のトランザクションで利用者を 1 行入れ、ID を返します。
func InsertUser(ctx context.Context, t *testing.T, db driver.DatabaseDriver, u User) uuid.UUID {
	t.Helper()

	u = complete(ctx, t, db, u)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.User.WithContext(driver.WithQueryName(ctx, "userfixture.insert_user")).
		Create(&model.User{
			ID:           u.ID,
			FirstName:    u.FirstName,
			LastName:     u.LastName,
			Email:        u.Email,
			Phone:        u.Phone,
			PrefectureID: u.PrefectureID,
			City:         u.City,
			Street:       u.Street,
			Building:     u.Building,
			PostalCode:   u.PostalCode,
			DeletedAt:    u.DeletedAt,
			CreatedAt:    u.CreatedAt,
			UpdatedAt:    u.UpdatedAt,
		}))

	return u.ID
}

// complete は、ゼロ値の項目を埋めます。作成日時はトランザクションの時刻、更新日時は作成日時です。
func complete(ctx context.Context, t *testing.T, db driver.DatabaseDriver, u User) User {
	t.Helper()

	if u.ID.IsNil() {
		id, err := uuid.New()
		require.NoError(t, err)
		u.ID = id
	}
	if u.PrefectureID.IsNil() {
		id, err := uuid.Parse(seedPrefectureID)
		require.NoError(t, err)
		u.PrefectureID = id
	}
	u.FirstName = cmp.Or(u.FirstName, "Fixture")
	u.LastName = cmp.Or(u.LastName, "User")
	u.Email = cmp.Or(u.Email, "fixture-"+u.ID.String()+"@example.com")
	u.Phone = cmp.Or(u.Phone, "0000000000")
	u.City = cmp.Or(u.City, "City")
	u.Street = cmp.Or(u.Street, "Street")
	u.PostalCode = cmp.Or(u.PostalCode, "000-0000")
	if u.CreatedAt.IsZero() {
		now, err := testkit.TransactionTime(ctx, db)
		require.NoError(t, err)
		u.CreatedAt = now
	}
	if u.UpdatedAt.IsZero() {
		u.UpdatedAt = u.CreatedAt
	}

	return u
}
