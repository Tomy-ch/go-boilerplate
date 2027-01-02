package dbslot

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_hasGitEntry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("祖先に .git があれば真を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), dirPerm))
			nested := filepath.Join(root, "a", "b")
			require.NoError(t, os.MkdirAll(nested, dirPerm))

			assert.True(t, hasGitEntry(nested))
		})

		t.Run("リンク worktree の .git はファイルでも真を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /repo/.git/worktrees/wt1\n"), filePerm))

			assert.True(t, hasGitEntry(root))
		})

		t.Run("祖先に .git が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			// t.TempDir() は /tmp 配下（git 管理外）なので、根まで遡っても .git は見つからない。
			assert.False(t, hasGitEntry(t.TempDir()))
		})
	})
}

func TestGitContext_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 不在は git-unavailable を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "git-unavailable", GitUnavailable.String())
		})

		t.Run("非リポジトリは no-repository を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "no-repository", GitNoRepository.String())
		})

		t.Run("主 checkout は main-checkout を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "main-checkout", GitMainCheckout.String())
		})

		t.Run("リンク worktree は linked-worktree を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "linked-worktree", GitLinkedWorktree.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未定義の値は unknown へ落とし、数値を露出させない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "unknown", GitContext(99).String())
		})
	})
}

func TestResolver_absDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスは root 起点の絶対パスへ揃える", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{})

			assert.Equal(t, filepath.Join(root, ".git"), r.absDir(".git"))
		})

		t.Run("絶対パスはそのまま扱う", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{})

			assert.Equal(t, filepath.FromSlash("/repo/.git"), r.absDir(filepath.FromSlash("/repo/.git")))
		})

		t.Run("同じ場所を指す表記揺れを同一の値へ畳む", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{})

			assert.Equal(t, r.absDir(".git"), r.absDir("./a/../.git"))
		})
	})
}

func TestResolver_inspectGit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 実行ファイルも .git も無ければ GitUnavailable を返し失敗させない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitUnavailable, got)
		})

		t.Run("git が失敗し .git も無ければ GitNoRepository を返し失敗させない", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: false})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitNoRepository, got)
		})

		t.Run("git-dir と git-common-dir が一致すれば主 checkout と判定する", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got)
		})

		t.Run("git-dir と git-common-dir が食い違えばリンク worktree と判定する", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitLinkedWorktree, got)
		})

		t.Run("相対と絶対が混ざっても同一箇所なら主 checkout と判定する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			r, _ := newResolver(t, root, probeStub{dirs: ".git\n" + filepath.Join(root, ".git") + "\n"})

			got, err := r.inspectGit(t.Context())
			require.NoError(t, err)
			assert.Equal(t, GitMainCheckout, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git 実行ファイルが無いのに .git が在れば、errGitMissing を返す", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{lookErr: errGitFailed, hasGitEntry: true})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitMissing)
		})

		t.Run("git が失敗しても .git があれば素通りさせず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})

		t.Run("git の出力が 2 フィールドでなければ失敗させる", func(t *testing.T) {
			t.Parallel()

			r, _ := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n"})

			_, err := r.inspectGit(t.Context())
			require.ErrorIs(t, err, errGitLayoutUnreadable)
		})
	})
}

func TestGitBranch(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("主 checkout を指す GIT_DIR があっても、root のブランチ名を返す", func(t *testing.T) {
			main, linked := newLinkedWorktree(t)
			t.Setenv("GIT_DIR", filepath.Join(main, ".git"))

			assert.Equal(t, "linked", GitBranch(t.Context(), linked))
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
		t.Run("リポジトリでなければ - を返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			assert.Equal(t, "-", GitBranch(t.Context(), t.TempDir()))
		})
	})
}

func Test_realGitProbe(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("3 つの依存をすべて結線して返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			p := realGitProbe()

			assert.NotNil(t, p.LookGit)
			assert.NotNil(t, p.GitDirs)
			assert.NotNil(t, p.HasGitEntry)
		})

		t.Run("HasGitEntry は .git の実在を見る実装を指す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			root := t.TempDir()
			p := realGitProbe()

			assert.False(t, p.HasGitEntry(root))
			require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), dirPerm))
			assert.True(t, p.HasGitEntry(root))
		})

		t.Run("主 checkout を指す GIT_DIR があっても、リンク worktree の構成を返す", func(t *testing.T) {
			main, linked := newLinkedWorktree(t)
			t.Setenv("GIT_DIR", filepath.Join(main, ".git"))

			out, err := realGitProbe().GitDirs(t.Context(), linked)
			require.NoError(t, err)

			fields := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			require.Len(t, fields, gitDirsFields)
			assert.NotEqual(t, fields[0], fields[1])
		})
	})

	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
		t.Run("GitDirs は非リポジトリでエラーを返す", func(t *testing.T) { //nolint:paralleltest // 同じテストの中で t.Setenv を使うため並列化不可
			_, err := realGitProbe().GitDirs(t.Context(), t.TempDir())
			require.Error(t, err)
		})
	})
}

// newLinkedWorktree は、使い捨てのリポジトリの主 checkout とリンク worktree の場所を返します。
func newLinkedWorktree(t *testing.T) (string, string) {
	t.Helper()

	base := t.TempDir()
	main, linked := filepath.Join(base, "main"), filepath.Join(base, "linked")

	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main", main},
		{
			"-C", main, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
			"commit", "--quiet", "--allow-empty", "-m", "init",
		},
		{"-C", main, "worktree", "add", "--quiet", "-b", "linked", linked},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // 引数はテスト内で組み立てた固定値
		cmd.Env = withoutGitRedirects(os.Environ())

		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	return main, linked
}

func Test_withoutGitRedirects(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリを見せる変数だけを除き、渡した環境は変えない", func(t *testing.T) {
			t.Parallel()

			environ := []string{
				"PATH=/bin", "GIT_AUTHOR_NAME=test",
				"GIT_DIR=/other", "GIT_WORK_TREE=/other", "GIT_INDEX_FILE=/other", "GIT_COMMON_DIR=/other",
				"GIT_OBJECT_DIRECTORY=/other", "GIT_NAMESPACE=other", "GIT_PREFIX=other",
			}
			before := slices.Clone(environ)

			got := withoutGitRedirects(environ)

			assert.Equal(t, []string{"PATH=/bin", "GIT_AUTHOR_NAME=test"}, got)
			assert.Equal(t, before, environ)
		})
	})
}
