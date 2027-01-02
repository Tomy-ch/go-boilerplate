package realtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
)

func Test_interrupted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消しは ErrCanceled になり、理由も残る", func(t *testing.T) {
			t.Parallel()

			err := interrupted(context.Canceled)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			require.ErrorIs(t, err, context.Canceled)
		})

		t.Run("期限切れは ErrUnavailable になり、理由も残る", func(t *testing.T) {
			t.Parallel()

			err := interrupted(context.DeadlineExceeded)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
