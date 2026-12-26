package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/exec"
	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

type fixture struct{ dir string }

func (f fixture) Output(ctx context.Context, _ string, _ []string, name string, args []string) ([]byte, error) {
	env := []string{
		"GIT_DIR=" + filepath.Join(f.dir, ".git"),
		"GIT_WORK_TREE=" + f.dir,
		"GIT_INDEX_FILE=" + filepath.Join(f.dir, ".git", "index"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}

	return exec.OS{}.Output(ctx, f.dir, env, name, args)
}

func (f fixture) git(t *testing.T, args ...string) string {
	t.Helper()

	isolated := []string{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}
	out, err := f.Output(t.Context(), "", nil, "git", append(isolated, args...))
	require.NoError(t, err)

	return strings.TrimSpace(string(out))
}

func (f fixture) write(t *testing.T, file string) {
	t.Helper()

	target := filepath.Join(f.dir, file)
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
	require.NoError(t, os.WriteFile(target, []byte("fixture\n"), 0o600))
}

func newFixture(t *testing.T) fixture {
	t.Helper()

	repo := fixture{dir: t.TempDir()}
	repo.git(t, "init", "--quiet", "-b", "base")
	repo.write(t, "guide.md")
	repo.git(t, "add", "--all")
	repo.git(t, "commit", "--quiet", "-m", "initial")

	return repo
}

func (f fixture) merge(t *testing.T) string {
	t.Helper()

	f.git(t, "switch", "--quiet", "-c", "pr")
	f.git(t, "add", "--all")
	f.git(t, "commit", "--quiet", "-m", "change")
	head := f.git(t, "rev-parse", "HEAD")
	f.git(t, "switch", "--quiet", "base")
	f.git(t, "merge", "--quiet", "--no-ff", "--no-edit", "pr")

	return head
}

func mergedFile(t *testing.T, file string) (fixture, string) {
	t.Helper()

	repo := newFixture(t)
	repo.write(t, file)

	return repo, repo.merge(t)
}

func decision(t *testing.T, repo fixture, args ...string) string {
	t.Helper()

	var stdout bytes.Buffer
	require.NoError(t, run(t.Context(), repo, args, &stdout))

	return stdout.String()
}

func unchangedAfter(t *testing.T, file string) bool {
	t.Helper()

	repo, _ := mergedFile(t, file)

	return inputsUnchanged(t.Context(), repo)
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入力に差分が無いと確かめられれば skip と書く", func(t *testing.T) {
			t.Parallel()

			repo, head := mergedFile(t, "internal/example.go")
			assert.Equal(t, "skip\n", decision(t, repo, head))
		})

		t.Run("入力に差分があれば何も書かない", func(t *testing.T) {
			t.Parallel()

			repo, head := mergedFile(t, "README.md")
			assert.Empty(t, decision(t, repo, head))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR の先端を 1 つだけ渡されなければ何も書かない", func(t *testing.T) {
			t.Parallel()

			repo, head := mergedFile(t, "internal/example.go")
			assert.Empty(t, decision(t, repo))
			assert.Empty(t, decision(t, repo, ""))
			assert.Empty(t, decision(t, repo, head, head))
		})

		t.Run("PR の先端と違うコミットを渡されれば何も書かない", func(t *testing.T) {
			t.Parallel()

			repo, _ := mergedFile(t, "internal/example.go")
			assert.Empty(t, decision(t, repo, repo.git(t, "rev-parse", "HEAD")))
		})

		t.Run("結果を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			repo, head := mergedFile(t, "internal/example.go")
			require.ErrorIs(t, run(t.Context(), repo, []string{head}, failingWriter{}), errWrite)
		})
	})
}

func Test_isMergeOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("マージした側の先端を見分ける", func(t *testing.T) {
			t.Parallel()

			repo, head := mergedFile(t, "internal/example.go")
			assert.True(t, isMergeOf(t.Context(), repo, head))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違うコミットと空の指定を受け取らない", func(t *testing.T) {
			t.Parallel()

			repo, _ := mergedFile(t, "internal/example.go")
			assert.False(t, isMergeOf(t.Context(), repo, repo.git(t, "rev-parse", "HEAD")))
			assert.False(t, isMergeOf(t.Context(), repo, ""))
		})

		t.Run("マージコミットでなければ受け取らない", func(t *testing.T) {
			t.Parallel()

			repo := newFixture(t)
			assert.False(t, isMergeOf(t.Context(), repo, repo.git(t, "rev-parse", "HEAD")))
		})
	})
}

func Test_inputsUnchanged(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入力でないファイルの差分を無視する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, unchangedAfter(t, "internal/example.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書と書式の設定の差分を見つける", func(t *testing.T) {
			t.Parallel()

			assert.False(t, unchangedAfter(t, "README.md"))
			assert.False(t, unchangedAfter(t, "docs/sub/guide.md"))
			assert.False(t, unchangedAfter(t, ".markdownlint-cli2.yaml"))
		})

		t.Run("検査の道具と環境の差分を見つける", func(t *testing.T) {
			t.Parallel()

			assert.False(t, unchangedAfter(t, "mise.tool.toml"))
			assert.False(t, unchangedAfter(t, "scripts/pnpm-workspace.yaml"))
			assert.False(t, unchangedAfter(t, "scripts/lib/fs.ts"))
			assert.False(t, unchangedAfter(t, "scripts/lint/mermaid-lint/main.ts"))
			assert.False(t, unchangedAfter(t, "scripts/lint/markdown-format-needed/main.go"))
			assert.False(t, unchangedAfter(t, ".github/actions/setup-mise/action.yaml"))
		})

		t.Run("文書の削除も差分として見つける", func(t *testing.T) {
			t.Parallel()

			repo := newFixture(t)
			require.NoError(t, os.Remove(filepath.Join(repo.dir, "guide.md")))
			repo.merge(t)
			assert.False(t, inputsUnchanged(t.Context(), repo))
		})

		t.Run("比べるコミットが無ければ、差分が無いとは答えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, inputsUnchanged(t.Context(), newFixture(t)))
		})
	})
}
