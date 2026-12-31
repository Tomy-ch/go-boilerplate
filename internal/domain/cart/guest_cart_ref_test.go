package cart

import (
	"testing"
	"time"

	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
)

func TestNewGuestCartRef(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("保存された識別子と期限を参照に保持する", func(t *testing.T) {
			t.Parallel()
			id := uuidtestkit.NewTestFromSalt(t, "guest-ref")
			ref := NewGuestCartRef(id, defaultExpiry)
			assert.Equal(t, GuestCartRef{id: id, expiresAt: defaultExpiry}, ref)
		})
	})
}

func TestGuestCartRef_ID(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ゲストカートの識別子を返す", func(t *testing.T) {
			t.Parallel()
			id := uuidtestkit.NewTestFromSalt(t, "guest-id")
			assert.Equal(t, id, NewGuestCartRef(id, defaultExpiry).ID())
		})
	})
}

func TestGuestCartRef_IsExpired(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("集約と同じ期限の境界を使う", func(t *testing.T) {
			t.Parallel()
			c := newTestGuestCart(t)
			ref := NewGuestCartRef(c.ID(), c.ExpiresAt())
			for _, now := range []time.Time{defaultExpiry.Add(-time.Nanosecond), defaultExpiry, defaultExpiry.Add(time.Nanosecond)} {
				assert.Equal(t, c.IsExpired(now), ref.IsExpired(now))
			}
		})
	})
}

func Test_isExpired(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("有効期限の直後から期限切れになる", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isExpired(defaultExpiry, defaultExpiry))
			assert.True(t, isExpired(defaultExpiry, defaultExpiry.Add(time.Nanosecond)))
		})
	})
}
