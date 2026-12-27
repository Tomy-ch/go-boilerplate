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
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"
)

// expectAppendSucceeds は、問い合わせが決まった後の追加経路が、同じ tx の中で成功する期待を並べます。
func expectAppendSucceeds(t *testing.T, d deps) {
	t.Helper()
	d.sequences.EXPECT().Allocate(inTx(), gomock.Any()).Return(rt.Sequence(1), nil).Times(2)
	d.repo.EXPECT().CreateMessage(inTx(), gomock.Any(), gomock.Any()).Return(nil)
	d.repo.EXPECT().Update(inTx(), gomock.Any()).Return(nil)
	d.repo.EXPECT().ListMessages(inTx(), gomock.Any(), gomock.Any()).
		Return([]*domaininquiry.Message{newTestMessage(t, domaininquiry.AuthorKindUser, 1)}, nil)
	d.emit.EXPECT().Emit(inTx(), gomock.Any()).Return(uuid.UUID{}, nil).Times(2)
}

// appendCallsInTx は、ロックを取った後の追加が同じ tx の中で行う呼び出しを、行う順に並べて返します。
func appendCallsInTx(
	t *testing.T,
	d deps,
	clk *mock_clock.MockClock,
	i *domaininquiry.Inquiry,
	kind domaininquiry.AuthorKind,
) []any {
	t.Helper()
	return []any{
		d.sequences.EXPECT().Allocate(inTx(), rt.StreamID(i.ID().String())).Return(rt.Sequence(1), nil),
		clk.EXPECT().Now().Return(baseTime),
		d.repo.EXPECT().CreateMessage(inTx(), i.ID(), gomock.Any()).Return(nil),
		d.repo.EXPECT().Update(inTx(), i).Return(nil),
		d.sequences.EXPECT().Allocate(inTx(), feedStreamID).Return(rt.Sequence(1), nil),
		d.repo.EXPECT().ListMessages(inTx(), i.ID(), gomock.Any()).
			Return([]*domaininquiry.Message{newTestMessage(t, kind, 1)}, nil),
		d.emit.EXPECT().Emit(inTx(), gomock.Any()).Return(uuid.UUID{}, nil).Times(2),
	}
}

