package gitcommit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()

	output, err := git(t.Context(), dir, args...)
	require.NoError(t, err)

	return output
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
}

func newRepository(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "--initial-branch=main")
	run(t, dir, "config", "user.name", "test")
	run(t, dir, "config", "user.email", "test@example.com")
	run(t, dir, "config", "commit.gpgsign", "false")
	run(t, dir, "config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	write(t, dir, "kept.txt", "kept\n")
	write(t, dir, "target.txt", "target\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "--quiet", "-m", "Chore: 初期化")

	return dir
}

func commitCount(t *testing.T, dir string) string {
	t.Helper()

	return strings.TrimSpace(run(t, dir, "rev-list", "--count", "HEAD"))
}

func Test_DirtyError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更のあるファイルを文に含める", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, (&DirtyError{Status: " M target.txt"}).Error(), " M target.txt")
		})
	})
}

func Test_ReadState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が無ければ、HEAD だけを返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Equal(t, strings.TrimSpace(run(t, dir, "rev-parse", "HEAD")), got.Commit)
			assert.Empty(t, got.Missing)
			assert.Empty(t, got.Added)
		})

		t.Run("ステージの有無によらず、消したファイルを返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(dir, "kept.txt")))
			run(t, dir, "rm", "--quiet", "target.txt")

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Equal(t, []string{"kept.txt", "target.txt"}, got.Missing)
		})

		t.Run("ステージした改名は、元の名前を無いパス、先の名前を足したパスとして返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			run(t, dir, "mv", "target.txt", "索引 追加.txt")

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Equal(t, []string{"target.txt"}, got.Missing)
			assert.Equal(t, []string{"索引 追加.txt"}, got.Added)
		})

		t.Run("足したパスは、ステージ済みで作業ツリーに在るものだけを返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "untracked.txt", "")
			write(t, dir, "staged.txt", "")
			write(t, dir, "gone.txt", "")
			run(t, dir, "add", "staged.txt", "gone.txt")
			require.NoError(t, os.Remove(filepath.Join(dir, "gone.txt")))

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Equal(t, []string{"staged.txt"}, got.Added)
		})

		t.Run("同じ名前のフォルダに替わったファイルは、無いパスとして返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(dir, "target.txt")))
			require.NoError(t, os.Mkdir(filepath.Join(dir, "target.txt"), 0o750))

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Equal(t, []string{"target.txt"}, got.Missing)
		})

		t.Run("index から外しただけで、作業ツリーに在るファイルは返さない", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			run(t, dir, "rm", "--quiet", "--cached", "target.txt")

			got, err := ReadState(t.Context(), dir)

			require.NoError(t, err)
			assert.Empty(t, got.Missing)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("commit が 1 つも無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			run(t, dir, "init", "--quiet")

			_, err := ReadState(t.Context(), dir)

			require.ErrorContains(t, err, "git rev-parse に失敗しました")
		})

		t.Run("index を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("broken"), 0o600))

			_, err := ReadState(t.Context(), dir)

			require.ErrorContains(t, err, "git diff に失敗しました")
		})
	})
}

func Test_TrackedFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追跡しているファイルだけを返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "untracked.txt", "")

			got, err := TrackedFiles(t.Context(), dir)
			require.NoError(t, err)
			assert.Equal(t, []string{"kept.txt", "target.txt"}, got)
		})

		t.Run("ASCII でない名前を、引用符で囲まずに返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "説明 1.txt", "")
			run(t, dir, "add", "-A")

			got, err := TrackedFiles(t.Context(), dir)
			require.NoError(t, err)
			assert.Contains(t, got, "説明 1.txt")
		})

		t.Run("追跡しているファイルが無ければ、何も返さない", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			run(t, dir, "rm", "--quiet", "-r", "--cached", ".")

			got, err := TrackedFiles(t.Context(), dir)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := TrackedFiles(t.Context(), t.TempDir())
			require.ErrorContains(t, err, "ls-files")
		})
	})
}

func Test_EnsureClean(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が無ければ通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, EnsureClean(t.Context(), newRepository(t)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追跡しているファイルの変更を拒む", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "target.txt", "changed\n")

			var dirty *DirtyError
			require.ErrorAs(t, EnsureClean(t.Context(), dir), &dirty)
			assert.Equal(t, " M target.txt", dirty.Status)
		})

		t.Run("追跡外のファイルを拒む", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "untracked.txt", "new\n")

			var dirty *DirtyError
			require.ErrorAs(t, EnsureClean(t.Context(), dir), &dirty)
			assert.Equal(t, "?? untracked.txt", dirty.Status)
		})

		t.Run("リポジトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := EnsureClean(t.Context(), t.TempDir())
			require.ErrorContains(t, err, "status")
		})
	})
}

