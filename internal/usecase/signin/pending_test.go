package signin

import (
	"crypto/sha256"
	"testing"
	"time"

	boundary "go-boilerplate/internal/usecase/boundary/signin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_pendingChallenges_put(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	p := pendingChallenges{entries: make(map[[sha256.Size]byte]pendingChallenge)}
	require.True(t, p.put(now, "first", pendingChallenge{deadline: now.Add(time.Minute)}))
	assert.False(t, p.put(now, "first", pendingChallenge{deadline: now.Add(time.Minute)}))
	require.True(t, p.put(now.Add(time.Minute), "second", pendingChallenge{deadline: now.Add(2 * time.Minute)}))
	assert.Len(t, p.entries, 1)
	assert.Contains(t, p.entries, sha256.Sum256([]byte("second")))
}

func Test_pendingChallenges_take(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	caller := boundary.Caller{Issuer: "issuer", Subject: "bff"}
	p := pendingChallenges{entries: make(map[[sha256.Size]byte]pendingChallenge)}
	require.True(t, p.put(now, "fixture", pendingChallenge{
		caller: caller, attemptID: "one", ticket: boundary.Ticket{Kind: boundary.TOTP}, deadline: now.Add(time.Minute),
	}))
	params := ContinueParams{Caller: caller, AttemptID: "other", Continuation: "fixture", Kind: boundary.TOTP}
	_, ok := p.take(now, params)
	assert.False(t, ok)
	params.AttemptID, params.Kind = "one", "unknown"
	_, ok = p.take(now, params)
	assert.False(t, ok)
	params.Kind = boundary.TOTP
	_, ok = p.take(now, params)
	assert.True(t, ok)
	_, ok = p.take(now, params)
	assert.False(t, ok)
}
