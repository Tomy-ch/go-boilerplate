package inquiry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	realtimesq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/realtime"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
)

// TestHistoryCursorContract は、履歴の取得と購読の開始の間に追加された 1 通が失われないことを、
// 実データベース上で確かめます。
//
// 親受入基準 5（History 取得と SSE 接続の間の event を取りこぼさない）のうち、**履歴側の契約**を
// 対象にします。購読側（cursor より後ろを再生すること）は機構の責務で、replay の試験が別に持ちます。
// ここで固定するのは「現在位置を先に読み、その位置を上限にして読む」という手順が、
// 上限より後ろの 1 通を履歴へ混ぜず、かつ client がその 1 通へ到達できる位置を返すことです。
func TestHistoryCursorContract(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	sequences := realtimesq.NewSequenceAllocator(testDB, observability.NewNoopTracerFactory(t))
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現在位置を読んだ後に追加された1通は履歴へ混ざらず位置で辿れる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 7)
				stream := rt.StreamID(i.ID().String())

				// 履歴に載るべき 2 通。
				for range 2 {
					seq, err := sequences.Allocate(ctx, stream)
					require.NoError(t, err)
					require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), int64(seq))))
				}

				// 履歴はまずここで現在位置を読む。
				cursor, ok, err := sequences.Current(ctx, stream)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, rt.Sequence(2), cursor)

				// 現在位置を読んだ後、メッセージを読む前に 1 通増える（取りこぼしが起きるとしたらこの窓）。
				raced, err := sequences.Allocate(ctx, stream)
				require.NoError(t, err)
				require.NoError(t, repo.CreateMessage(ctx, i.ID(), newMessage(t, domaininquiry.AuthorKindUser, i.UserID(), int64(raced))))

				got, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{
					UpToSequence: int64(cursor), Limit: 100,
				})
				require.NoError(t, err)

				// 履歴は現在位置までで閉じており、窓の中で増えた 1 通を含まない。
				require.Len(t, got, 2)
				assert.Equal(t, int64(1), got[0].Sequence())
				assert.Equal(t, int64(2), got[1].Sequence())

				// その 1 通は現在位置より後ろにあるため、client が現在位置から購読を始めれば届く。
				assert.Greater(t, int64(raced), int64(cursor))

				resumed, err := repo.ListMessages(ctx, i.ID(), domaininquiry.HistoryParams{
					AfterSequence: ptr.To(int64(cursor)), UpToSequence: int64(raced), Limit: 100,
				})
				require.NoError(t, err)
				require.Len(t, resumed, 1)
				assert.Equal(t, int64(raced), resumed[0].Sequence())
			})
		})

		t.Run("採番は欠番なく単調に進む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 8)
				stream := rt.StreamID(i.ID().String())

				allocated := make([]int64, 0, 3)
				for range 3 {
					seq, err := sequences.Allocate(ctx, stream)
					require.NoError(t, err)
					allocated = append(allocated, int64(seq))
				}

				assert.Equal(t, []int64{1, 2, 3}, allocated)
			})
		})
	})
}

func TestListCursorContract(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	sequences := realtimesq.NewSequenceAllocator(testDB, observability.NewNoopTracerFactory(t))
	txm := testkit.NewTestTransactionRunner(t)

	const feed = rt.StreamID("list-cursor-contract")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧の後の更新と新規は取得済みの一覧に無く、一覧の位置より後ろ、発券時の位置以下になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearInquiries(ctx, t, testDB)
				base := time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour)
				existing := createInquiry(ctx, t, repo, testDB, 9)
				updateUpdatedAt(ctx, t, repo, existing, base)
				_, err := sequences.Allocate(ctx, feed)
				require.NoError(t, err)

				listed, ok, err := sequences.Current(ctx, feed)
				require.NoError(t, err)
				require.True(t, ok)
				before, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 100})
				require.NoError(t, err)

				updateUpdatedAt(ctx, t, repo, existing, base.Add(2*time.Hour))
				updated, err := sequences.Allocate(ctx, feed)
				require.NoError(t, err)
				added := createInquiry(ctx, t, repo, testDB, 10)
				updateUpdatedAt(ctx, t, repo, added, base.Add(time.Hour))
				created, err := sequences.Allocate(ctx, feed)
				require.NoError(t, err)

				ticket, ok, err := sequences.Current(ctx, feed)
				require.NoError(t, err)
				require.True(t, ok)
				after, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 100})
				require.NoError(t, err)

				require.Equal(t, []uuid.UUID{existing.ID()}, inquiryIDs(before))
				assert.True(t, base.Equal(before[0].UpdatedAt()))
				require.Equal(t, []uuid.UUID{existing.ID(), added.ID()}, inquiryIDs(after))
				assert.True(t, base.Add(2*time.Hour).Equal(after[0].UpdatedAt()))
				assert.Greater(t, updated, listed)
				assert.Greater(t, created, updated)
				assert.Equal(t, created, ticket)
			})
		})

		t.Run("ページの間に先頭へ移った行は同じ境界の次ページから外れ、更新の位置は最初のページの位置より後ろになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearInquiries(ctx, t, testDB)
				base := time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour)
				top := createInquiry(ctx, t, repo, testDB, 9)
				updateUpdatedAt(ctx, t, repo, top, base.Add(2*time.Hour))
				moved := createInquiry(ctx, t, repo, testDB, 10)
				updateUpdatedAt(ctx, t, repo, moved, base.Add(time.Hour))
				rest := createInquiry(ctx, t, repo, testDB, 11)
				updateUpdatedAt(ctx, t, repo, rest, base)
				_, err := sequences.Allocate(ctx, feed)
				require.NoError(t, err)

				firstCursor, _, err := sequences.Current(ctx, feed)
				require.NoError(t, err)
				firstPage, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 1})
				require.NoError(t, err)
				require.Equal(t, []uuid.UUID{top.ID()}, inquiryIDs(firstPage))
				next := domaininquiry.ListParams{
					Cursor: &domaininquiry.Cursor{UpdatedAt: firstPage[0].UpdatedAt(), ID: firstPage[0].ID()},
					Limit:  100,
				}
				unmoved, err := repo.ListForOperator(ctx, next)
				require.NoError(t, err)
				require.Equal(t, []uuid.UUID{moved.ID(), rest.ID()}, inquiryIDs(unmoved))

				updateUpdatedAt(ctx, t, repo, moved, base.Add(3*time.Hour))
				raced, err := sequences.Allocate(ctx, feed)
				require.NoError(t, err)

				secondCursor, _, err := sequences.Current(ctx, feed)
				require.NoError(t, err)
				secondPage, err := repo.ListForOperator(ctx, next)
				require.NoError(t, err)
				reread, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 1})
				require.NoError(t, err)

				assert.Equal(t, []uuid.UUID{rest.ID()}, inquiryIDs(secondPage))
				assert.Equal(t, []uuid.UUID{moved.ID()}, inquiryIDs(reread))
				assert.Greater(t, raced, firstCursor)
				assert.Equal(t, raced, secondCursor)
			})
		})
	})
}

func clearInquiries(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, testDB))
	// 条件の無い削除は DAO が断るので、必ず成り立つ条件を付ける。
	_, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_clear")).Where(q.Inquiry.ID.IsNotNull()).Delete()
	require.NoError(t, err)
}

func inquiryIDs(inquiries []*domaininquiry.Inquiry) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(inquiries))
	for _, i := range inquiries {
		ids = append(ids, i.ID())
	}
	return ids
}