func Test_Commit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したパスの変更だけをコミットする", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			require.NoError(t, os.Remove(filepath.Join(dir, "target.txt")))
			write(t, dir, "kept.txt", "touched\n")

			committed, err := Commit(t.Context(), dir, []string{"target.txt"}, "CI: target を撤去する")
			require.NoError(t, err)
			assert.True(t, committed)
			assert.Equal(t, "CI: target を撤去する\n", run(t, dir, "log", "-1", "--format=%s"))
			assert.Equal(t, "target.txt\n", run(t, dir, "show", "--name-only", "--format=", "HEAD"))
			assert.Equal(t, " M kept.txt\n", run(t, dir, "status", "--porcelain"))
		})

		t.Run("ほかにステージ済みの変更があっても含めず、ステージに残す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "target.txt", "changed\n")
			write(t, dir, "kept.txt", "touched\n")
			run(t, dir, "add", "kept.txt")

			committed, err := Commit(t.Context(), dir, []string{"target.txt"}, "CI: 変える")
			require.NoError(t, err)
			assert.True(t, committed)
			assert.Equal(t, "target.txt\n", run(t, dir, "show", "--name-only", "--format=", "HEAD"))
			assert.Equal(t, "M  kept.txt\n", run(t, dir, "status", "--porcelain"))
		})

		t.Run("commit-msg フックが失敗しても、コミットを積む", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			hook := filepath.Join(dir, ".git", "hooks", "commit-msg")
			require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o750))
			require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o700)) //nolint:gosec // フックは実行できる必要がある
			write(t, dir, "target.txt", "changed\n")

			committed, err := Commit(t.Context(), dir, []string{"target.txt"}, "CI: 変える")
			require.NoError(t, err)
			assert.True(t, committed)
		})

		t.Run("差分が無ければコミットを積まない", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)

			committed, err := Commit(t.Context(), dir, []string{"target.txt"}, "CI: 何も変えない")
			require.NoError(t, err)
			assert.False(t, committed)
			assert.Equal(t, "1", commitCount(t, dir))
		})

		t.Run("パスが無ければ、変更が在ってもコミットを積まない", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "target.txt", "changed\n")

			committed, err := Commit(t.Context(), dir, nil, "CI: 何も変えない")
			require.NoError(t, err)
			assert.False(t, committed)
			assert.Equal(t, "1", commitCount(t, dir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在ったことの無いパスは失敗する", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)

			_, err := Commit(t.Context(), dir, []string{"missing.txt"}, "CI: 変える")
			require.ErrorContains(t, err, "missing.txt")
			assert.Equal(t, "1", commitCount(t, dir))
		})

		t.Run("コミットできなければ失敗する", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "target.txt", "changed\n")

			_, err := Commit(t.Context(), dir, []string{"target.txt"}, "")
			require.ErrorContains(t, err, "git commit に失敗しました")
			assert.Equal(t, "1", commitCount(t, dir))
		})
	})
}

func Test_git(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("別のリポジトリを指す環境変数があっても、dir のリポジトリを見る", func(t *testing.T) {
			dir, other := newRepository(t), newRepository(t)
			run(t, other, "commit", "--quiet", "--allow-empty", "-m", "Chore: 2 つ目")
			t.Setenv("GIT_DIR", filepath.Join(other, ".git"))

			assert.Equal(t, "1", commitCount(t, dir))
		})

		t.Run("パスのワイルドカードを展開しない", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			dir := newRepository(t)

			got, err := git(t.Context(), dir, "ls-files", "--", "*.txt")
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
		t.Run("git の出した理由を誤りに含める", func(t *testing.T) { //nolint:paralleltest // t.Setenv 使用
			_, err := git(t.Context(), newRepository(t), "rev-parse", "--verify", "missing")
			require.ErrorContains(t, err, "fatal:")
		})
	})
}

func Test_changedPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("絞り込みに合うパスだけを、空白や ASCII でない文字も変えずに返す", func(t *testing.T) {
			t.Parallel()

			dir := newRepository(t)
			write(t, dir, "索引 追加.txt", "")
			run(t, dir, "add", "-A")
			require.NoError(t, os.Remove(filepath.Join(dir, "target.txt")))

			got, err := changedPaths(t.Context(), dir, "--cached", "--diff-filter=A")

			require.NoError(t, err)
			assert.Equal(t, []string{"索引 追加.txt"}, got)
		})

		t.Run("違いが無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := changedPaths(t.Context(), newRepository(t))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの外では失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := changedPaths(t.Context(), t.TempDir())

			require.Error(t, err)
		})
	})
}

func Test_withoutRedirects(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリを指す変数だけを除き、渡した並びは変えない", func(t *testing.T) {
			t.Parallel()

			environ := []string{"PATH=/bin", "GIT_DIR=/other/.git", "GIT_INDEX_FILE=/other/index", "GIT_AUTHOR_NAME=test"}

			assert.Equal(t, []string{"PATH=/bin", "GIT_AUTHOR_NAME=test"}, withoutRedirects(environ))
			assert.Equal(t, "GIT_DIR=/other/.git", environ[1])
		})
	})
}
