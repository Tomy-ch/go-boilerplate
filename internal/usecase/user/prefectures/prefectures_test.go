package prefectures

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/domain/prefecture"
	mock_prefecture "go-boilerplate/internal/domain/prefecture/mock"
	"go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func newUser(t *testing.T, salt string, prefectureID uuid.UUID) *user.User {
	t.Helper()

	now := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	u, err := user.New(uuidtestkit.NewTestFromSalt(t, salt), user.Attributes{
		FirstName:    "first_name",
		LastName:     "last_name",
		Email:        salt + "@example.com",
		Phone:        "phone_number",
		PrefectureID: prefectureID,
		City:         "city_name",
		Street:       "town_address",
		PostalCode:   "150-0001",
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	require.NoError(t, err)
	return u
}

func TestMapByUsers(t *testing.T) {
	t.Parallel()

	tokyoID := uuidtestkit.NewTestFromSalt(t, "map_by_users_tokyo")
	osakaID := uuidtestkit.NewTestFromSalt(t, "map_by_users_osaka")
	tokyo, err := prefecture.New(tokyoID, "東京都", 13)
	require.NoError(t, err)
	osaka, err := prefecture.New(osakaID, "大阪府", 27)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDを利用者の順のまま重複も除かずに渡し、IDをキーにして返す", func(t *testing.T) {
			t.Parallel()

			us := user.Users{newUser(t, "u1", osakaID), newUser(t, "u2", tokyoID), newUser(t, "u3", osakaID)}
			repo := mock_prefecture.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{osakaID, tokyoID, osakaID}).
				Return(prefecture.Prefectures{tokyo, osaka}, nil)

			got, err := MapByUsers(context.Background(), observability.NewNoopTracerFactory(t).Usecase(), repo, us)

			require.NoError(t, err)
			assert.Equal(t, map[uuid.UUID]*prefecture.Prefecture{tokyoID: tokyo, osakaID: osaka}, got)
		})

		t.Run("見つからない都道府県はキーに現れない", func(t *testing.T) {
			t.Parallel()

			us := user.Users{newUser(t, "u1", osakaID), newUser(t, "u2", tokyoID)}
			repo := mock_prefecture.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{osakaID, tokyoID}).Return(prefecture.Prefectures{tokyo}, nil)

			got, err := MapByUsers(context.Background(), observability.NewNoopTracerFactory(t).Usecase(), repo, us)

			require.NoError(t, err)
			assert.Equal(t, map[uuid.UUID]*prefecture.Prefecture{tokyoID: tokyo}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得のエラーをそのまま返す", func(t *testing.T) {
			t.Parallel()

			expected := testkit.ExpectedDBError()
			repo := mock_prefecture.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().FindByIDs(gomock.Any(), []uuid.UUID{tokyoID}).Return(nil, expected)

			got, err := MapByUsers(
				context.Background(), observability.NewNoopTracerFactory(t).Usecase(), repo, user.Users{newUser(t, "u1", tokyoID)},
			)

			require.ErrorIs(t, err, expected)
			assert.Nil(t, got)
		})
	})
}
