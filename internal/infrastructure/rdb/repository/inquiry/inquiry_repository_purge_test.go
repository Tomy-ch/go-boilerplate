package inquiry

import (
	"context"
	"math"
	"slices"
	"testing"

	"go-boilerplate/internal/apperror"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen/field"
)

func withdrawUser(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, testDB))
	result, err := q.User.WithContext(driver.WithQueryName(ctx, "inquiry.test_withdraw_user")).
		Where(q.User.ID.Eq(id)).
		UpdateSimple(q.User.DeletedAt.SetCol(field.NewTime("", "").Now()))
	require.NoError(t, err)
	require.Equal(t, int64(1), result.RowsAffected)
}

func Test_repository_FindUserIDsWithInquiries(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを開始した人と、運営として返信しただけの人を返し、どちらでもない人は返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				replier := takeSeedUser(ctx, t, testDB, 1)
				unrelated := takeSeedUser(ctx, t, testDB, 2)
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindOperator, replier, 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{i.UserID(), replier, unrelated})
				require.NoError(t, err)

				assert.ElementsMatch(t, []uuid.UUID{i.UserID(), replier}, got)
			})
		})

		t.Run("問い合わせを開始してメッセージも複数送った人は1件にまとめる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 2)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{i.UserID()})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{i.UserID()}, got)
			})
		})

		t.Run("引数の上限の65535個を超えるIDを渡しても、問い合わせに関わった人だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				unrelated := takeSeedUser(ctx, t, testDB, 1)
				i := createInquiry(ctx, t, repo, testDB, 0)

				got, err := repo.FindUserIDsWithInquiries(ctx, slices.Repeat([]uuid.UUID{i.UserID(), unrelated}, 32768))
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{i.UserID()}, got)
			})
		})

		t.Run("メッセージが無くても、問い合わせを開始した退会者を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				withdrawUser(ctx, t, testDB, i.UserID())

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{i.UserID()})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{i.UserID()}, got)
			})
		})

		t.Run("問い合わせを開始した人が候補にいなくても、返信しただけの退会者を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				replier := takeSeedUser(ctx, t, testDB, 1)
				i := createInquiry(ctx, t, repo, testDB, 0)
				withdrawUser(ctx, t, testDB, replier)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindOperator, replier, 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{replier})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{replier}, got)
			})
		})

		t.Run("渡していない人は、問い合わせがあっても返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				replier := takeSeedUser(ctx, t, testDB, 1)
				unrelated := takeSeedUser(ctx, t, testDB, 2)
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindOperator, replier, 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{unrelated})
				require.NoError(t, err)

				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})

		t.Run("対象がnilなら、nilでない空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, nil)
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{}, got)
			})
		})

		t.Run("対象が空なら、nilでない空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{}, got)
			})
		})

		t.Run("1つの文で読む", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: observed}

			_, err := observedRepo.FindUserIDsWithInquiries(t.Context(), []uuid.UUID{mustNewUUID(t)})
			require.NoError(t, err)

			assert.Equal(t, []testkit.ObservedQuery{{Name: "inquiry.find_user_ids_with_inquiries", Status: "success"}}, queries)
		})

		t.Run("対象が、1つの文で送れる引数の数より多くても読める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				ids := slices.Repeat([]uuid.UUID{mustNewUUID(t)}, math.MaxUint16)

				got, err := repo.FindUserIDsWithInquiries(ctx, append(ids, i.UserID()))
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{i.UserID()}, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{mustNewUUID(t)})
			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
