package testkit_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/internal/usecase/boundary/realtime/testkit"
)

var ticketNow = time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)

func ticket(hash rt.TicketHash, subject string, destination rt.StreamID) rt.StreamTicket {
	return rt.StreamTicket{
		Hash: hash, Subject: subject, Destination: destination,
		IssuedAt: ticketNow, ExpiresAt: ticketNow.Add(5 * time.Minute),
	}
}

func TestNewStreamTicketStore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の store を返す", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, testkit.NewStreamTicketStore().Len())
		})
	})
}

func TestStreamTicketStore_Save(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ hash への再保存は上書きになる", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-2", "stream-1")))

			assert.Equal(t, 1, s.Len())
			got, ok, err := s.Find(context.Background(), "h1", "stream-1", ticketNow)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, "subject-2", got.Subject)
		})
	})
}

func TestStreamTicketStore_Find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限内の ticket を返す", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))

			got, ok, err := s.Find(context.Background(), "h1", "stream-1", ticketNow)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, rt.StreamID("stream-1"), got.Destination)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない hash は ok=false を返す", func(t *testing.T) {
			t.Parallel()

			_, ok, err := testkit.NewStreamTicketStore().Find(context.Background(), "missing", "stream-1", ticketNow)
			require.NoError(t, err)
			assert.False(t, ok)
		})

		t.Run("別の destination の ticket は ok=false を返す", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))

			assert.False(t, isValid(t, s, "h1", "stream-2"))
		})

		t.Run("期限に達した ticket は ok=false を返す", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			issued := ticket("h1", "subject-1", "stream-1")
			require.NoError(t, s.Save(context.Background(), issued))

			_, ok, err := s.Find(context.Background(), "h1", "stream-1", issued.ExpiresAt)
			require.NoError(t, err)
			assert.False(t, ok, "ExpiresAt ちょうどは期限内ではないこと")
		})
	})
}

func TestStreamTicketStore_RevokedUntil(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失効させた組にだけ上限を返す", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			until := ticketNow.Add(123456789 * time.Nanosecond)
			require.NoError(t, s.Invalidate(context.Background(), rt.TicketRevocation{
				Subject: "subject-1", Destination: "stream-1", RevokedUntil: until,
			}))

			got, ok, err := s.RevokedUntil(context.Background(), "subject-1", "stream-1")
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, until, got)

			_, ok, err = s.RevokedUntil(context.Background(), "subject-1", "stream-2")
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})
}

func isValid(t *testing.T, s *testkit.StreamTicketStore, hash rt.TicketHash, destination rt.StreamID) bool {
	t.Helper()

	_, ok, err := s.Find(context.Background(), hash, destination, ticketNow)
	require.NoError(t, err)

	return ok
}

// revocation は、subject-1 × stream-1 の失効を返します。
func revocation(until time.Time) rt.TicketRevocation {
	return rt.TicketRevocation{
		Subject: "subject-1", Destination: "stream-1", RevokedUntil: until, ExpiresAt: until.Add(time.Hour),
	}
}

func TestStreamTicketStore_Invalidate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subject と destination が一致する ticket だけを、後から保存した分も含めて無効にする", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Save(context.Background(), ticket("h2", "subject-1", "stream-2")))
			require.NoError(t, s.Save(context.Background(), ticket("h3", "subject-2", "stream-1")))

			require.NoError(t, s.Invalidate(context.Background(), revocation(ticketNow)))
			require.NoError(t, s.Save(context.Background(), ticket("h4", "subject-1", "stream-1")))

			assert.False(t, isValid(t, s, "h1", "stream-1"))
			assert.True(t, isValid(t, s, "h2", "stream-2"))
			assert.True(t, isValid(t, s, "h3", "stream-1"))
			assert.False(t, isValid(t, s, "h4", "stream-1"))
		})

		t.Run("RevokedUntil より後に発行された ticket は有効のまま", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Invalidate(
				context.Background(), revocation(ticketNow.Add(-time.Nanosecond)),
			))

			_, ok, err := s.Find(context.Background(), "h1", "stream-1", ticketNow)
			require.NoError(t, err)
			assert.True(t, ok)
		})

		t.Run("新しい失効は記録を延ばす", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Invalidate(
				context.Background(), revocation(ticketNow.Add(-time.Nanosecond)),
			))
			require.True(t, isValid(t, s, "h1", "stream-1"))

			require.NoError(t, s.Invalidate(context.Background(), revocation(ticketNow)))

			assert.False(t, isValid(t, s, "h1", "stream-1"))
		})

		t.Run("古い失効で新しい記録を縮めない", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Invalidate(context.Background(), revocation(ticketNow)))
			require.NoError(t, s.Invalidate(
				context.Background(), revocation(ticketNow.Add(-time.Minute)),
			))

			_, ok, err := s.Find(context.Background(), "h1", "stream-1", ticketNow)
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})
}

func TestStreamTicketStore_Len(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持している件数を返す", func(t *testing.T) {
			t.Parallel()

			s := testkit.NewStreamTicketStore()
			require.NoError(t, s.Save(context.Background(), ticket("h1", "subject-1", "stream-1")))
			require.NoError(t, s.Save(context.Background(), ticket("h2", "subject-1", "stream-2")))

			assert.Equal(t, 2, s.Len())
		})
	})
}
