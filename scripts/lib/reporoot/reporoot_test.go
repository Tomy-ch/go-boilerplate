package reporoot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFrom(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根そのものから探せば、その場所を返す", func(t *testing.T) {
			t.Parallel()

			root := newRoot(t, t.TempDir())

			got, err := From(root)

			require.NoError(t, err)
			assert.Equal(t, root, got)
		})

		t.Run("下のディレクトリから探せば、親をたどって根を返す", func(t *testing.T) {
			t.Parallel()

			root := newRoot(t, t.TempDir())

			got, err := From(newDir(t, root, "a/b"))

			require.NoError(t, err)
			assert.Equal(t, root, got)
		})

		t.Run("別の根の中に置かれた根では、近い方を返す", func(t *testing.T) {
			t.Parallel()

			inner := newRoot(t, newDir(t, newRoot(t, t.TempDir()), "worktrees/x"))

			got, err := From(newDir(t, inner, "a"))

			require.NoError(t, err)
			assert.Equal(t, inner, got)
		})

		t.Run(".gitがディレクトリの根も見つける", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			newDir(t, root, ".git")

			got, err := From(newDir(t, root, "a"))

			require.NoError(t, err)
			assert.Equal(t, root, got)
		})

		t.Run("別のgo.modを持つディレクトリの中からでも、checkoutの根を返す", func(t *testing.T) {
			t.Parallel()

			root := newRoot(t, t.TempDir())
			dir := newDir(t, root, "a")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), nil, 0o600))

			got, err := From(dir)

			require.NoError(t, err)
			assert.Equal(t, root, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上までたどっても無ければ、探し始めた場所を示して失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			_, err := From(dir)

			require.ErrorIs(t, err, errNotFound)
			assert.Contains(t, err.Error(), dir)
		})

		t.Run("途中を調べられなければ、親へ進まずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := From(newRoot(t, t.TempDir()) + "/\x00")

			require.Error(t, err)
			require.NotErrorIs(t, err, errNotFound)
		})
	})
}

func newRoot(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, marker), nil, 0o600))

	return dir
}

func newDir(t *testing.T, root, name string) string {
	t.Helper()

	dir := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(dir, 0o750))

	return dir
}
