package inquiry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/tools/paging"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// newTestCursor は、指定の位置を指す不透明カーソルを組み立てます。
func newTestCursor(t *testing.T, updatedAt time.Time, id uuid.UUID, first int) *paging.Cursor {
	t.Helper()
	encoded := paging.EncodeCursor(updatedAt.Format(time.RFC3339Nano), id.String())
	cursor, err := paging.NewCursor(&encoded, ptr.To(first))
	require.NoError(t, err)
	return cursor
}

// newFirstPageCursor は、先頭ページを指すカーソルを組み立てます。
func newFirstPageCursor(t *testing.T, first int) *paging.Cursor {
	t.Helper()
	cursor, err := paging.NewCursor(nil, ptr.To(first))
	require.NoError(t, err)
	return cursor
}

func newBrokenCursor(t *testing.T) *paging.Cursor {
	t.Helper()
	encoded := paging.EncodeCursor("not-a-time", "not-a-uuid")
	cursor, err := paging.NewCursor(&encoded, ptr.To(10))
	require.NoError(t, err)
	return cursor
}

func newListedInquiry(t *testing.T, salt string, updatedAt time.Time) *domaininquiry.Inquiry {
	t.Helper()
	i, err := domaininquiry.Reconstruct(uuidtestkit.NewTestFromSalt(t, salt), domaininquiry.Attributes{
		UserID:    uuidtestkit.NewTestFromSalt(t, salt+"-user"),
		CreatedAt: baseTime.Add(-time.Hour),
		UpdatedAt: updatedAt,
	})
	require.NoError(t, err)
	return i
}