func Test_usecase_AppendMessage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既存の問い合わせへ追加する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.repo.EXPECT().LockByID(gomock.Any(), i.ID()).Return(i, nil)
			expectAppendSucceeds(t, d)

			view, err := u.AppendMessage(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.NoError(t, err)
			assert.Equal(t, int64(1), view.Sequence)
		})

		t.Run("1つのtxの中で、ロックを取ってから採番し、その後の時刻で更新日時を進める", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			clk := mock_clock.NewMockClock(gomock.NewController(t))
			u.clock = clk
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			gomock.InOrder(append([]any{
				d.repo.EXPECT().FindActiveByUserID(inTx(), userID).Return(i, nil),
				d.repo.EXPECT().LockByID(inTx(), i.ID()).Return(i, nil),
			}, appendCallsInTx(t, d, clk, i, domaininquiry.AuthorKindUser)...)...)

			_, err := u.AppendMessage(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.NoError(t, err)
			assert.Equal(t, baseTime, i.UpdatedAt())
		})

		t.Run("作成が競合しても先に作られた問い合わせへ追加する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			clk := mock_clock.NewMockClock(gomock.NewController(t))
			u.clock = clk
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			gomock.InOrder(append([]any{
				d.repo.EXPECT().FindActiveByUserID(inTx(), userID).Return(nil, apperror.ErrNotFound),
				d.repo.EXPECT().CreateIfAbsent(inTx(), gomock.Any()).Return(i, nil),
			}, appendCallsInTx(t, d, clk, i, domaininquiry.AuthorKindUser)...)...)

			_, err := u.AppendMessage(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成に失敗したら追加しない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			wantErr := xerrors.New("create failed")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)
			d.repo.EXPECT().CreateIfAbsent(gomock.Any(), gomock.Any()).Return(nil, wantErr)

			_, err := u.AppendMessage(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("問い合わせの取得に失敗したらそのまま返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			wantErr := xerrors.New("find failed")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, wantErr)

			_, err := u.AppendMessage(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_usecase_appendForUser(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送り手を利用者として追加する", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.repo.EXPECT().LockByID(gomock.Any(), i.ID()).Return(i, nil)
			var created *domaininquiry.Message
			d.sequences.EXPECT().Allocate(gomock.Any(), gomock.Any()).Return(rt.Sequence(1), nil).Times(2)
			d.repo.EXPECT().CreateMessage(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, _ uuid.UUID, m *domaininquiry.Message) error { created = m; return nil },
			)
			d.repo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			d.repo.EXPECT().ListMessages(gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]*domaininquiry.Message{newTestMessage(t, domaininquiry.AuthorKindUser, 1)}, nil)
			d.emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil).Times(2)

			_, err := u.appendForUser(context.Background(), AppendMessageParams{
				UserID: userID, Subject: "user-john-doe", Body: "本文",
			})

			require.NoError(t, err)
			require.NotNil(t, created)
			assert.Equal(t, domaininquiry.AuthorKindUser, created.Author().Kind())
			assert.Equal(t, userID, created.Author().SubjectID())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを決められなければ追加しない", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			wantErr := xerrors.New("find failed")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, wantErr)

			_, err := u.appendForUser(context.Background(), AppendMessageParams{UserID: userID, Body: "本文"})

			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_usecase_lockOrCreateInquiry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既にあればロックして読み直したものを返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			found := newTestInquiry(t, userID)
			locked, err := domaininquiry.Reconstruct(found.ID(), domaininquiry.Attributes{
				UserID: userID, CreatedAt: found.CreatedAt(), UpdatedAt: found.UpdatedAt().Add(time.Minute),
			})
			require.NoError(t, err)

			gomock.InOrder(
				d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(found, nil),
				d.repo.EXPECT().LockByID(gomock.Any(), found.ID()).Return(locked, nil),
			)

			got, err := u.lockOrCreateInquiry(context.Background(), userID)

			require.NoError(t, err)
			assert.Same(t, locked, got)
		})

		t.Run("無ければ作成して返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")

			var created *domaininquiry.Inquiry
			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)
			d.repo.EXPECT().CreateIfAbsent(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, i *domaininquiry.Inquiry) (*domaininquiry.Inquiry, error) {
					created = i
					return i, nil
				},
			)

			got, err := u.lockOrCreateInquiry(context.Background(), userID)

			require.NoError(t, err)
			assert.Equal(t, created, got)
			assert.Equal(t, userID, got.UserID())
		})

		t.Run("作成が競合したら先に作られたものが返る", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)
			d.repo.EXPECT().CreateIfAbsent(gomock.Any(), gomock.Any()).Return(i, nil)

			got, err := u.lockOrCreateInquiry(context.Background(), userID)

			require.NoError(t, err)
			assert.Equal(t, i, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックの取得に失敗したらそのまま返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			i := newTestInquiry(t, userID)

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(i, nil)
			d.repo.EXPECT().LockByID(gomock.Any(), i.ID()).Return(nil, apperror.ErrNotFound)

			got, err := u.lockOrCreateInquiry(context.Background(), userID)

			require.ErrorIs(t, err, apperror.ErrNotFound)
			assert.Nil(t, got)
		})

		t.Run("競合以外の作成失敗はそのまま返す", func(t *testing.T) {
			t.Parallel()
			u, d := newTestUsecase(t)
			userID := uuidtestkit.NewTestFromSalt(t, "user")
			wantErr := xerrors.New("create failed")

			d.repo.EXPECT().FindActiveByUserID(gomock.Any(), userID).Return(nil, apperror.ErrNotFound)
			d.repo.EXPECT().CreateIfAbsent(gomock.Any(), gomock.Any()).Return(nil, wantErr)

			_, err := u.lockOrCreateInquiry(context.Background(), userID)

			require.ErrorIs(t, err, wantErr)
		})
	})
}
