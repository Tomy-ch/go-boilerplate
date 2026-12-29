package inquiry

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
)

// newMessage は、指定した位置のメッセージを組み立てます。
// 更新日時を動かさずに値だけが要るため、追加ではなく再構築の入口を使います。
func newMessage(
	t *testing.T,
	kind domaininquiry.AuthorKind,
	subject uuid.UUID,
	seq int64,
) *domaininquiry.Message {
	t.Helper()
	return newMessageWithBody(t, kind, subject, seq, "本文")
}

func newMessageWithBody(
	t *testing.T,
	kind domaininquiry.AuthorKind,
	subject uuid.UUID,
	seq int64,
	body string,
) *domaininquiry.Message {
	t.Helper()
	author, err := domaininquiry.NewAuthor(kind, subject)
	require.NoError(t, err)
	m, err := domaininquiry.ReconstructMessage(mustNewUUID(t), domaininquiry.MessageAttributes{
		Author:   author,
		Body:     body,
		Sequence: seq,
	})
	require.NoError(t, err)
	return m
}

func Test_repository_CreateMessage(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メッセージを登録し送り手ごと再構築できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				m := newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)

				require.NoError(t, repo.CreateMessage(ctx, i.ID(), m))

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 1, Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, m.ID(), got[0].ID())
				assert.Equal(t, domaininquiry.AuthorKindUser, got[0].Author().Kind())
				assert.Equal(t, i.UserID(), got[0].Author().SubjectID())
				assert.Equal(t, int64(1), got[0].Sequence())
			})
		})

		t.Run("メッセージのすべての列を登録し、作成日時はDBの既定値が入る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				operator := takeSeedUser(ctx, t, testDB, 1)
				i := createInquiry(ctx, t, repo, testDB, 0)
				m := newMessageWithBody(t, domaininquiry.AuthorKindOperator, operator, 7, "7 通目の\n「本文」")

				require.NoError(t, repo.CreateMessage(ctx, i.ID(), m))

				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				q := query.Use(driver.Gorm(ctx, testDB))
				row, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.test_take_message")).
					Where(q.InquiryMessage.ID.Eq(m.ID())).Take()
				require.NoError(t, err)
				row.CreatedAt = row.CreatedAt.UTC()
				assert.Equal(t, &model.InquiryMessage{
					ID: m.ID(), InquiryID: i.ID(), AuthorKind: "operator", AuthorSubjectID: operator, Body: m.Body(), StreamSequence: 7,
					CreatedAt: now.UTC(),
				}, row)
			})
		})

		t.Run("回答者のメッセージも種別を保って往復する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 1)
				m := newMessage(t, domaininquiry.AuthorKindOperator, i.UserID(), 1)

				require.NoError(t, repo.CreateMessage(ctx, i.ID(), m))

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 1, Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, domaininquiry.AuthorKindOperator, got[0].Author().Kind())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ問い合わせに同じ位置を二重登録するとConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 2)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))

				err := repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1))
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("存在しない送り手はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)

				err := repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, mustNewUUID(t), 1))
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})
	})
}

func createUserMessages(ctx context.Context, t *testing.T, repo *repository, i *domaininquiry.Inquiry, count int64) {
	t.Helper()
	for seq := range count {
		require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), seq+1)))
	}
}

