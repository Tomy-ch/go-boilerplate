package httpclient

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"syscall"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

const peerText = "responsemark"

// timeoutOnlyError は、Timeout だけを持ち、Temporary を持たないエラーです。
type timeoutOnlyError struct{ error }

// temporaryOnlyError は、Temporary だけを持ち、Timeout を持たないエラーです。
type temporaryOnlyError struct{ error }

func (e timeoutOnlyError) Timeout() bool { return true }

func (e timeoutOnlyError) Unwrap() error { return e.error }

func (e temporaryOnlyError) Temporary() bool { return true }

func (e temporaryOnlyError) Unwrap() error { return e.error }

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

		t.Run("net.Error として取り出せるかと、その答えは、元のエラーと同じ", func(t *testing.T) {
			t.Parallel()

			for _, cause := range []error{
				xerrors.New(peerText),
				&net.DNSError{IsTimeout: true},
				&net.DNSError{IsNotFound: true},
				xerrors.Wrap(&net.DNSError{IsTemporary: true}, "wrapped"),
				timeoutOnlyError{error: syscall.ETIMEDOUT},
				timeoutOnlyError{error: errTestRoundTrip},
				temporaryOnlyError{error: errTestRoundTrip},
			} {
				var want, got net.Error
				found := xerrors.As(cause, &want)
				require.Equal(t, found, xerrors.As(NewSafeError("safe", cause), &got), "%T", cause)
				if found {
					require.ErrorAs(t, NewSafeError("safe", cause), &got)
					assert.Equal(t, want.Timeout(), got.Timeout(), "%T", cause)
				}
			}
		})

		t.Run("Timeout だけを持つエラーは、内側の Temporary の答えを変えない", func(t *testing.T) {
			t.Parallel()

			var got temporaryReporter
			require.True(t, xerrors.As(NewSafeError("safe", timeoutOnlyError{error: syscall.ETIMEDOUT}), &got))

			assert.True(t, got.Temporary())
		})

		t.Run("元のエラーが無ければ nil を返す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, NewSafeError("safe", nil))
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

		t.Run("元のエラーの答えを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeTimeoutError{timeout: &net.DNSError{IsTimeout: true}}).Timeout())
			assert.False(t, (&safeTimeoutError{timeout: &net.DNSError{IsNotFound: true}}).Timeout())
		})
	})
}

func Test_safeTemporaryError_Temporary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの答えを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeTemporaryError{temporary: &net.DNSError{IsTemporary: true}}).Temporary())
			assert.False(t, (&safeTemporaryError{temporary: &net.DNSError{IsNotFound: true}}).Temporary())
		})
	})
}

func Test_safeNetError_Timeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの答えを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeNetError{timeout: &net.DNSError{IsTimeout: true}}).Timeout())
			assert.False(t, (&safeNetError{timeout: &net.DNSError{IsNotFound: true}}).Timeout())
		})
	})
}

func Test_safeNetError_Temporary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの答えを返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, (&safeNetError{temporary: &net.DNSError{IsTemporary: true}}).Temporary())
			assert.False(t, (&safeNetError{temporary: &net.DNSError{IsNotFound: true}}).Temporary())
		})
	})
}
