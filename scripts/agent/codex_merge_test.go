package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	approvedHead = "1111111111111111111111111111111111111111"
	unknownHead  = "2222222222222222222222222222222222222222"

	// fakeGh は、呼ばれた引数を gh.log に残し、base の名前を聞かれたときだけ答える。
	fakeGh = `#!/bin/sh
printf '%s\n' "$*" >> gh.log
case "$*" in *baseRefName*) echo release/v1.0.0 ;; esac
`
	// fakeMake は、VERDICT を判定の出力に、VERDICT_CODE を終了コードにする。
	fakeMake = `#!/bin/sh
[ -z "$VERDICT" ] || printf '%s\n' "$VERDICT"
exit "$VERDICT_CODE"
`
	// fakeGit は、origin への通信だけを置き換え、base の先端を TIP とする。
	fakeGit = `#!/bin/sh
case "$1" in
  ls-remote)
    printf '%s\trefs/copy/%s\n' 3333333333333333333333333333333333333333 "$3"
    if [ -n "$NEXT_TIP" ] && [ -f asked ]; then TIP=$NEXT_TIP; fi
    touch asked
    printf '%s\t%s\n' "$TIP" "$3"
    ;;
  fetch) ;;
  *) exec "$REAL_GIT" "$@" ;;
esac
`
)

// mergeRepoRe は、包みが merge する先。初期化の後の試験でも合うように、包みから読む。
var mergeRepoRe = regexp.MustCompile(`(?m)^repo=(\S+)$`)

// mergeFixture は、GBP を origin に持ち、base の先端を checkout したリポジトリ。
type mergeFixture struct {
	dir  string
	repo string
	env  []string
}

func newMergeFixture(t *testing.T) mergeFixture {
	t.Helper()

	realGit, err := exec.LookPath("git")
	require.NoError(t, err)

	script := readText(t, repositoryFile(t, ".codex/scripts/gh-pr-merge.sh"))
	repo := mergeRepoRe.FindStringSubmatch(script)
	require.NotNil(t, repo)

	f := mergeFixture{dir: physicalTempDir(t), repo: repo[1]}
	bin := physicalTempDir(t)
	writeExecutable(t, filepath.Join(bin, "gh"), fakeGh)
	writeExecutable(t, filepath.Join(bin, "make"), fakeMake)
	writeExecutable(t, filepath.Join(bin, "git"), fakeGit)
	f.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + bin, "REAL_GIT=" + realGit,
		"GIT_CONFIG_NOSYSTEM=1",
	}

	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, ".codex", "scripts"), 0o750))
	writeText(t, filepath.Join(f.dir, ".codex", "scripts", "gh-pr-merge.sh"), script)
	writeText(t, filepath.Join(f.dir, "makefile"), "ci-verdict:\n")
	f.git(t, "init", "--quiet")
	f.git(t, "remote", "add", "origin", "https://"+f.repo+".git")
	f.git(t, "add", ".")
	f.git(t, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "base")
	f.env = append(f.env, "TIP="+f.git(t, "rev-parse", "HEAD"))

	return f
}

func (f mergeFixture) git(t *testing.T, args ...string) string {
	t.Helper()

	got, err := invocation{dir: f.dir, env: f.env, name: "git", args: args}.execute(t.Context())
	require.NoError(t, err)
	require.Zero(t, got.code, got.stderr)

	return strings.TrimSpace(got.stdout)
}

