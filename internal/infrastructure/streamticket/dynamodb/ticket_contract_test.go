package dynamodb

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

func TestTicketContract(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("秒の途中で発行した ticket は、返した期限の 1 ナノ秒前まで使える", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			view := issueAt(t, s, issuedAt.Add(999*time.Millisecond))

			grant, err := verifyAt(t, s, view, view.ExpiresAt.Add(-time.Nanosecond))
			require.NoError(t, err)
			assert.Equal(t, "alice", grant.Subject)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("返した期限ちょうどからは使えない", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			view := issueAt(t, s, issuedAt.Add(999*time.Millisecond))

			_, err := verifyAt(t, s, view, view.ExpiresAt)
			require.ErrorIs(t, err, ucrealtime.ErrTicketInvalid)
		})
	})
}

func issueAt(t *testing.T, s *store, at time.Time) ucrealtime.TicketView {
	t.Helper()

	secrets := mock_realtime.NewMockSecretGenerator(gomock.NewController(t))
	secrets.EXPECT().Generate().Return("opaque-value", nil)
	issuer := ucrealtime.NewTicketIssuer(s, secrets, clocktestkit.NewMockClock(t, at), observability.NewNoopTracerFactory(t))

	view, err := issuer.Issue(t.Context(), ucrealtime.IssueTicketInput{Subject: "alice", Destination: "stream-a", Scope: "read"})
	require.NoError(t, err)

	return view
}

func verifyAt(t *testing.T, s *store, view ucrealtime.TicketView, at time.Time) (realtime.StreamGrant, error) {
	t.Helper()

	verifier := ucrealtime.NewTicketVerifier(s, clocktestkit.NewMockClock(t, at), observability.NewNoopTracerFactory(t))

	return verifier.Verify(t.Context(), view.Value, "stream-a")
}
