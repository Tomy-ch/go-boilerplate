package inquiry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	domaininquiry "go-boilerplate/internal/domain/inquiry"
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"
	mock_user "go-boilerplate/internal/domain/user/mock"
	"go-boilerplate/internal/observability"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	"go-boilerplate/internal/usecase/boundary/tx"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	mock_ucrealtime "go-boilerplate/internal/usecase/realtime/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
)

// baseTime は、テストで用いる基準時刻です。
var baseTime = time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC)

// deps は、テストで差し替える依存の束です。
type deps struct {
	repo      *mock_inquiry.MockRepository
	userRepo  *mock_user.MockRepository
	sequences *mock_realtime.MockSequenceAllocator
	emit      *mock_outbox.MockEmitUsecase
	tickets   *mock_ucrealtime.MockTicketIssuer
	authz     *mock_authz.MockAuthorizer
}

// txMarkKey は、newPassthroughTx が tx の中の context に付ける印のキーです。
type txMarkKey struct{}

// txMark は、何本目の tx かと、その tx がまだ終わっていないかを表します。
type txMark struct {
	number int
	active bool
}

// newTestUsecase は、すべての依存をモックにしたユースケースを組み立てます。
func newTestUsecase(t *testing.T) (*usecase, deps) {
	t.Helper()
	ctrl := gomock.NewController(t)
	d := deps{
		repo:      mock_inquiry.NewMockRepository(ctrl),
		userRepo:  mock_user.NewMockRepository(ctrl),
		sequences: mock_realtime.NewMockSequenceAllocator(ctrl),
		emit:      mock_outbox.NewMockEmitUsecase(ctrl),
		tickets:   mock_ucrealtime.NewMockTicketIssuer(ctrl),
		authz:     mock_authz.NewMockAuthorizer(ctrl),
	}

	return &usecase{
		txm:        newPassthroughTx(t),
		clock:      clocktestkit.NewMockClock(t, baseTime),
		repo:       d.repo,
		userRepo:   d.userRepo,
		sequences:  d.sequences,
		emit:       d.emit,
		tickets:    d.tickets,
		authorizer: d.authz,
		tracer:     observability.NewMockUsecaseLayerTracer(t),
	}, d
}

// inTx は、終わっていない 1 本目の tx の context だけに一致します。
func inTx() gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool {
		mark, ok := ctx.Value(txMarkKey{}).(*txMark)
		return ok && mark.active && mark.number == 1
	})
}

// newPassthroughTx は、渡された関数を、txMark を付けた context でそのまま実行する tx マネージャを組み立てます。
func newPassthroughTx(t *testing.T) tx.Manager {
	t.Helper()
	started := 0
	m := mock_tx.NewMockManager(gomock.NewController(t))
	m.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error {
			started++
			mark := &txMark{number: started, active: true}
			defer func() { mark.active = false }()
			return fn(context.WithValue(ctx, txMarkKey{}, mark))
		},
	).AnyTimes()
	return m
}

// newTestInquiry は、永続化済みの問い合わせを組み立てます。
func newTestInquiry(t *testing.T, userID uuid.UUID) *domaininquiry.Inquiry {
	t.Helper()
	i, err := domaininquiry.Reconstruct(uuidtestkit.NewTestFromSalt(t, "inquiry"), domaininquiry.Attributes{
		UserID:    userID,
		CreatedAt: baseTime.Add(-time.Hour),
		UpdatedAt: baseTime.Add(-time.Hour),
	})
	require.NoError(t, err)
	return i
}

// newTestMessage は、指定した位置の永続化済みメッセージを組み立てます。
func newTestMessage(t *testing.T, kind domaininquiry.AuthorKind, sequence int64) *domaininquiry.Message {
	t.Helper()
	author, err := domaininquiry.NewAuthor(kind, uuidtestkit.NewTestFromSalt(t, "subject"))
	require.NoError(t, err)
	m, err := domaininquiry.ReconstructMessage(
		uuidtestkit.NewTestFromSalt(t, "message"),
		domaininquiry.MessageAttributes{
			Author:    author,
			Body:      "本文",
			Sequence:  sequence,
			CreatedAt: baseTime,
		},
	)
	require.NoError(t, err)
	return m
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したユースケースを生成する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			d := Deps{
				Txm:        mock_tx.NewMockManager(ctrl),
				Clock:      clocktestkit.NewMockClock(t, baseTime),
				Repo:       mock_inquiry.NewMockRepository(ctrl),
				UserRepo:   mock_user.NewMockRepository(ctrl),
				Sequences:  mock_realtime.NewMockSequenceAllocator(ctrl),
				Emit:       mock_outbox.NewMockEmitUsecase(ctrl),
				Tickets:    mock_ucrealtime.NewMockTicketIssuer(ctrl),
				Authorizer: mock_authz.NewMockAuthorizer(ctrl),
				Tracer:     observability.NewNoopTracerFactory(t),
			}

			u, ok := New(d).(*usecase)

			require.True(t, ok)
			assert.Equal(t, d.Txm, u.txm)
			assert.Equal(t, d.Clock, u.clock)
			assert.Equal(t, d.Repo, u.repo)
			assert.Equal(t, d.UserRepo, u.userRepo)
			assert.Equal(t, d.Sequences, u.sequences)
			assert.Equal(t, d.Emit, u.emit)
			assert.Equal(t, d.Tickets, u.tickets)
			assert.Equal(t, d.Authorizer, u.authorizer)
			assert.NotZero(t, u.tracer)
		})
	})
}

func Test_toMessageView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約の値を出力DTOへ写す", func(t *testing.T) {
			t.Parallel()
			inquiryID := uuidtestkit.NewTestFromSalt(t, "inquiry")
			m := newTestMessage(t, domaininquiry.AuthorKindOperator, 7)

			view := toMessageView(inquiryID, m)

			assert.Equal(t, m.ID(), view.ID)
			assert.Equal(t, inquiryID, view.InquiryID)
			assert.Equal(t, "operator", view.AuthorKind)
			assert.Equal(t, "本文", view.Body)
			assert.Equal(t, int64(7), view.Sequence)
			assert.Equal(t, baseTime, view.CreatedAt)
		})
	})
}
