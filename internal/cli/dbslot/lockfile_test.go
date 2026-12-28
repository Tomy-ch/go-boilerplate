package dbslot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_heldLock_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記述子の複製が開いたままでも、ロックを外す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			held := holdLock(t, locks, "gen_schema")
			dup, err := dupCloseOnExec(int(held.Fd()))
			require.NoError(t, err)
			defer func() { _ = syscall.Close(dup) }()

			require.NoError(t, held.Close())

			holdLock(t, locks, "gen_schema")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた後にもう一度閉じると、解錠と閉じる処理の両方のエラーを返す", func(t *testing.T) {
			t.Parallel()

			held := holdLock(t, NewSchemaGenLocks(t.TempDir()), "gen_schema")
			require.NoError(t, held.Close())

			err := held.Close()

			require.ErrorIs(t, err, syscall.EBADF)
			require.ErrorIs(t, err, os.ErrClosed)
		})
	})
}

func Test_dupCloseOnExec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルを指し、起動するコマンドには引き継がれない", func(t *testing.T) {
			t.Parallel()

			f, err := os.Create(filepath.Join(t.TempDir(), "lock"))
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			fd, err := dupCloseOnExec(int(f.Fd()))
			require.NoError(t, err)
			dup := os.NewFile(uintptr(fd), "dup")
			defer func() { _ = dup.Close() }()

			want, err := f.Stat()
			require.NoError(t, err)
			got, err := dup.Stat()
			require.NoError(t, err)
			assert.True(t, os.SameFile(want, got))

			//nolint:gosec // 引数は記述子の番号だけ
			err = exec.CommandContext(t.Context(), "test", "-e", "/dev/fd/"+strconv.Itoa(fd)).Run()

			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, 1, exitErr.ExitCode())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いていない番号ならエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := dupCloseOnExec(-1)

			require.ErrorIs(t, err, syscall.EBADF)
		})
	})
}

func Test_openLockFile(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が置き場所の外を指せば、開かずに、ロックの呼び名を添えてエラーを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			_, err := openLockFile(filepath.Join(dir, "locks"), "../outside", "some lock")

			require.ErrorContains(t, err, "failed to open the some lock")
			assert.NoFileExists(t, filepath.Join(dir, "outside.lock"))
		})
	})
}

func Test_lockOrClose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかが持っていれば、開いたファイルを閉じて、取れなかったことを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			holdLock(t, NewSchemaGenLocks(dir), "gen_schema")
			f, err := openLockFile(dir, "gen_schema", schemaGenLock)
			require.NoError(t, err)

			_, ok, err := lockOrClose(f, schemaGenLock)

			require.NoError(t, err)
			assert.False(t, ok)
			require.ErrorIs(t, f.Close(), os.ErrClosed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックを試せなければ、ほかが持っているとはみなさずエラーを返す", func(t *testing.T) {
			t.Parallel()

			f, err := openLockFile(t.TempDir(), "gen_schema", schemaGenLock)
			require.NoError(t, err)
			require.NoError(t, f.Close())

			_, ok, err := lockOrClose(f, "some lock")

			require.ErrorContains(t, err, "failed to acquire the some lock")
			assert.False(t, ok)
		})
	})
}

func Test_tryFlock(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかが持っていれば EWOULDBLOCK を返す", func(t *testing.T) {
			t.Parallel()

			locks := NewSchemaGenLocks(t.TempDir())
			holdLock(t, locks, "gen_schema")
			f, err := locks.open("gen_schema")
			require.NoError(t, err)
			defer func() { _ = f.Close() }()

			require.ErrorIs(t, tryFlock(f), syscall.EWOULDBLOCK)
		})
	})
}
