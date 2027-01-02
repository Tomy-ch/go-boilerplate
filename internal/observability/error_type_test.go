package observability

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"

	"github.com/stretchr/testify/assert"
)

type typedError struct{ error }

func (typedError) ErrorType() string { return "example" }

func TestErrorType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一番外側のエラーの型名を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "*withstack.withStack", ErrorType(apperror.ErrNotFound))
			assert.Equal(t, "context.deadlineExceededError", ErrorType(context.DeadlineExceeded))
		})

		t.Run("エラーが自分で種類を名乗ればそれを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "example", ErrorType(typedError{error: apperror.ErrNotFound}))
		})
	})
}
