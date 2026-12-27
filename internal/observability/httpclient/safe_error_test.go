package httpclient

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

const peerText = "responsemark"

func newBaseSafeError(cause error) *safeError {
	return &safeError{text: "safe", cause: cause, errorType: "*net.OpError"}
}

func TestNewSafeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包み直しても、文にも詳細にも元の文を出さない", func(t *testing.T) {
			t.Parallel()

			got := xerrors.Wrap(NewSafeError("safe", xerrors.New(peerText)), "call")

			assert.Equal(t, "call: safe", got.Error())
			assert.NotContains(t, fmt.Sprintf("%+v", got), peerText)
			assert.NotContains(t, xerrors.StackTrace(got), peerText)
		})

		t.Run("期限切れと一時的の別は、*url.Error から見て元のエラーと同じ", func(t *testing.T) {
			t.Parallel()

			for _, cause := range []error{
				&net.DNSError{IsTimeout: true},
				&net.DNSError{IsTemporary: true},
				&net.DNSError{IsNotFound: true},
				xerrors.Wrap(&net.DNSError{IsTimeout: true}, "wrapped"),
				xerrors.New(peerText),
			} {
				want, got := &url.Error{Err: cause}, &url.Error{Err: NewSafeError("safe", cause)}
				assert.Equal(t, want.Timeout(), got.Timeout())
				assert.Equal(t, want.Temporary(), got.Temporary())
			}
		})

		t.Run("元のエラーが無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			assert.NoError(t, NewSafeError("safe", nil))
		})
	})
}

func Test_safeError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した文を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "safe", newBaseSafeError(xerrors.New(peerText)).Error())
		})
	})
}

func Test_safeError_Is(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが包むエラーに当たり、ほかには当たらない", func(t *testing.T) {
			t.Parallel()

			err := newBaseSafeError(xerrors.Wrap(context.Canceled, peerText))

			assert.True(t, err.Is(context.Canceled))
			assert.False(t, err.Is(context.DeadlineExceeded))
		})
	})
}

func Test_safeError_As(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが包む型を取り出し、無い型では false を返す", func(t *testing.T) {
			t.Parallel()

			cause := &net.DNSError{Name: peerText}
			err := newBaseSafeError(xerrors.Wrap(cause, "lookup"))

			var dns *net.DNSError
			require.True(t, err.As(&dns))
			assert.Same(t, cause, dns)
			var op *net.OpError
			assert.False(t, err.As(&op))
		})
	})
}

func Test_safeError_ErrorType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("span の error.type は、元のエラーのときと同じ", func(t *testing.T) {
			t.Parallel()

			for _, cause := range []error{&net.OpError{Op: "dial", Err: errTestRoundTrip}, &net.DNSError{}, errTestRoundTrip} {
				assert.Equal(t, semconv.ErrorType(cause), semconv.ErrorType(NewSafeError("safe", cause)))
			}
		})
	})
}

func Test_safeError_safeText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Error と同じ文を返す", func(t *testing.T) {
			t.Parallel()

			err := newBaseSafeError(errTestRoundTrip)

			assert.Equal(t, err.Error(), err.safeText())
		})
	})
}

func Test_safeTimeoutError_Timeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限切れの別を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeTimeoutError{timeout: true}).Timeout())
			assert.False(t, (&safeTimeoutError{temporary: true}).Timeout())
		})
	})
}

func Test_safeTimeoutError_Temporary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一時的かの別を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeTimeoutError{temporary: true}).Temporary())
			assert.False(t, (&safeTimeoutError{timeout: true}).Temporary())
		})
	})
}