// merge は、判定が verdict を出して code で終わるときの、包みの結果と gh の呼び出しを返します。
func (f mergeFixture) merge(t *testing.T, verdict, code string, args ...string) (result, string) {
	t.Helper()

	env := append([]string{"VERDICT=" + verdict, "VERDICT_CODE=" + code}, f.env...)
	got, err := invocation{
		dir: f.dir, env: env, name: "sh", args: append([]string{".codex/scripts/gh-pr-merge.sh"}, args...),
	}.execute(t.Context())
	require.NoError(t, err)

	calls, err := os.ReadFile(filepath.Join(f.dir, "gh.log"))
	if err != nil {
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	return got, string(calls)
}

func TestCodexMerge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定が通り、承認された head を出したときだけ、その head で merge する", func(t *testing.T) {
			t.Parallel()

			f := newMergeFixture(t)
			got, calls := f.merge(t, approvedHead, "0", "7", approvedHead)
			assert.Zero(t, got.code, got.stderr)
			assert.Contains(t, calls, "pr merge 7 --repo "+f.repo+" --merge --match-head-commit "+approvedHead+"\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		refuses := func(t *testing.T, f mergeFixture, verdict, code string, args ...string) result {
			t.Helper()

			got, calls := f.merge(t, verdict, code, args...)
			assert.NotZero(t, got.code)
			assert.NotContains(t, calls, "pr merge")

			return got
		}

		t.Run("判定が通らなければ、head が出ていても merge しない", func(t *testing.T) {
			t.Parallel()
			refuses(t, newMergeFixture(t), approvedHead, "1", "7", approvedHead)
		})

		t.Run("判定が head を出さなければ merge しない", func(t *testing.T) {
			t.Parallel()
			refuses(t, newMergeFixture(t), "", "0", "7", approvedHead)
		})

		t.Run("head が承認されたものと違えば merge しない", func(t *testing.T) {
			t.Parallel()
			got := refuses(t, newMergeFixture(t), unknownHead, "0", "7", approvedHead)
			assert.Contains(t, got.stderr, "head が承認されたものと違います: "+unknownHead)
		})

		t.Run("判定のコードが base と違えば merge しない", func(t *testing.T) {
			t.Parallel()

			f := newMergeFixture(t)
			writeText(t, filepath.Join(f.dir, "makefile"), "ci-verdict: changed\n")
			got := refuses(t, f, approvedHead, "0", "7", approvedHead)
			assert.Contains(t, got.stderr, "判定のコードが release/v1.0.0 と違います")
		})

		t.Run("判定のコードに未追跡のファイルが足されていれば merge しない", func(t *testing.T) {
			t.Parallel()

			f := newMergeFixture(t)
			writeText(t, filepath.Join(f.dir, "GNUmakefile"), "ci-verdict:\n")
			got := refuses(t, f, approvedHead, "0", "7", approvedHead)
			assert.Contains(t, got.stderr, "判定のコードが release/v1.0.0 と違います")
		})

		t.Run("make が読む手元の設定が commit されていれば merge しない", func(t *testing.T) {
			t.Parallel()

			f := newMergeFixture(t)
			writeText(t, filepath.Join(f.dir, ".gobp-db-slot"), "ci-verdict:\n")
			f.git(t, "add", "--force", ".gobp-db-slot")
			got := refuses(t, f, approvedHead, "0", "7", approvedHead)
			assert.Contains(t, got.stderr, "判定のコードが release/v1.0.0 と違います")
		})

		t.Run("判定の間に base が進めば merge しない", func(t *testing.T) {
			t.Parallel()

			f := newMergeFixture(t)
			f.env = append(f.env, "NEXT_TIP="+unknownHead)
			got := refuses(t, f, approvedHead, "0", "7", approvedHead)
			assert.Contains(t, got.stderr, "判定の間に PR の base が変わりました")
		})

		t.Run("承認された head を渡さなければ何も呼ばない", func(t *testing.T) {
			t.Parallel()

			got, calls := newMergeFixture(t).merge(t, approvedHead, "0", "7")
			assert.Equal(t, 2, got.code)
			assert.Empty(t, calls)
		})

		t.Run("head が省略形なら何も呼ばない", func(t *testing.T) {
			t.Parallel()

			got, calls := newMergeFixture(t).merge(t, approvedHead, "0", "7", approvedHead[:7])
			assert.Equal(t, 2, got.code)
			assert.Empty(t, calls)
		})
	})
}
