package atomicwrite

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無かったファイルを、渡した権限で作る", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "plan.json")

			require.NoError(t, File(file, []byte("新しい内容"), 0o640))

			assert.Equal(t, "新しい内容", contentOf(t, file))
			info, err := os.Stat(file)
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o640), info.Mode().Perm())
			assert.Equal(t, []string{"plan.json"}, namesIn(t, filepath.Dir(file)))
		})

		t.Run("前の内容を残さずに置き換える", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "plan.json")
			require.NoError(t, os.WriteFile(file, []byte("前の長い内容"), 0o600))

			require.NoError(t, File(file, []byte("短い"), 0o600))

			assert.Equal(t, "短い", contentOf(t, file))
		})

		t.Run("シンボリックリンクの先は書き換えない", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
			require.NoError(t, os.WriteFile(target, []byte("リンク先"), 0o600))
			require.NoError(t, os.Symlink(target, link))

			require.NoError(t, File(link, []byte("新しい内容"), 0o600))

			assert.Equal(t, "リンク先", contentOf(t, target))
			assert.Equal(t, "新しい内容", contentOf(t, link))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, File(filepath.Join(t.TempDir(), "none", "plan.json"), nil, 0o600), fs.ErrNotExist)
		})

		t.Run("置き換えられなければ、一時ファイルを残さずに失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "plan.json", "sub"), 0o750))

			require.ErrorContains(t, File(filepath.Join(dir, "plan.json"), nil, 0o600), "置き換えられません")
			assert.Equal(t, []string{"plan.json"}, namesIn(t, dir))
		})
	})
}

func contentOf(t *testing.T, file string) string {
	t.Helper()

	content, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
	require.NoError(t, err)

	return string(content)
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}
