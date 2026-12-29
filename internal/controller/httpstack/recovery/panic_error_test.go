package recovery

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type namedError struct{ text string }

func (e *namedError) Error() string { return e.text }

func (e *namedError) ErrorType() string { return e.text }

func Test_panicError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーの文の代わりに、型の名前を返す", func(t *testing.T) {
			t.Parallel()

			err := &panicError{cause: &namedError{text: "dummy-value"}}

			assert.Equal(t, "panic: *recovery.namedError", err.Error())
		})
	})
}

func Test_panicError_Is(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが包むエラーに当たり、ほかのエラーには当たらない", func(t *testing.T) {
			t.Parallel()

			err := &panicError{cause: xerrors.Wrap(apperror.ErrNotFound, "dummy-value")}

			require.ErrorIs(t, err, apperror.ErrNotFound)
			assert.NotErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_panicError_As(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが包む値を取り出す", func(t *testing.T) {
			t.Parallel()

			named := &namedError{text: "dummy-value"}
			err := &panicError{cause: xerrors.Wrap(named, "wrapped")}

			var got *namedError
			require.ErrorAs(t, err, &got)
			assert.Same(t, named, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーに無い型は取り出さない", func(t *testing.T) {
			t.Parallel()

			var got *namedError
			assert.False(t, xerrors.As(&panicError{cause: apperror.ErrInternal}, &got))
		})
	})
}

func Test_panicError_ErrorType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元のエラーが自分で種類を名乗っても、error.type は型の名前になる", func(t *testing.T) {
			t.Parallel()

			err := &panicError{cause: &namedError{text: "dummy-value"}}

			assert.Equal(t, "*recovery.namedError", observability.ErrorType(err))
		})
	})
}
