package main

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	shaA    = "1111111111111111111111111111111111111111"
	shaB    = "2222222222222222222222222222222222222222"
	deleted = "0000000000000000000000000000000000000000"
)

var errBroken = xerrors.New("broken")

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errBroken }

// git は、dir で git を実行し、出力を返します。失敗は出力ごとテストの失敗にします。
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // 引数はテスト内で組み立てた固定値
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	git(t, dir, "add", "--all")
	git(t, dir, "commit", "--quiet", "--no-verify", "-m", name)

	return git(t, dir, "rev-parse", "HEAD")
}

// pushedRepository は、1 件目の commit だけを origin へ push 済みのリポジトリを作り、そのパスを返します。
func pushedRepository(t *testing.T) string {
	t.Helper()

	remote, dir := filepath.Join(t.TempDir(), "remote.git"), t.TempDir()
	git(t, dir, "init", "--quiet", "--bare", remote)
	git(t, dir, "init", "--quiet", "--initial-branch=main")
	git(t, dir, "config", "commit.gpgsign", "false")
	git(t, dir, "config", "core.hooksPath", os.DevNull)
	git(t, dir, "remote", "add", "origin", remote)
	commitFile(t, dir, "base.txt", "base\n")
	git(t, dir, "push", "--quiet", "origin", "main")

	return dir
}

func unpack(t *testing.T, archive io.Reader) map[string]string {
	t.Helper()

	files, reader := map[string]string{}, tar.NewReader(archive)

	for {
		header, err := reader.Next()
		if xerrors.Is(err, io.EOF) {
			return files
		}

		require.NoError(t, err)

		body, err := io.ReadAll(reader)
		require.NoError(t, err)

		files[header.Name] = string(body)
	}
}

func parsed(t *testing.T, output string) map[string]string {
	t.Helper()

	var archive bytes.Buffer

	w := &additionWriter{archive: tar.NewWriter(&archive)}
	require.NoError(t, w.consume(strings.NewReader(output)))
	require.NoError(t, w.archive.Close())

	return unpack(t, &archive)
}

func Test_pipedInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルやパイプはそのまま読む", func(t *testing.T) {
			t.Parallel()

			f, err := os.Create(filepath.Join(t.TempDir(), "input"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })

			assert.Same(t, f, pipedInput(f))
		})

		t.Run("端末のような文字デバイスは空の入力として扱う", func(t *testing.T) {
			t.Parallel()

			f, err := os.Open(os.DevNull)
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })

			assert.IsType(t, &strings.Reader{}, pipedInput(f))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("状態を読めない入力は空の入力として扱う", func(t *testing.T) {
			t.Parallel()

			f, err := os.Create(filepath.Join(t.TempDir(), "input"))
			require.NoError(t, err)
			require.NoError(t, f.Close())

			assert.IsType(t, &strings.Reader{}, pipedInput(f))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足した行を検査のコマンドの標準入力へ渡す", func(t *testing.T) {
			t.Parallel()

			dir, out := pushedRepository(t), filepath.Join(t.TempDir(), "archive")
			sha := commitFile(t, dir, "new.txt", "added\n")

			require.NoError(t, run([]string{"--", "tee", out}, dir, strings.NewReader("")))

			archive, err := os.Open(out) //nolint:gosec // テストが作った一時ファイル
			require.NoError(t, err)
			t.Cleanup(func() { _ = archive.Close() })

			assert.Equal(t, map[string]string{sha + ":new.txt": "added\n"}, unpack(t, archive))
		})

		t.Run("push する commit が無ければ検査のコマンドを呼ばない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"--", "false"}, pushedRepository(t), strings.NewReader("")))
		})

		t.Run("参照の削除だけなら検査のコマンドを呼ばない", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			commitFile(t, dir, "new.txt", "added\n")

			input := "(delete) " + deleted + " refs/heads/x " + shaA + "\n"
			require.NoError(t, run([]string{"--", "false"}, dir, strings.NewReader(input)))
		})

		t.Run("ヘルプ要求は失敗にしない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-h"}, t.TempDir(), strings.NewReader("")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査のコマンドが失敗したら失敗にする", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			commitFile(t, dir, "new.txt", "added\n")

			require.ErrorIs(t, run([]string{"--", "false"}, dir, strings.NewReader("")), errScan)
		})

		t.Run("検査のコマンドが無ければ失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(nil, t.TempDir(), strings.NewReader("")), errNoCommand)
		})

		t.Run("未知のフラグは失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, run([]string{"-nope"}, t.TempDir(), strings.NewReader("")), "failed to parse flags")
		})

		t.Run("読めない push の一覧は失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run([]string{"--", "true"}, t.TempDir(), strings.NewReader("garbage\n")), errMalformedRef)
		})

		t.Run("知らない remote は失敗にする", func(t *testing.T) {
			t.Parallel()

			err := run([]string{"-remote", "nope", "--", "true"}, pushedRepository(t), strings.NewReader(""))
			require.ErrorIs(t, err, errNoRemote)
		})
	})
}

