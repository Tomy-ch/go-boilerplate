package signin

import (
	"testing"
	"time"

	"go-boilerplate/internal/apperror"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRateLimitError_Error(t *testing.T) {
	t.Parallel()
	err := &RateLimitError{Delay: time.Minute}
	assert.Equal(t, apperror.ErrTooManyRequests.Error(), err.Error())
}

func TestRateLimitError_Unwrap(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, &RateLimitError{Delay: time.Minute}, apperror.ErrTooManyRequests)
}
