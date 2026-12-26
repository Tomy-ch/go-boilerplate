package httpclient

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestResponse_RetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, time.February, 1, 0, 0, 0, 0, time.UTC)
	resp := Response{Header: Header{"Retry-After": {"3"}}}
	wait, ok := resp.RetryAfter(now)
	assert.True(t, ok)
	assert.Equal(t, 3*time.Second, wait)

	resp.Header["Retry-After"] = []string{strconv.FormatInt(math.MaxInt64/int64(time.Second)+1, 10)}
	_, ok = resp.RetryAfter(now)
	assert.False(t, ok)

	_, ok = (*Response)(nil).RetryAfter(now)
	assert.False(t, ok)
}