func Test_repository_ListMessages(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置の昇順で返し上限より後ろは含めない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 3)
				createUserMessages(ctx, t, repo, i, 3)

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 2, Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, int64(1), got[0].Sequence())
				assert.Equal(t, int64(2), got[1].Sequence())
			})
		})

		t.Run("開始位置より後ろだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 4)
				createUserMessages(ctx, t, repo, i, 3)

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{
					AfterSequence: ptr.To(int64(1)), UpToSequence: 3, Limit: 10,
				})
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, int64(2), got[0].Sequence())
			})
		})

		t.Run("ほかの問い合わせのメッセージを混ぜず、上限件数で切る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target, other := createInquiry(ctx, t, repo, testDB, 0), createInquiry(ctx, t, repo, testDB, 1)
				want := make([]uuid.UUID, 0, 3)
				for seq := int64(1); seq <= 3; seq++ {
					m := newMessage(t, domaininquiry.AuthorKindUser, target.UserID(), seq)
					require.NoError(t, repo.CreateMessage(ctx, other.ID(), newMessage(t, domaininquiry.AuthorKindUser, other.UserID(), seq)))
					require.NoError(t, repo.CreateMessage(ctx, target.ID(), m))
					want = append(want, m.ID())
				}

				first, err := repo.ListMessages(ctx, target.ID(), domaininquiry.HistoryParams{UpToSequence: 3, Limit: 2})
				require.NoError(t, err)
				rest, err := repo.ListMessages(ctx, target.ID(), domaininquiry.HistoryParams{
					AfterSequence: ptr.To(int64(2)), UpToSequence: 3, Limit: 2,
				})
				require.NoError(t, err)

				require.Len(t, first, 2)
				require.Len(t, rest, 1)
				assert.Equal(t, want, []uuid.UUID{first[0].ID(), first[1].ID(), rest[0].ID()})
			})
		})

		t.Run("登録と作成日時の順が位置と違っても、位置の昇順に、それぞれの本文を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				first := newMessageWithBody(t, domaininquiry.AuthorKindUser, i.UserID(), 1, "1 通目")
				second := newMessageWithBody(t, domaininquiry.AuthorKindUser, i.UserID(), 2, "2 通目")
				third := newMessageWithBody(t, domaininquiry.AuthorKindUser, i.UserID(), 3, "3 通目")
				for _, m := range []*domaininquiry.Message{third, first, second} {
					require.NoError(t, repo.CreateMessage(ctx, i.ID(), m))
				}
				// 作成日時は 2 通目、1 通目、3 通目の順にし、昇順でも降順でも位置の順と違わせる。
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				q := query.Use(driver.Gorm(ctx, testDB))
				for id, createdAt := range map[uuid.UUID]time.Time{first.ID(): now.Add(time.Hour), third.ID(): now.Add(2 * time.Hour)} {
					_, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.test_set_message_created_at")).
						Where(q.InquiryMessage.ID.Eq(id)).
						UpdateSimple(q.InquiryMessage.CreatedAt.Value(createdAt))
					require.NoError(t, err)
				}
				setReadOnly(ctx, t, testDB)

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 3, Limit: 10})
				require.NoError(t, err)
				require.Len(t, got, 3)
				assert.Equal(t, []uuid.UUID{first.ID(), second.ID(), third.ID()}, []uuid.UUID{got[0].ID(), got[1].ID(), got[2].ID()})
				assert.Equal(t, []string{"1 通目", "2 通目", "3 通目"}, []string{got[0].Body(), got[1].Body(), got[2].Body()})
			})
		})

		t.Run("上限件数が0なら、メッセージがあっても何も返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 1})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("メッセージが無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.ListMessages(ctx, mustNewUUID(t), domaininquiry.HistoryParams{UpToSequence: 10, Limit: 10})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("int32へ収まらない上限件数はエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.ListMessages(ctx, mustNewUUID(t), domaininquiry.HistoryParams{
					UpToSequence: 1, Limit: math.MaxInt32 + 1,
				})
				require.ErrorIs(t, err, safecast.ErrOverflow)
			})
		})

		t.Run("負の上限件数はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.ListMessages(ctx, mustNewUUID(t), domaininquiry.HistoryParams{UpToSequence: 1, Limit: -1})
				require.ErrorIs(t, err, apperror.ErrInternal)
			})
		})

		t.Run("空の本文の行があれば、読めた行も返さずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)
				broken := newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 2)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), 1)))
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), broken))
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.test_clear_body")).
					Where(q.InquiryMessage.ID.Eq(broken.ID())).
					UpdateSimple(q.InquiryMessage.Body.Value(""))
				require.NoError(t, err)

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{UpToSequence: 2, Limit: 10})
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})

		t.Run("取り消し済みならErrCanceled、期限切れならErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()
			params := domaininquiry.HistoryParams{UpToSequence: 1, Limit: 1}

			_, err := repo.ListMessages(canceledContext(t), mustNewUUID(t), params)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			_, err = repo.ListMessages(expiredContext(t), mustNewUUID(t), params)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_rowToMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送り手を列の2つ組から値オブジェクトへ組み直す", func(t *testing.T) {
			t.Parallel()
			id, subjectID := mustNewUUID(t), mustNewUUID(t)
			createdAt := time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC)

			got, err := rowToMessage(&model.InquiryMessage{
				ID:              id,
				InquiryID:       mustNewUUID(t),
				AuthorKind:      "operator",
				AuthorSubjectID: subjectID,
				Body:            "本文",
				StreamSequence:  3,
				CreatedAt:       createdAt,
			})

			require.NoError(t, err)
			assert.Equal(t, id, got.ID())
			assert.Equal(t, domaininquiry.AuthorKindOperator, got.Author().Kind())
			assert.Equal(t, subjectID, got.Author().SubjectID())
			assert.Equal(t, int64(3), got.Sequence())
			assert.Equal(t, createdAt, got.CreatedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// 表の CHECK 制約と NOT NULL がある限り到達しないが、種別の検証はこの関数が
		// 担う境界なので、壊れた行を渡したときにメッセージを組み立てないことを固定する。
		t.Run("既知でない種別の行はErrInternalへ正規化し元の分類は露出しない", func(t *testing.T) {
			t.Parallel()

			_, err := rowToMessage(&model.InquiryMessage{
				ID: mustNewUUID(t), InquiryID: mustNewUUID(t),
				AuthorKind: "admin", AuthorSubjectID: mustNewUUID(t),
				Body: "本文", StreamSequence: 1,
			})
			require.ErrorIs(t, err, apperror.ErrInternal)
			require.NotErrorIs(t, err, domaininquiry.ErrInvalidAuthorKind)
		})

		t.Run("送り手の主体IDが空の行はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			_, err := rowToMessage(&model.InquiryMessage{
				ID: mustNewUUID(t), InquiryID: mustNewUUID(t),
				AuthorKind: "user", AuthorSubjectID: uuid.UUID{},
				Body: "本文", StreamSequence: 1,
			})
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("本文が空の行はErrInternalへ正規化し識別子も落ちる", func(t *testing.T) {
			t.Parallel()

			_, err := rowToMessage(&model.InquiryMessage{
				ID: mustNewUUID(t), InquiryID: mustNewUUID(t),
				AuthorKind: "user", AuthorSubjectID: mustNewUUID(t),
				Body: "", StreamSequence: 1,
			})
			require.ErrorIs(t, err, apperror.ErrInternal)
			_, ok := apperror.MetaFrom(err)
			assert.False(t, ok)
		})
	})
}

func Test_afterSequence(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(ctx context.Context, t *testing.T, sequence *int64) []int64 {
		t.Helper()
		i := createInquiry(ctx, t, repo, testDB, 0)
		createUserMessages(ctx, t, repo, i, 3)
		q := query.Use(driver.Gorm(ctx, testDB))
		rows, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.test_after_sequence")).
			Where(q.InquiryMessage.InquiryID.Eq(i.ID())).
			Where(afterSequence(q, sequence)...).
			Find()
		require.NoError(t, err)
		got := make([]int64, 0, len(rows))
		for _, row := range rows {
			got = append(got, row.StreamSequence)
		}
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置が無ければ絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assert.ElementsMatch(t, []int64{1, 2, 3}, matched(ctx, t, nil))
			})
		})

		t.Run("渡した位置を含めず、それより後ろだけを残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assert.ElementsMatch(t, []int64{3}, matched(ctx, t, ptr.To(int64(2))))
			})
		})
	})
}