func Test_scan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドの標準入力に渡す", func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "out")
			require.NoError(t, scan(t.Context(), []string{"tee", out}, strings.NewReader("payload")))

			got, err := os.ReadFile(out) //nolint:gosec // テストが作った一時ファイル
			require.NoError(t, err)
			assert.Equal(t, "payload", string(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドを起動できなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			missing := filepath.Join(t.TempDir(), "missing")
			require.ErrorIs(t, scan(t.Context(), []string{missing}, strings.NewReader("")), errScan)
		})
	})
}

func Test_pushedTips(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push する参照の手元の commit だけを返し、削除は数えない", func(t *testing.T) {
			t.Parallel()

			got, err := pushedTips(strings.NewReader(
				"refs/heads/a " + shaA + " refs/heads/a " + deleted + "\n" +
					"(delete) " + deleted + " refs/heads/b " + shaB + "\n" +
					"refs/heads/c " + shaB + " refs/heads/c " + shaA + "\n",
			))
			require.NoError(t, err)
			assert.Equal(t, []string{shaA, shaB}, got)
		})

		t.Run("入力が空なら HEAD を返す", func(t *testing.T) {
			t.Parallel()

			got, err := pushedTips(strings.NewReader("\n"))
			require.NoError(t, err)
			assert.Equal(t, []string{"HEAD"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("項目の数が違う行は失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := pushedTips(strings.NewReader("refs/heads/a " + shaA + "\n"))
			require.ErrorIs(t, err, errMalformedRef)
		})

		t.Run("commit の形をしていない値は、git の引数にせず失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := pushedTips(strings.NewReader("refs/heads/a --all refs/heads/a " + shaA + "\n"))
			require.ErrorIs(t, err, errMalformedRef)
		})

		t.Run("入力を読めなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := pushedTips(iotest.ErrReader(errBroken))
			require.ErrorIs(t, err, errBroken)
		})
	})
}

func Test_archiveAdditions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後の commit で消した行も、足した commit の分として残る", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			sha := commitFile(t, dir, "gone.txt", "added\n")
			git(t, dir, "rm", "--quiet", "gone.txt")
			git(t, dir, "commit", "--quiet", "-m", "remove")

			var archive bytes.Buffer

			w, err := archiveAdditions(t.Context(), &archive, dir, "origin", []string{"HEAD"})
			require.NoError(t, err)
			assert.Equal(t, 2, w.commits)
			assert.Equal(t, 1, w.files)
			assert.Equal(t, map[string]string{sha + ":gone.txt": "added\n"}, unpack(t, &archive))
		})

		t.Run("remote の参照が手元に無ければ、履歴のすべてを対象にする", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			git(t, dir, "remote", "add", "fresh", "../fresh.git")

			w, err := archiveAdditions(t.Context(), io.Discard, dir, "fresh", []string{"HEAD"})
			require.NoError(t, err)
			assert.Equal(t, 1, w.commits)
		})

		t.Run("merge は、衝突を解いたときに書いた行だけを merge の分とする", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			git(t, dir, "switch", "--quiet", "-c", "side")
			side := commitFile(t, dir, "base.txt", "side\n")
			git(t, dir, "switch", "--quiet", "main")
			own := commitFile(t, dir, "base.txt", "own\n")
			git(t, dir, "merge", "--quiet", "--strategy=ours", "--no-commit", "side")
			merge := commitFile(t, dir, "base.txt", "resolved\n")

			var archive bytes.Buffer

			_, err := archiveAdditions(t.Context(), &archive, dir, "origin", []string{"HEAD"})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{
				side + ":base.txt":  "side\n",
				own + ":base.txt":   "own\n",
				merge + ":base.txt": "resolved\n",
			}, unpack(t, &archive))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない remote の名前では失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := archiveAdditions(t.Context(), io.Discard, pushedRepository(t), "nope", []string{"HEAD"})
			require.ErrorIs(t, err, errNoRemote)
		})

		t.Run("git log が失敗したら、commit が 0 件だったことにせず失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := archiveAdditions(t.Context(), io.Discard, pushedRepository(t), "origin", []string{shaA})
			require.ErrorIs(t, err, errGitLog)
		})

		t.Run("書き込めなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			commitFile(t, dir, "new.txt", "added\n")

			_, err := archiveAdditions(t.Context(), brokenWriter{}, dir, "origin", []string{"HEAD"})
			require.ErrorIs(t, err, errBroken)
		})

		t.Run("tar を閉じられなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := archiveAdditions(t.Context(), brokenWriter{}, pushedRepository(t), "origin", []string{"HEAD"})
			require.ErrorIs(t, err, errBroken)
		})
	})
}

