package apperror_test

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
)

func TestIsAppError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apperror センチネルそのものの場合 true", func(t *testing.T) {
			t.Parallel()
			assert.True(t, apperror.IsAppError(apperror.ErrNotFound))
		})

		t.Run("apperror をラップしたエラーの場合 true", func(t *testing.T) {
			t.Parallel()
			wrapped := xerrors.Wrap(apperror.ErrConflict, "duplicated")
			assert.True(t, apperror.IsAppError(wrapped))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apperror に該当しないエラーの場合 false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, apperror.IsAppError(xerrors.New("generic")))
		})

		t.Run("nil の場合 false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, apperror.IsAppError(nil))
		})

		t.Run("worker センチネル(ErrRetryable)は appErrors 対象外で false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, apperror.IsAppError(apperror.ErrRetryable))
		})

		t.Run("結果不明(ErrOutcomeUnknown)は appErrors 対象外で false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, apperror.IsAppError(apperror.ErrOutcomeUnknown))
		})

		t.Run("結果不明を原因と Join しても HTTP の分類には当たらず false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, apperror.IsAppError(xerrors.Join(apperror.ErrOutcomeUnknown, xerrors.New("commit"))))
		})
	})
}
