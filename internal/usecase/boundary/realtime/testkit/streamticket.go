package testkit

import (
	"context"
	"sync"
	"time"

	rt "go-boilerplate/internal/usecase/boundary/realtime"
)

var _ rt.StreamTicketStore = (*StreamTicketStore)(nil)

// StreamTicketStore は、in-memory の rt.StreamTicketStore です。読み取りは常に最新の書き込みを反映します。
type StreamTicketStore struct {
	mu          sync.Mutex
	tickets     map[rt.TicketHash]rt.StreamTicket
	revocations map[revocationKey]rt.TicketRevocation
}

type revocationKey struct {
	subject     string
	destination rt.StreamID
}

// NewStreamTicketStore は、空の StreamTicketStore を生成します。
func NewStreamTicketStore() *StreamTicketStore {
	return &StreamTicketStore{
		tickets:     map[rt.TicketHash]rt.StreamTicket{},
		revocations: map[revocationKey]rt.TicketRevocation{},
	}
}

// Save は、ticket を保存します。同じ Hash への再保存は上書きです。
func (s *StreamTicketStore) Save(_ context.Context, ticket rt.StreamTicket) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tickets[ticket.Hash] = ticket

	return nil
}

// Find は、hash に対応する ticket を返します。無い、destination が違う、asOf 時点で ExpiresAt に達している、
// または失効しているものは ok=false を返します。
func (s *StreamTicketStore) Find(
	_ context.Context, hash rt.TicketHash, destination rt.StreamID, asOf time.Time,
) (rt.StreamTicket, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ticket, ok := s.tickets[hash]
	if !ok || ticket.Destination != destination || !asOf.Before(ticket.ExpiresAt) {
		return rt.StreamTicket{}, false, nil
	}

	revocation, revoked := s.revocations[revocationKey{subject: ticket.Subject, destination: ticket.Destination}]
	if revoked && !ticket.IssuedAt.After(revocation.RevokedUntil) {
		return rt.StreamTicket{}, false, nil
	}

	return ticket, true, nil
}

// Invalidate は、失効を記録します。RevokedUntil が同じか新しい記録が既にあれば、それを残します。
func (s *StreamTicketStore) Invalidate(_ context.Context, revocation rt.TicketRevocation) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := revocationKey{subject: revocation.Subject, destination: revocation.Destination}
	if current, ok := s.revocations[key]; !ok || revocation.RevokedUntil.After(current.RevokedUntil) {
		s.revocations[key] = revocation
	}

	return nil
}

// RevokedUntil は、失効の記録の RevokedUntil を返します。記録が無ければ ok=false です。
func (s *StreamTicketStore) RevokedUntil(
	_ context.Context, subject string, destination rt.StreamID,
) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	revocation, ok := s.revocations[revocationKey{subject: subject, destination: destination}]

	return revocation.RevokedUntil, ok, nil
}

// Len は、保持している ticket の件数を返します。
func (s *StreamTicketStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.tickets)
}