func Test_logArgs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞や色の設定、差分を隠す属性があっても、足した行を読める", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			git(t, dir, "config", "diff.noprefix", "true")
			git(t, dir, "config", "color.ui", "always")
			attributes := commitFile(t, dir, ".gitattributes", "*.txt -diff\n")
			sha := commitFile(t, dir, "空 白.txt", "added\n")

			var archive bytes.Buffer

			_, err := archiveAdditions(t.Context(), &archive, dir, "origin", []string{"HEAD"})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{
				attributes + ":.gitattributes": "*.txt -diff\n",
				sha + ":空 白.txt":               "added\n",
			}, unpack(t, &archive))
		})
	})
}

func Test_mergeArgs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親が 3 つある merge で書いた行も読む", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)

			for _, side := range []string{"one", "two"} {
				git(t, dir, "switch", "--quiet", "-c", side, "origin/main")
				commitFile(t, dir, side+".txt", side+"\n")
			}

			git(t, dir, "switch", "--quiet", "main")
			git(t, dir, "merge", "--quiet", "--no-commit", "--no-ff", "one", "two")
			merge := commitFile(t, dir, "own.txt", "own\n")
			require.Len(t, strings.Fields(git(t, dir, "rev-list", "--parents", "--max-count=1", merge)), 4)

			var archive bytes.Buffer

			w, err := archiveAdditions(t.Context(), &archive, dir, "origin", []string{"HEAD"})
			require.NoError(t, err)
			assert.Equal(t, 3, w.commits)
			assert.Equal(t, "own\n", unpack(t, &archive)[merge+":own.txt"])
		})
	})
}

func Test_additionWriter_readLog(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続けて呼ぶと、commit とファイルを積み上げる", func(t *testing.T) {
			t.Parallel()

			dir := pushedRepository(t)
			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			args := append(logArgs(), "HEAD")
			require.NoError(t, w.readLog(t.Context(), dir, args))
			require.NoError(t, w.readLog(t.Context(), dir, args))
			assert.Equal(t, 2, w.commits)
			assert.Equal(t, 2, w.files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git が失敗したら、その理由を付けて失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			err := w.readLog(t.Context(), pushedRepository(t), []string{"log", shaA})
			require.ErrorIs(t, err, errGitLog)
			assert.ErrorContains(t, err, shaA)
		})

		t.Run("git を起動できなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			missing := filepath.Join(t.TempDir(), "missing")
			require.ErrorIs(t, w.readLog(t.Context(), missing, logArgs()), os.ErrNotExist)
		})
	})
}

func Test_additionWriter_consume(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("commit とファイルごとに分け、行番号を元のファイルに合わせる", func(t *testing.T) {
			t.Parallel()

			got := parsed(t, "commit:a\n\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n"+
				"@@ -1 +1 @@\n-old\n+one\n@@ -3,0 +4,2 @@ func\n+four\n+five\n"+
				"diff --git a/y b/y\n--- /dev/null\n+++ b/y\n@@ -0,0 +1 @@\n+y\n"+
				"commit:b\n\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-one\n+uno\n")

			assert.Equal(t, map[string]string{
				"a:x": "one\n\n\nfour\nfive\n",
				"a:y": "y\n",
				"b:x": "uno\n",
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("塊の途中で終わる出力は失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			err := w.consume(strings.NewReader("commit:a\n+++ b/x\n@@ -0,0 +1,2 @@\n+one\n"))
			require.ErrorIs(t, err, errPatch)
		})

		t.Run("出力を読めなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			require.ErrorIs(t, w.consume(iotest.ErrReader(errBroken)), errBroken)
		})
	})
}

func Test_additionWriter_next(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しに似た行も、塊の中なら足された行として読む", func(t *testing.T) {
			t.Parallel()

			got := parsed(t, "commit:a\n+++ b/x\n@@ -1,2 +1,2 @@\n-commit:z\n--- a/z\n+++ b/z\n+@@ -1 +1 @@\n")
			assert.Equal(t, map[string]string{"a:x": "++ b/z\n@@ -1 +1 @@\n"}, got)
		})

		t.Run("commit の行ごとに commit を数える", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard)}
			require.NoError(t, w.next([]byte("commit:a")))
			require.NoError(t, w.next([]byte("commit:b")))
			assert.Equal(t, 2, w.commits)
			assert.Equal(t, "b", w.commit)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前のファイルを書けなければ、次の commit で失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(brokenWriter{}), commit: "a", path: "x"}
			w.body.WriteString("one\n")
			require.ErrorIs(t, w.next([]byte("commit:b")), errBroken)
		})
	})
}