func Test_usecase_ListInquiries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("feedの現在位置を先に読んでから、先頭ページを更新日時の新しい順で返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			i := newTestInquiry(t, uuidtestkit.NewTestFromSalt(t, "user"))

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), authz.ActionInquiryList, gomock.Any()).Return(nil)
			gomock.InOrder(
				d.sequences.EXPECT().Current(gomock.Any(), feedStreamID).Return(rt.Sequence(42), true, nil),
				d.repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).
					Return([]*domaininquiry.Inquiry{i}, nil),
			)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 10),
			})

			require.NoError(t, err)
			require.Len(t, view.Items, 1)
			assert.Equal(t, i.ID(), view.Items[0].ID)
			assert.Nil(t, view.NextCursor)
			assert.Equal(t, int64(42), view.StreamCursor)
		})

		t.Run("feedがまだ採番されていなければ、空の一覧でも位置0を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(7), false, nil)
			d.repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).Return(nil, nil)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 10),
			})

			require.NoError(t, err)
			assert.Empty(t, view.Items)
			assert.Equal(t, int64(0), view.StreamCursor)
		})

		t.Run("上限を超えたら切り詰めて、残した最後の行を指す次ページのカーソルを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			first := newListedInquiry(t, "first", baseTime)
			second := newListedInquiry(t, "second", baseTime.Add(-time.Microsecond))
			third := newListedInquiry(t, "third", baseTime.Add(-time.Minute))

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(42), true, nil)
			d.repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).
				Return([]*domaininquiry.Inquiry{first, second, third}, nil)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 2),
			})

			require.NoError(t, err)
			assert.Equal(t, []InquirySummaryView{
				{ID: first.ID(), UserID: first.UserID(), CreatedAt: first.CreatedAt(), UpdatedAt: first.UpdatedAt()},
				{ID: second.ID(), UserID: second.UserID(), CreatedAt: second.CreatedAt(), UpdatedAt: second.UpdatedAt()},
			}, view.Items)
			require.NotNil(t, view.NextCursor)
			next, err := paging.NewCursor(view.NextCursor, nil)
			require.NoError(t, err)
			boundary, err := decodeInquiryCursor(next)
			require.NoError(t, err)
			require.NotNil(t, boundary)
			assert.Equal(t, second.ID(), boundary.ID)
			assert.True(t, second.UpdatedAt().Equal(boundary.UpdatedAt))
			assert.Equal(t, int64(42), view.StreamCursor)
		})

		t.Run("続きのページが上限ちょうどで終われば、全件を返し次ページのカーソルは返さない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			first := newListedInquiry(t, "first", baseTime.Add(-time.Minute))
			second := newListedInquiry(t, "second", baseTime.Add(-2*time.Minute))
			boundaryID := uuidtestkit.NewTestFromSalt(t, "boundary")

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(42), true, nil)
			d.repo.EXPECT().ListForOperator(gomock.Any(), domaininquiry.ListParams{
				Cursor: &domaininquiry.Cursor{UpdatedAt: baseTime, ID: boundaryID},
				Limit:  3,
			}).Return([]*domaininquiry.Inquiry{first, second}, nil)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newTestCursor(t, baseTime, boundaryID, 2),
			})

			require.NoError(t, err)
			require.Len(t, view.Items, 2)
			assert.Equal(t, first.ID(), view.Items[0].ID)
			assert.Equal(t, second.ID(), view.Items[1].ID)
			assert.Nil(t, view.NextCursor)
		})

		t.Run("ゼロ値のカーソルで行が返っても、空の一覧とfeedの現在位置を返し次ページのカーソルは返さない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(42), true, nil)
			d.repo.EXPECT().ListForOperator(gomock.Any(), domaininquiry.ListParams{Limit: 1}).
				Return([]*domaininquiry.Inquiry{newListedInquiry(t, "first", baseTime)}, nil)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: &paging.Cursor{},
			})

			require.NoError(t, err)
			assert.Empty(t, view.Items)
			assert.Nil(t, view.NextCursor)
			assert.Equal(t, int64(42), view.StreamCursor)
		})

		t.Run("カーソルを渡すと、feedの現在位置を先に読み、境界を解いてリポジトリへ伝える", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			boundaryID := uuidtestkit.NewTestFromSalt(t, "boundary")

			var captured domaininquiry.ListParams
			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			gomock.InOrder(
				d.sequences.EXPECT().Current(gomock.Any(), feedStreamID).Return(rt.Sequence(42), true, nil),
				d.repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, params domaininquiry.ListParams) ([]*domaininquiry.Inquiry, error) {
						captured = params
						return nil, nil
					},
				),
			)

			view, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newTestCursor(t, baseTime, boundaryID, 10),
			})

			require.NoError(t, err)
			require.NotNil(t, captured.Cursor)
			assert.Equal(t, boundaryID, captured.Cursor.ID)
			assert.True(t, baseTime.Equal(captured.Cursor.UpdatedAt))
			assert.Equal(t, 11, captured.Limit)
			assert.Equal(t, int64(42), view.StreamCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可が拒否された場合は読まない", func(t *testing.T) {
			t.Parallel()

			authn := newResolvedAuthn(t, uuidtestkit.NewTestFromSalt(t, "caller"))
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			u, d := newTestUsecase(t)

			d.authz.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionInquiryList, authz.NewResource("inquiry", nil)).
				Return(denied)

			actual, err := u.ListInquiries(context.Background(), authn, ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 10),
			})

			require.ErrorIs(t, err, denied)
			assert.Nil(t, actual)
		})

		t.Run("カーソルがnilなら、位置も一覧も読まずErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("認可が拒否された場合、カーソルがnilでも認可のエラーを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(apperror.ErrPermissionDenied)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{})

			require.ErrorIs(t, err, apperror.ErrPermissionDenied)
		})

		t.Run("認可が拒否された場合、カーソルが壊れていても認可のエラーを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return(apperror.ErrPermissionDenied)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newBrokenCursor(t),
			})

			require.ErrorIs(t, err, apperror.ErrPermissionDenied)
		})

		t.Run("ページングのカーソルが壊れていれば、位置も一覧も読まない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newBrokenCursor(t),
			})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("feedの位置を読めなければ、一覧を読まずに失敗を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			wantErr := xerrors.New("current failed")

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(0), false, wantErr)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 10),
			})

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("読み出しの失敗をそのまま返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			wantErr := xerrors.New("list failed")

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(42), true, nil)
			d.repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).Return(nil, wantErr)

			_, err := u.ListInquiries(context.Background(), newTestAuthn(t), ListInquiriesParams{
				Cursor: newFirstPageCursor(t, 10),
			})

			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_usecase_GetInquiryHistory(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した問い合わせの履歴を返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			i := newTestInquiry(t, uuidtestkit.NewTestFromSalt(t, "user"))

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), authz.ActionInquiryReadAll, gomock.Any()).Return(nil)
			d.repo.EXPECT().FindByID(gomock.Any(), i.ID()).Return(i, nil)
			d.sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(1), true, nil)
			d.repo.EXPECT().ListMessages(gomock.Any(), i.ID(), gomock.Any()).
				Return([]*domaininquiry.Message{newTestMessage(t, domaininquiry.AuthorKindOperator, 1)}, nil)

			view, err := u.GetInquiryHistory(context.Background(), newTestAuthn(t), OperatorHistoryParams{
				InquiryID: i.ID(),
			})

			require.NoError(t, err)
			assert.Len(t, view.Messages, 1)
			assert.Equal(t, int64(1), view.StreamCursor)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない問い合わせはNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.repo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(nil, apperror.ErrNotFound)

			_, err := u.GetInquiryHistory(context.Background(), newTestAuthn(t), OperatorHistoryParams{
				InquiryID: uuidtestkit.NewTestFromSalt(t, "missing"),
			})

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("認可が拒否された場合は読まない", func(t *testing.T) {
			t.Parallel()

			authn := newResolvedAuthn(t, uuidtestkit.NewTestFromSalt(t, "caller"))
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			u, d := newTestUsecase(t)

			d.authz.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionInquiryReadAll, authz.NewResource("inquiry", nil)).
				Return(denied)

			actual, err := u.GetInquiryHistory(context.Background(), authn, OperatorHistoryParams{})

			require.ErrorIs(t, err, denied)
			assert.Nil(t, actual)
		})
	})
}

