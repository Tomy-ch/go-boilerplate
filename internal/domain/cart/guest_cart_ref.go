package cart

import (
	"time"

	"go-boilerplate/pkg/uuid"
)

// GuestCartRef は、ゲストカートの ID と有効期限です。
type GuestCartRef struct {
	id        uuid.UUID
	expiresAt time.Time
}

// NewGuestCartRef は、保存された ID と有効期限からゲストカートの参照を作ります。
func NewGuestCartRef(id uuid.UUID, expiresAt time.Time) GuestCartRef {
	return GuestCartRef{id: id, expiresAt: expiresAt}
}

// ID は、ゲストカートの ID を返します。
func (r GuestCartRef) ID() uuid.UUID { return r.id }

// IsExpired は、ゲストカートの有効期限を過ぎているかを返します。有効期限と同時刻なら false です。
func (r GuestCartRef) IsExpired(now time.Time) bool { return isExpired(r.expiresAt, now) }