func Test_additionWriter_openFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞と、空白を含むパスの後ろのタブを外す", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{}
			require.NoError(t, w.openFile("b/a b.txt\t"))
			assert.Equal(t, "a b.txt", w.path)
			assert.Equal(t, 1, w.line)
		})

		t.Run("引用されたパスは元の文字に戻す", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{}
			require.NoError(t, w.openFile(`"b/a\"\t\343\201\202"`))
			assert.Equal(t, "a\"\tあ", w.path)
		})

		t.Run("削除されたファイルにはパスを持たせない", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{path: "old"}
			require.NoError(t, w.openFile("/dev/null"))
			assert.Empty(t, w.path)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞の無いパスは失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&additionWriter{}).openFile("x"), errPatch)
		})

		t.Run("引用が壊れたパスは失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&additionWriter{}).openFile(`"b/x`), errPatch)
		})
	})
}

func Test_additionWriter_openHunk(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足された行の始まりまで空行で埋める", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{path: "x", line: 1}
			require.NoError(t, w.openHunk("@@ -2,3 +3,4 @@ func"))
			assert.Equal(t, 3, w.oldLeft)
			assert.Equal(t, 4, w.newLeft)
			assert.Equal(t, 3, w.line)
			assert.Equal(t, "\n\n", w.body.String())
		})

		t.Run("消すだけの塊では何も書かない", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{line: 1}
			require.NoError(t, w.openHunk("@@ -5 +4,0 @@"))
			assert.Equal(t, 1, w.oldLeft)
			assert.Zero(t, w.newLeft)
			assert.Zero(t, w.body.Len())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("merge をまとめた形の見出しは失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&additionWriter{path: "x"}).openHunk("@@@ -1 -1 +1 @@@"), errPatch)
		})

		t.Run("数として読めない見出しは失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{path: "x"}
			require.ErrorIs(t, w.openHunk("@@ -1 +99999999999999999999 @@"), errPatch)
		})

		t.Run("パスが分からないまま足された行があれば失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&additionWriter{}).openHunk("@@ -0,0 +1 @@"), errPatch)
		})
	})
}

func Test_hunkCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("省かれていれば 1 行とする", func(t *testing.T) {
			t.Parallel()

			got, err := hunkCount("")
			require.NoError(t, err)
			assert.Equal(t, 1, got)
		})

		t.Run("書かれた数を返す", func(t *testing.T) {
			t.Parallel()

			got, err := hunkCount("0")
			require.NoError(t, err)
			assert.Zero(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数でなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			_, err := hunkCount("x")
			require.Error(t, err)
		})
	})
}

func Test_additionWriter_hunkLine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足された行だけを残し、残りの行数を減らす", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{oldLeft: 1, newLeft: 1, line: 7}
			require.NoError(t, w.hunkLine([]byte("-old")))
			require.NoError(t, w.hunkLine([]byte(`\ No newline at end of file`)))
			require.NoError(t, w.hunkLine([]byte("+new")))
			assert.Equal(t, "new\n", w.body.String())
			assert.Zero(t, w.oldLeft)
			assert.Zero(t, w.newLeft)
			assert.Equal(t, 8, w.line)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("塊の中にあり得ない行は失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, (&additionWriter{newLeft: 1}).hunkLine([]byte(" context")), errPatch)
		})
	})
}

func Test_additionWriter_flush(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("commit とパスを名前にして書き、次のファイルのために空にする", func(t *testing.T) {
			t.Parallel()

			var archive bytes.Buffer

			w := &additionWriter{archive: tar.NewWriter(&archive), commit: "a", path: "x"}
			w.body.WriteString("one\n")
			require.NoError(t, w.flush())
			require.NoError(t, w.archive.Close())
			assert.Equal(t, map[string]string{"a:x": "one\n"}, unpack(t, &archive))
			assert.Equal(t, 1, w.files)
			assert.Empty(t, w.path)
			assert.Zero(t, w.body.Len())
		})

		t.Run("足された行が無ければファイルを数えない", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard), path: "x"}
			require.NoError(t, w.flush())
			assert.Zero(t, w.files)
			assert.Empty(t, w.path)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("塊の途中なら失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(io.Discard), oldLeft: 1}
			require.ErrorIs(t, w.flush(), errPatch)
		})

		t.Run("書き込めなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			w := &additionWriter{archive: tar.NewWriter(brokenWriter{}), commit: "a", path: "x"}
			w.body.WriteString("one\n")
			require.ErrorIs(t, w.flush(), errBroken)
		})
	})
}