func Test_usecase_Reply(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送り手を回答者として追加する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			i := newTestInquiry(t, uuidtestkit.NewTestFromSalt(t, "user"))
			operatorID := uuidtestkit.NewTestFromSalt(t, "operator")
			authn := newResolvedAuthn(t, operatorID)

			var created *domaininquiry.Message
			d.authz.EXPECT().Authorize(gomock.Any(), authn, authz.ActionInquiryReply, gomock.Any()).Return(nil)
			d.repo.EXPECT().LockByID(gomock.Any(), i.ID()).Return(i, nil)
			d.sequences.EXPECT().Allocate(gomock.Any(), gomock.Any()).Return(rt.Sequence(2), nil).Times(2)
			d.repo.EXPECT().CreateMessage(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ uuid.UUID, m *domaininquiry.Message) error { created = m; return nil },
			)
			d.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			d.repo.EXPECT().ListMessages(gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]*domaininquiry.Message{newTestMessage(t, domaininquiry.AuthorKindOperator, 2)}, nil)
			d.emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil).Times(2)

			view, err := u.Reply(context.Background(), authn, ReplyParams{InquiryID: i.ID(), Body: "確認します"})

			require.NoError(t, err)
			assert.Equal(t, "operator", view.AuthorKind)
			require.NotNil(t, created)
			assert.Equal(t, domaininquiry.AuthorKindOperator, created.Author().Kind())
			assert.Equal(t, operatorID, created.Author().SubjectID())
		})

		t.Run("認可の後に始めた1つのtxの中で、ロックを取ってから採番し、その後の時刻で更新日時を進める", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			clk := mock_clock.NewMockClock(gomock.NewController(t))
			u.clock = clk
			i := newTestInquiry(t, uuidtestkit.NewTestFromSalt(t, "user"))

			gomock.InOrder(append([]any{
				d.authz.EXPECT().Authorize(gomock.Not(inTx()), gomock.Any(), authz.ActionInquiryReply, gomock.Any()).Return(nil),
				d.repo.EXPECT().LockByID(inTx(), i.ID()).Return(i, nil),
			}, appendCallsInTx(t, d, clk, i, domaininquiry.AuthorKindOperator)...)...)

			_, err := u.Reply(
				context.Background(),
				newResolvedAuthn(t, uuidtestkit.NewTestFromSalt(t, "operator")),
				ReplyParams{InquiryID: i.ID(), Body: "確認します"},
			)

			require.NoError(t, err)
			assert.Equal(t, baseTime, i.UpdatedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可が拒否された場合、内部IDが未解決でも認可のエラーを返して追加しない", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			u, d := newTestUsecase(t)

			d.authz.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionInquiryReply, authz.NewResource("inquiry", nil)).
				Return(denied)

			actual, err := u.Reply(context.Background(), authn, ReplyParams{Body: "確認します"})

			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("問い合わせが無ければ採番せずNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			inquiryID := uuidtestkit.NewTestFromSalt(t, "inquiry")

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			d.repo.EXPECT().LockByID(gomock.Any(), inquiryID).Return(nil, apperror.ErrNotFound)

			_, err := u.Reply(
				context.Background(),
				newResolvedAuthn(t, uuidtestkit.NewTestFromSalt(t, "operator")),
				ReplyParams{InquiryID: inquiryID, Body: "確認します"},
			)

			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("認可が通っても内部IDが未解決なら、トランザクションを始めずErrUserIDUnresolvedを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			u.txm = mock_tx.NewMockManager(gomock.NewController(t))

			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			_, err := u.Reply(context.Background(), newTestAuthn(t), ReplyParams{Body: "確認します"})

			require.ErrorIs(t, err, authbd.ErrUserIDUnresolved)
		})
	})
}

