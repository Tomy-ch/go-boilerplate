package observability

import (
	"runtime"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func recoverFrom(f func()) any {
	var rec any
	func() {
		defer func() { rec = recover() }()
		f()
	}()

	return rec
}

func TestPanicText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーは、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: *withstack.withStack", PanicText(xerrors.New("dummy-value")))
		})

		t.Run("自分で種類を名乗るエラーも、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: observability.typedError", PanicText(typedError{error: xerrors.New("dummy-value")}))
		})

		t.Run("nil のポインタの実行時エラーでも、panic せずに文を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: <nil>", PanicText((*runtime.TypeAssertionError)(nil)))
		})

		t.Run("エラーでない値は、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "panic: string", PanicText("dummy-value"))
			assert.Equal(t, "panic: struct { Name string }", PanicText(struct{ Name string }{Name: "dummy-value"}))
		})

		t.Run("Go の実行時エラーは、文を残す", func(t *testing.T) {
			t.Parallel()

			items, index := []int{1, 2, 3}, 5
			assert.Equal(t, "panic: runtime error: index out of range [5] with length 3",
				PanicText(recoverFrom(func() { _ = items[index] })))
		})

		t.Run("実行時エラーを包んだエラーは、型の名前だけにする", func(t *testing.T) {
			t.Parallel()

			var m map[string]int
			cause, ok := recoverFrom(func() { m["a"] = 1 }).(error)
			require.True(t, ok)

			assert.Equal(t, "panic: *withstack.withStack", PanicText(xerrors.Wrap(cause, "dummy-value")))
		})
	})
}
