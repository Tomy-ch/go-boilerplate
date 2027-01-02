package stream

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/controller/stream/gen"
)

func Test_reconnectControl(t *testing.T) {
	t.Parallel()

	got := reconnectControl()

	assert.Equal(t, gen.RECONNECT, got.Action)
	assert.Equal(t, gen.SERVERDRAINING, got.Reason)
}

func Test_retryLaterControl(t *testing.T) {
	t.Parallel()

	got := retryLaterControl()

	assert.Equal(t, gen.RETRYLATER, got.Action)
	assert.Equal(t, gen.TEMPORARILYOVERLOADED, got.Reason)
	require.NotNil(t, got.RetryAfterMs)
	assert.Equal(t, int(retryAfterHint.Milliseconds()), *got.RetryAfterMs, "ヘッダの秒とミリ秒で同じ目安を使うこと")
}

func Test_reauthenticateControl(t *testing.T) {
	t.Parallel()

	got := reauthenticateControl()

	assert.Equal(t, gen.REAUTHENTICATE, got.Action)
	assert.Equal(t, gen.AUTHREFRESHREQUIRED, got.Reason)
}

func Test_resyncControl(t *testing.T) {
	t.Parallel()

	got := resyncControl()

	assert.Equal(t, gen.RESYNC, got.Action)
	assert.Equal(t, gen.CURSORTOOOLD, got.Reason)
}

func Test_stopControl(t *testing.T) {
	t.Parallel()

	got := stopControl()

	assert.Equal(t, gen.STOP, got.Action)
	assert.Equal(t, gen.AUTHORIZATIONREVOKED, got.Reason)
}
