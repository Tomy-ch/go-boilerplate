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
			assert.Equal(t, id, ref.ID())
			assert.False(t, ref.IsExpired(defaultExpiry))
			assert.True(t, ref.IsExpired(defaultExpiry.Add(time.Nanosecond)))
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
		ref := NewGuestCartRef(uuidtestkit.NewTestFromSalt(t, "expiry-ref"), defaultExpiry)
		t.Run("有効期限の直前は期限内と判定する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, ref.IsExpired(defaultExpiry.Add(-time.Nanosecond)))
		})
		t.Run("有効期限と同時刻は期限内と判定する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, ref.IsExpired(defaultExpiry))
		})
		t.Run("有効期限の直後は期限切れと判定する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, ref.IsExpired(defaultExpiry.Add(time.Nanosecond)))
		})
	})
}

func Test_isExpired(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("有効期限と同時刻は期限内と判定する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isExpired(defaultExpiry, defaultExpiry))
		})
		t.Run("有効期限の直後から期限切れになる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isExpired(defaultExpiry, defaultExpiry.Add(time.Nanosecond)))
		})
	})
}
