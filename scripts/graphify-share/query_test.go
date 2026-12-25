package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const queryTestLock = "graphifyy==0.9.130 \\\n    --hash=sha256:00\n"

func queryTestEnv(question, graph string) func(string) string {
	values := map[string]string{"Q": question, "GRAPH": graph}
	return func(key string) string { return values[key] }
}

func queryTestVersion(out string, err error) resolveTestStep {
	return resolveTestStep{argv: []string{"graphify", "--version"}, out: out, err: err}
}

func queryTestNoAsk(t *testing.T) graphAsker {
	t.Helper()
	return func(io.Writer, io.Writer, ...string) error {
		require.Fail(t, "Graphify に問わないこと")
		return nil
	}
}

func Test_queryGraph(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("鮮度を注記へ出してから問いを変えずに渡し答えだけを出力する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			local := filepath.Join(graphOutput, graphArtifactFile)
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", local, `{"built_at_commit":"`+testArtifactGraph+`"}`)
			question := " $(touch x) \"引用\" $HOME\n"
			run := resolveTestRunner(t, queryTestVersion("graphify 0.9.130\n", nil),
				resolveTestStep{argv: []string{"git", "rev-parse", "--verify", "HEAD"}, out: testArtifactCommit + "\n"},
				resolveTestStep{argv: []string{"git", "merge-base", "--is-ancestor", testArtifactGraph, testArtifactCommit}})
			var asked []string
			ask := func(out, notes io.Writer, args ...string) error {
				asked = args
				_, _ = fmt.Fprintln(notes, "道具の注記")
				_, err := fmt.Fprintln(out, "答え")
				return err
			}
			var out, notes bytes.Buffer

			require.NoError(t, queryGraph(queryTestEnv(question, ""), run, ask, &out, &notes))
			assert.Equal(t, []string{"query", question, "--budget", "8000", "--graph", local}, asked)
			assert.Equal(t, "答え\n", out.String())
			assert.Equal(t, "グラフ: "+local+" / 生成元: "+testArtifactGraph+" / 比較先 HEAD: "+testArtifactCommit+
				" / 鮮度: 古い\n道具の注記\n", notes.String())
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("問いが空白だけなら使い方を示し何も実行しない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := queryGraph(queryTestEnv(" \n", ""), nil, queryTestNoAsk(t), io.Discard, io.Discard)
			require.ErrorIs(t, err, errQueryUsage)
		})
		t.Run("グラフが無ければ版を調べる前に失敗する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := queryGraph(queryTestEnv("問い", ""), nil, queryTestNoAsk(t), io.Discard, io.Discard)
			require.ErrorIs(t, err, errQueryNoGraph)
		})
		t.Run("版が固定と違えば直し方を示し問わない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", "graph.json", "{}")
			run := resolveTestRunner(t, queryTestVersion("graphify 0.9.40\n", nil))
			var out bytes.Buffer

			err := queryGraph(queryTestEnv("問い", "graph.json"), run, queryTestNoAsk(t), &out, io.Discard)
			require.ErrorIs(t, err, errGraphifyVersion)
			require.ErrorContains(t, err, "make graphify-install")
			assert.Empty(t, out.String())
		})
		t.Run("Graphifyが入っていなければ直し方を示し問わない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", "graph.json", "{}")
			run := resolveTestRunner(t, queryTestVersion("", xerrors.New("executable file not found")))

			err := queryGraph(queryTestEnv("問い", "graph.json"), run, queryTestNoAsk(t), io.Discard, io.Discard)
			require.ErrorIs(t, err, errGraphifyVersion)
			require.ErrorContains(t, err, "make graphify-install")
			require.ErrorContains(t, err, "executable file not found")
		})
		t.Run("グラフがJSONでなければ問わない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", "graph.json", "{")
			run := resolveTestRunner(t, queryTestVersion("graphify 0.9.130\n", nil))

			err := queryGraph(queryTestEnv("問い", "graph.json"), run, queryTestNoAsk(t), io.Discard, io.Discard)
			var syntaxErr *json.SyntaxError
			require.ErrorAs(t, err, &syntaxErr)
			require.ErrorContains(t, err, "グラフを JSON として読めません")
		})
		t.Run("鮮度を注記へ書けなければ問わない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", "graph.json", "{}")
			run := resolveTestRunner(t, queryTestVersion("graphify 0.9.130\n", nil),
				resolveTestStep{argv: []string{"git", "rev-parse", "--verify", "HEAD"}, out: testArtifactGraph + "\n"})
			reader, notes := io.Pipe()
			require.NoError(t, reader.Close())

			err := queryGraph(queryTestEnv("問い", "graph.json"), run, queryTestNoAsk(t), io.Discard, notes)
			require.ErrorIs(t, err, io.ErrClosedPipe)
		})
		t.Run("Graphifyが0以外で終わっても出した答えを残して失敗する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, queryTestLock)
			testShareFile(t, ".", "graph.json", "{}")
			run := resolveTestRunner(t, queryTestVersion("graphify 0.9.130\n", nil),
				resolveTestStep{argv: []string{"git", "rev-parse", "--verify", "HEAD"}, out: testArtifactGraph + "\n"})
			ask := func(out, _ io.Writer, _ ...string) error {
				_, _ = fmt.Fprintln(out, "No matching nodes found.")
				return xerrors.New("exit status 4")
			}
			var out bytes.Buffer

			err := queryGraph(queryTestEnv("問い", "graph.json"), run, ask, &out, io.Discard)
			require.ErrorIs(t, err, errQueryFailed)
			require.ErrorContains(t, err, "exit status 4")
			assert.Equal(t, "No matching nodes found.\n", out.String())
		})
	})
}