func Test_usecase_authorize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者を持たないリソースとして問い合わせる", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)

			var captured *authz.Resource
			d.authz.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ any, _ authz.Action, resource *authz.Resource) error {
					captured = resource
					return nil
				},
			)

			require.NoError(t, u.authorize(context.Background(), newTestAuthn(t), authz.ActionInquiryList))
			require.NotNil(t, captured)
			assert.Nil(t, captured.OwnerID())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認証主体が無ければ未認証を返す", func(t *testing.T) {
			t.Parallel()
			u, _ := newTestUsecase(t)

			err := u.authorize(context.Background(), nil, authz.ActionInquiryList)

			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})
	})
}

func Test_decodeInquiryCursor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キー列を境界へ解く", func(t *testing.T) {
			t.Parallel()
			id := uuidtestkit.NewTestFromSalt(t, "boundary")

			got, err := decodeInquiryCursor(newTestCursor(t, baseTime, id, 10))

			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, id, got.ID)
			assert.True(t, baseTime.Equal(got.UpdatedAt))
		})

		t.Run("先頭ページでは境界なしを返す", func(t *testing.T) {
			t.Parallel()

			got, err := decodeInquiryCursor(newFirstPageCursor(t, 10))

			require.NoError(t, err)
			assert.Nil(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーの個数が合わなければ不正引数を返す", func(t *testing.T) {
			t.Parallel()
			encoded := paging.EncodeCursor("only-one-key")
			cursor, err := paging.NewCursor(&encoded, ptr.To(10))
			require.NoError(t, err)

			_, err = decodeInquiryCursor(cursor)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("更新日時が解釈できなければ不正引数を返す", func(t *testing.T) {
			t.Parallel()
			encoded := paging.EncodeCursor("not-a-time", uuidtestkit.NewTestFromSalt(t, "boundary").String())
			cursor, err := paging.NewCursor(&encoded, ptr.To(10))
			require.NoError(t, err)

			_, err = decodeInquiryCursor(cursor)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})

		t.Run("IDが解釈できなければ不正引数を返す", func(t *testing.T) {
			t.Parallel()
			encoded := paging.EncodeCursor(baseTime.Format(time.RFC3339Nano), "not-a-uuid")
			cursor, err := paging.NewCursor(&encoded, ptr.To(10))
			require.NoError(t, err)

			_, err = decodeInquiryCursor(cursor)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
		})
	})
}

func Test_encodeInquiryCursor(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾の更新日時とIDから解き直せるカーソルを作る", func(t *testing.T) {
			t.Parallel()
			i := newTestInquiry(t, uuidtestkit.NewTestFromSalt(t, "user"))

			encoded := encodeInquiryCursor(i)

			cursor, err := paging.NewCursor(&encoded, ptr.To(10))
			require.NoError(t, err)
			decoded, err := decodeInquiryCursor(cursor)
			require.NoError(t, err)
			require.NotNil(t, decoded)
			assert.Equal(t, i.ID(), decoded.ID)
			assert.True(t, i.UpdatedAt().Equal(decoded.UpdatedAt))
		})
	})
}
