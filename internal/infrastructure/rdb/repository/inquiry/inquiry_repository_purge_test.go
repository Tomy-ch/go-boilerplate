package inquiry

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
				i := createInquiry(ctx, t, repo, testDB, 0)
				replier := takeSeedUser(ctx, t, testDB, 1)
				unrelated := takeSeedUser(ctx, t, testDB, 2)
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

		t.Run("渡していない人は、問い合わせがあっても返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				replier := takeSeedUser(ctx, t, testDB, 1)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindOperator, replier, 1)))

				got, err := repo.FindUserIDsWithInquiries(ctx, []uuid.UUID{takeSeedUser(ctx, t, testDB, 2)})
				require.NoError(t, err)

				assert.Empty(t, got)
			})
		})

		t.Run("対象が空なら空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createInquiry(ctx, t, repo, testDB, 0)

				got, err := repo.FindUserIDsWithInquiries(ctx, nil)
				require.NoError(t, err)

				assert.Empty(t, got)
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
