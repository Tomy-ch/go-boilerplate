package signin

import (
	"crypto/sha256"
	"sync"
	"time"

	boundary "go-boilerplate/internal/usecase/boundary/signin"
)

const pendingLimit = 1024

type pendingChallenge struct {
	caller    boundary.Caller
	attemptID string
	ticket    boundary.Ticket
	deadline  time.Time
}

type pendingChallenges struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]pendingChallenge
}

func (p *pendingChallenges) put(now time.Time, continuation string, challenge pendingChallenge) bool {
	key := sha256.Sum256([]byte(continuation))
	p.mu.Lock()
	defer p.mu.Unlock()

	for digest, entry := range p.entries {
		if !now.Before(entry.deadline) {
			delete(p.entries, digest)
		}
	}
	_, duplicate := p.entries[key]
	if duplicate || len(p.entries) >= pendingLimit {
		return false
	}
	p.entries[key] = challenge
	return true
}

func (p *pendingChallenges) take(now time.Time, in ContinueParams) (pendingChallenge, bool) {
	key := sha256.Sum256([]byte(in.Continuation))
	p.mu.Lock()
	defer p.mu.Unlock()

	challenge, found := p.entries[key]
	if !found || challenge.caller != in.Caller || challenge.attemptID != in.AttemptID || challenge.ticket.Kind != in.Kind {
		return pendingChallenge{}, false
	}
	delete(p.entries, key)
	if !now.Before(challenge.deadline) {
		return pendingChallenge{}, false
	}
	return challenge, true
}