func Test_selectGraph(t *testing.T) {
	local, shared := filepath.Join(graphOutput, graphArtifactFile), filepath.Join(consumerOutput, graphArtifactFile)

	t.Run("正常系", func(t *testing.T) {
		t.Run("手元と共有の両方があれば手元を選ぶ", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", local, "{}")
			testShareFile(t, ".", shared, "{}")
			got, err := selectGraph("")
			require.NoError(t, err)
			assert.Equal(t, local, got)
		})
		t.Run("手元が無ければ共有を選ぶ", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", shared, "{}")
			got, err := selectGraph("")
			require.NoError(t, err)
			assert.Equal(t, shared, got)
		})
		t.Run("明示されたグラフを手元より優先する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", local, "{}")
			testShareFile(t, ".", "other.json", "{}")
			got, err := selectGraph("other.json")
			require.NoError(t, err)
			assert.Equal(t, "other.json", got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("どちらも無ければ取得と生成の方法を示して失敗する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			_, err := selectGraph("")
			require.ErrorIs(t, err, errQueryNoGraph)
			require.ErrorContains(t, err, "make graphify-fetch")
		})
		t.Run("明示されたグラフが無ければ既定のグラフへ替えずに失敗する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", local, "{}")
			_, err := selectGraph("missing.json")
			require.ErrorIs(t, err, errQueryNoGraph)
			require.ErrorContains(t, err, "missing.json")
		})
		t.Run("グラフの有無を確かめられなければ無いものとせず失敗する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", "other.json", "{}")
			_, err := selectGraph(filepath.Join("other.json", graphArtifactFile))
			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.NotErrorIs(t, err, errQueryNoGraph)
		})
	})
}

func Test_graphSource(t *testing.T) {
	t.Parallel()
	source := func(t *testing.T, contents string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		testShareFile(t, dir, "graph.json", contents)
		return graphSource(filepath.Join(dir, "graph.json"))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("グラフを生成したコミットを返す", func(t *testing.T) {
			t.Parallel()
			got, err := source(t, `{"built_at_commit":"`+testArtifactGraph+`"}`)
			require.NoError(t, err)
			assert.Equal(t, testArtifactGraph, got)
		})
		t.Run("コミットの記録が無ければ不明を返す", func(t *testing.T) {
			t.Parallel()
			got, err := source(t, "{}")
			require.NoError(t, err)
			assert.Equal(t, "不明", got)
		})
		t.Run("記録がコミットの形でなければ不明を返す", func(t *testing.T) {
			t.Parallel()
			got, err := source(t, `{"built_at_commit":"main"}`)
			require.NoError(t, err)
			assert.Equal(t, "不明", got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("JSONでなければ不明とせず失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := source(t, "{")
			var syntaxErr *json.SyntaxError
			require.ErrorAs(t, err, &syntaxErr)
		})
		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphSource(filepath.Join(t.TempDir(), "graph.json"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_askGraphify(t *testing.T) {
	stub := func(t *testing.T, script string) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "graphify")
		require.NoError(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // テスト用の実行ファイルなので実行権限が要ります。
		t.Setenv("PATH", dir+":/usr/bin:/bin")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("引数をシェルに解釈させず答えと注記を別々に流す", func(t *testing.T) { //nolint:paralleltest // stub が t.Setenv を使うため並列化できません。
			stub(t, "#!/bin/sh\nprintf '%s\\n' \"$@\"\necho note >&2\n")
			var out, notes bytes.Buffer
			require.NoError(t, askGraphify(&out, &notes, "query", `$(echo x) "y"`))
			assert.Equal(t, "query\n$(echo x) \"y\"\n", out.String())
			assert.Equal(t, "note\n", notes.String())
		})
		t.Run("環境を引き継ぎホームのスキルの自動更新を止めて呼ぶ", func(t *testing.T) {
			stub(t, "#!/bin/sh\necho \"$GRAPHIFY_NO_AUTO_REFRESH:$GRAPHIFY_TEST_INHERITED\"\n")
			t.Setenv("GRAPHIFY_TEST_INHERITED", "kept")
			t.Setenv("GRAPHIFY_NO_AUTO_REFRESH", "0")
			var out bytes.Buffer
			require.NoError(t, askGraphify(&out, io.Discard, "query", "x"))
			assert.Equal(t, "1:kept\n", out.String())
		})
	})
	t.Run("異常系", func(t *testing.T) { //nolint:paralleltest // stub が t.Setenv を使うため並列化できません。
		t.Run("0以外で終わればエラーを返し出力は残す", func(t *testing.T) { //nolint:paralleltest // stub が t.Setenv を使うため並列化できません。
			stub(t, "#!/bin/sh\necho partial\nexit 4\n")
			var out bytes.Buffer
			err := askGraphify(&out, io.Discard, "query", "x")
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, 4, exitErr.ExitCode())
			assert.Equal(t, "partial", strings.TrimSpace(out.String()))
		})
	})
}
