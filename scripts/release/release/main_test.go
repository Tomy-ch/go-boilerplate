package main

import (
	"bytes"
	"flag"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/ghtarget"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	tagListCall       = "git ls-remote --tags --refs origin"
	remotesCall       = "git remote"
	settingsCall      = "git config --null --list"
	readURLCall       = "git remote get-url origin"
	pushURLCall       = "git remote get-url --push --all origin"
	statusCall        = "git status --porcelain --untracked-files=normal"
	localTagCall      = "git tag --list --format=%(objectname) %(*objectname) v1.2.4"
	headCall          = "git rev-parse HEAD"
	fetchCall         = "git fetch --no-tags --refmap= origin +refs/heads/production:refs/remotes/origin/production"
	aheadCall         = "git for-each-ref --no-merged=refs/remotes/origin/production refs/heads/production"
	switchCall        = "git switch -C production refs/remotes/origin/production"
	resetCall         = "git reset --hard refs/remotes/origin/production"
	localObjectCall   = "git rev-parse refs/tags/v1.2.4"
	remoteObjectCall  = "git ls-remote --tags --refs origin refs/tags/v1.2.4"
	annotateTagCall   = "git tag -a v1.2.4 -F .github/release/v1.2.4.md"
	tagPushCall       = "git push --no-follow-tags origin refs/tags/v1.2.4:refs/tags/v1.2.4"
	releaseCreateCall = "gh release create v1.2.4 --verify-tag --title v1.2.4 --notes-file .github/release/v1.2.4.md"
	branchCreateCall  = "git switch -c release/v1.3.0 tip^{commit}"
	branchPushCall    = "git push --no-follow-tags origin tip^{commit}:refs/heads/release/v1.3.0"
	defaultBranchCall = "gh repo edit --default-branch release/v1.3.0"
	branchSwitchCall  = "git switch release/v1.3.0"
	remoteBranchCall  = "git ls-remote --heads origin refs/heads/release/v1.3.0"
	localBranchCall   = "git for-each-ref --format=%(objectname)%09%(refname) refs/heads/release/v1.3.0"
	tipCall           = "git rev-parse refs/remotes/origin/production"
)

var errFakeCommand = xerrors.New("fake command failed")

// fakeRunner は、git / gh を起動せず、呼び出しの順を控えて、設定した出力や失敗を返す実行器。
// 公開の操作の試験方針は scripts/README.md の Test Strategy を参照。
type fakeRunner struct {
	// calls は、run / output が呼ばれた順の「実行ファイル 引数...」表記。
	calls []string
	// outputs は、output が返す標準出力（キーは calls と同じ表記）。
	outputs map[string]string
	// failOn は、この表記の呼び出しだけを失敗させます（空なら常に成功）。
	failOn string
}

// TestMain は、走らせる環境に在る GH_REPO と GIT_CONFIG を外します。並列の試験は t.Setenv を使えません。
func TestMain(m *testing.M) {
	if err := xerrors.Join(os.Unsetenv("GH_REPO"), os.Unsetenv("GIT_CONFIG")); err != nil {
		log.Fatal(err)
	}

	os.Exit(m.Run())
}

func (f *fakeRunner) runner() runner {
	return runner{run: f.run, output: f.output}
}

func (f *fakeRunner) run(s step) error {
	call := s.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return errFakeCommand
	}

	return nil
}

func (f *fakeRunner) output(name string, args ...string) (string, error) {
	call := step{name: name, args: args}.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return "", errFakeCommand
	}

	return f.outputs[call], nil
}

// taggableRunner は、v1.2.3 を最新タグとして返す実行器を用意します。
func taggableRunner() *fakeRunner {
	return &fakeRunner{outputs: map[string]string{tagListCall: "aaa\trefs/tags/v1.2.3\n"}}
}

// splitRunner は、f の origin の push 先を、読み取り先と違うリポジトリにします。
func splitRunner(f *fakeRunner) *fakeRunner {
	f.outputs[remotesCall] = "origin\n"
	f.outputs[readURLCall] = "https://example.com/example-org/example-api.git\n"
	f.outputs[pushURLCall] = "https://example.com/fork/example-api.git\n"

	return f
}

// branchableRunner は、v1.2.3 を最新タグ、tip を production の先端として返す実行器を用意します。
func branchableRunner() *fakeRunner {
	f := taggableRunner()
	f.outputs[tipCall] = "tip\n"

	return f
}

// noteDir は、v1.2.3 の次のパッチ版にあたるリリースノートを置いた一時ディレクトリを返します。
func noteDir(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, releaseNoteDir), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, notePath("v1.2.4")), []byte("note\n"), 0o600))

	return dir
}

// captureLog はプロセス共通の標準ロガーの出力先を差し替えるため、使うテストは並列化できません。
func captureLog(t *testing.T) func() string {
	t.Helper()

	var buf bytes.Buffer

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	return buf.String
}

// isolateGit は、このテストが起動する git を、外から渡された環境変数と設定から切り離します。
// GIT_DIR などが残ると、作業ディレクトリに関わらず、別のリポジトリを変えます。
func isolateGit(t *testing.T) {
	t.Helper()

	names, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--local-env-vars").Output()
	require.NoError(t, err)

	for name := range strings.FieldsSeq(string(names)) {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_NAMESPACE", "")
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
}

// staleClone は、production が 1 つ古いままの手元と、その origin のパスを返します。
// origin も一時ディレクトリに在るので、push は外へ出ません。
func staleClone(t *testing.T) (string, string) {
	t.Helper()

	origin, dir := newRepo(t), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(origin, "go.mod"), []byte("old\n"), 0o600))
	gitIn(t, origin, "add", "go.mod")
	gitIn(t, origin, "commit", "-q", "-m", "old")
	gitIn(t, origin, "tag", "-a", "v1.2.3", "-m", "v1.2.3")
	gitIn(t, dir, "clone", "-q", origin, ".")
	gitIn(t, dir, "config", "user.email", "t@example.com")
	gitIn(t, dir, "config", "user.name", "t")
	gitIn(t, dir, "switch", "-q", "-c", "work")

	hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o750))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ncp go.mod .git/seen\n"), 0o700)) //nolint:gosec // フックには実行の権限が要る

	require.NoError(t, os.MkdirAll(filepath.Join(origin, releaseNoteDir), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(origin, notePath("v1.2.4")), []byte("note\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(origin, "go.mod"), []byte("new\n"), 0o600))
	gitIn(t, origin, "add", ".")
	gitIn(t, origin, "commit", "-q", "-m", "new")

	return dir, origin
}

// withoutPublishing は、git をホストで動かし、gh を動かさない実行器を返します。failOn の手順だけを失敗させます。
func withoutPublishing(t *testing.T, failOn string) runner {
	t.Helper()

	r := hostRunner()
	host := r.run
	r.run = func(s step) error {
		switch {
		case s.String() == failOn:
			return errFakeCommand
		case s.name != "git":
			return nil
		default:
			return host(s)
		}
	}

	return r
}

// recorded は、r が走らせた手順の控えを足します。
func recorded(r runner) (runner, *[]string) {
	ran := make([]string, 0)
	host := r.run
	r.run = func(s step) error {
		ran = append(ran, s.String())

		return host(s)
	}

	return r, &ran
}

func gitOutputIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	//nolint:gosec // 引数は本ファイル内のリテラルと t.TempDir のパス
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(t, err)

	return string(out)
}

// writeNote は、作業ディレクトリを一時ディレクトリへ移し、v1.2.3 の次のパッチ版にあたる
// リリースノートを置きます。
func writeNote(t *testing.T) {
	t.Helper()

	t.Chdir(noteDir(t))
}

func commands(steps []step) []string {
	got := make([]string, 0, len(steps))
	for _, s := range steps {
		got = append(got, s.String())
	}

	return got
}

// gitIn は、一時リポジトリに対して git を実行します。ホストの設定に左右されないよう
// 著者と署名を固定します。
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()

	base := []string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}

	//nolint:gosec // 引数は本ファイル内のリテラルと t.TempDir のパス
	out, err := exec.CommandContext(t.Context(), "git", append(base, args...)...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// newRepo は、origin を自分自身へ向けた production ブランチ 1 本のリポジトリを用意します。
// origin がローカルパスなので、fetch も ls-remote も実際の GitHub には触れません。
func newRepo(t *testing.T) string {
	t.Helper()
	isolateGit(t)

	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "production")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o600))
	gitIn(t, dir, "add", "README.md")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	gitIn(t, dir, "remote", "add", "origin", dir)
	gitIn(t, dir, "fetch", "-q", "--tags", "origin")

	return dir
}

func Test_parseVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("vX.Y.Z を各要素へ分解する", func(t *testing.T) {
			t.Parallel()
			v, ok := parseVersion("v1.2.3")
			require.True(t, ok)
			assert.Equal(t, version{major: 1, minor: 2, patch: 3}, v)
		})

		t.Run("前後の空白を無視する", func(t *testing.T) {
			t.Parallel()
			v, ok := parseVersion("  v0.0.0\r")
			require.True(t, ok)
			assert.Equal(t, "v0.0.0", v.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞 v を欠く 1.2.3 は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("1.2.3")
			assert.False(t, ok)
		})

		t.Run("patch を欠く v1.2 は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("v1.2")
			assert.False(t, ok)
		})

		t.Run("要素が多い v1.2.3.4 は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("v1.2.3.4")
			assert.False(t, ok)
		})

		t.Run("プレリリース付きの v1.2.3-rc1 は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("v1.2.3-rc1")
			assert.False(t, ok)
		})

		t.Run("リリースブランチ名 release/v1.2.3 は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("release/v1.2.3")
			assert.False(t, ok)
		})

		t.Run("空文字は受け付けない", func(t *testing.T) {
			t.Parallel()
			_, ok := parseVersion("")
			assert.False(t, ok)
		})
	})
}

func Test_latestVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("数値順で比較するため v1.10.0 は v1.9.0 より新しい", func(t *testing.T) {
			t.Parallel()
			v, ok := latestVersion("v1.9.0\nv1.10.0\nv1.2.0\n")
			require.True(t, ok)
			assert.Equal(t, "v1.10.0", v.String())
		})

		t.Run("リリースタグ以外の行は無視する", func(t *testing.T) {
			t.Parallel()
			v, ok := latestVersion("v0.1.0\nnightly\nv1.0.0-rc1\nv0.2.0\n")
			require.True(t, ok)
			assert.Equal(t, "v0.2.0", v.String())
		})

		t.Run("major が大きいものを優先する", func(t *testing.T) {
			t.Parallel()
			v, ok := latestVersion("v2.0.0\nv1.99.99\n")
			require.True(t, ok)
			assert.Equal(t, "v2.0.0", v.String())
		})

		// major と minor が並んだ場合の順序が決まらないと、起点を取り違えて既存タグへ
		// 打ち直すか、番号を飛ばした次バージョンになる。
		t.Run("major と minor が同じなら patch が大きいものを優先する", func(t *testing.T) {
			t.Parallel()
			v, ok := latestVersion("v1.2.3\nv1.2.10\nv1.2.4\n")
			require.True(t, ok)
			assert.Equal(t, "v1.2.10", v.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースタグが 1 つも無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()
			_, ok := latestVersion("nightly\nv1.0.0-rc1\n")
			assert.False(t, ok)
		})

		t.Run("出力が空でも見つからないと返す", func(t *testing.T) {
			t.Parallel()
			_, ok := latestVersion("")
			assert.False(t, ok)
		})
	})
}

func Test_bump(t *testing.T) {
	t.Parallel()

	base := version{major: 1, minor: 2, patch: 3}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("patch は最下位だけを進める", func(t *testing.T) {
			t.Parallel()
			v, err := bump(base, "patch")
			require.NoError(t, err)
			assert.Equal(t, "v1.2.4", v.String())
		})

		t.Run("minor は patch を 0 へ戻す", func(t *testing.T) {
			t.Parallel()
			v, err := bump(base, "minor")
			require.NoError(t, err)
			assert.Equal(t, "v1.3.0", v.String())
		})

		t.Run("major は minor と patch を 0 へ戻す", func(t *testing.T) {
			t.Parallel()
			v, err := bump(base, "major")
			require.NoError(t, err)
			assert.Equal(t, "v2.0.0", v.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未知の粒度は拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := bump(base, "hotfix")
			require.ErrorIs(t, err, errUnknownBump)
			assert.Contains(t, err.Error(), "unknown -bump")
		})
	})
}

func Test_syncProductionSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("production を、切り替えと同時に origin の最新へ揃える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{
				switchCall,
				resetCall,
			}, commands(syncProductionSteps()))
		})
	})
}

func Test_tagStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースノートを本文に注釈付きのタグを打つ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, annotateTagCall, tagStep("v1.2.4", notePath("v1.2.4")).String())
		})
	})
}

func Test_fetchTipStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得元と置き場所の両方を名指しして、渡したブランチだけを取得する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, fetchCall, fetchTipStep("production").String())
			assert.Equal(t, "git fetch --no-tags --refmap= origin +refs/heads/staging:refs/remotes/origin/staging",
				fetchTipStep("staging").String())
		})
	})
}

func Test_tagPushStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したタグだけを origin へ push する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tagPushCall, tagPushStep("v1.2.4").String())
		})
	})
}

func Test_branchPushStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したコミットを、宛先のブランチを省略しない名前で指して push する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, branchPushCall, branchPushStep("tip", "release/v1.3.0").String())
		})
	})
}

func Test_releaseStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグと同じ題と、リリースノートの本文で Release を作る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, releaseCreateCall, releaseStep("v1.2.4", notePath("v1.2.4")).String())
		})
	})
}

func Test_remoteTagNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグの参照から、名前だけを 1 行に 1 つずつ取り出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "v1.2.3\ntopic/v9.9.9",
				remoteTagNames("aaa\trefs/tags/v1.2.3\nbbb\trefs/heads/v8.8.8\nccc\trefs/tags/topic/v9.9.9\n"))
		})

		t.Run("タグが 1 つも無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, remoteTagNames(""))
		})
	})
}

func Test_createBranchStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したコミットから切る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, branchCreateCall, createBranchStep("tip", "release/v1.3.0").String())
		})
	})
}

func Test_defaultBranchStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したブランチをデフォルトブランチにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, defaultBranchCall, defaultBranchStep("release/v1.3.0").String())
		})
	})
}

func Test_findObject(t *testing.T) {
	t.Parallel()

	const ref = "refs/heads/release/v1.3.0"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾が同じ別の名前を飛ばし、名前の全体が同じ行の ID を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "bbb", findObject("aaa\trefs/heads/old/"+ref+"\nbbb\t"+ref+"\n", ref))
		})

		t.Run("同じ名前の行が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, findObject("aaa\trefs/heads/old/"+ref+"\n", ref))
			assert.Empty(t, findObject("", ref))
		})
	})
}

func Test_notePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースノートは .github/release 配下の <version>.md", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ".github/release/v1.0.0.md", notePath("v1.0.0"))
		})
	})
}

func Test_version_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("各要素をドットで繋いだ vX.Y.Z を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "v1.10.2", version{major: 1, minor: 10, patch: 2}.String())
		})

		// この書式は、GitHub Release のタグ指定とリリースノートのパスの両方に使われる。
		t.Run("ゼロの要素も省略しない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "v0.0.0", version{}.String())
		})
	})
}

func Test_step_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行ファイル名と引数を空白で繋ぐ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "git push origin v1.0.0", step{name: "git", args: []string{"push", "origin", "v1.0.0"}}.String())
		})

		t.Run("引数を持たない手順でも実行ファイル名が分かる", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, step{name: "gh"}.String(), "gh")
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功したコマンドはエラーを返さない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, run(step{name: "git", args: []string{"--version"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// どの手順で落ちたかが分からないと、途中まで進んだ状態から手作業で復旧できない。
		t.Run("失敗したコマンドはどの手順かを含めて返す", func(t *testing.T) {
			t.Parallel()
			err := run(step{name: "git", args: []string{"no-such-subcommand"}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed: git no-such-subcommand")
		})
	})
}

func Test_runner_runAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("与えた手順を順に実行する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
			require.NoError(t, hostRunner().runAll([]step{
				{name: "touch", args: []string{first}},
				{name: "touch", args: []string{second}},
			}))
			assert.FileExists(t, first)
			assert.FileExists(t, second)
		})

		t.Run("手順が無ければ何もせず成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, hostRunner().runAll(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// 手順にはタグの push や Release の作成が並ぶため、失敗を跨いで進むと取り消せない。
		t.Run("失敗した時点で以降の手順を実行しない", func(t *testing.T) {
			t.Parallel()
			skipped := filepath.Join(t.TempDir(), "skipped")
			err := hostRunner().runAll([]step{
				{name: "git", args: []string{"no-such-subcommand"}},
				{name: "touch", args: []string{skipped}},
			})
			require.Error(t, err)
			assert.NoFileExists(t, skipped)
		})
	})
}

func Test_hostRunner(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("run はホストのコマンドを実行する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, hostRunner().run(step{name: "git", args: []string{"--version"}}))
		})

		t.Run("output はホストのコマンドの標準出力を返す", func(t *testing.T) {
			t.Parallel()
			got, err := hostRunner().output("echo", "v1.0.0")
			require.NoError(t, err)
			assert.Equal(t, "v1.0.0\n", got)
		})
	})
}

func Test_output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// 出力はタグ一覧と作業ツリーの汚れ判定の入力になるため、加工せずに渡す。
		t.Run("標準出力をそのまま返す", func(t *testing.T) {
			t.Parallel()
			got, err := output("echo", "hello")
			require.NoError(t, err)
			assert.Equal(t, "hello\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したコマンドは引数まで含めて返す", func(t *testing.T) {
			t.Parallel()
			got, err := output("git", "no-such-subcommand")
			require.Error(t, err)
			assert.Empty(t, got)
			assert.Contains(t, err.Error(), "failed: git no-such-subcommand")
		})
	})
}

func Test_command(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった後に子の出力を待つ時間を 5 秒までにする", func(t *testing.T) {
			t.Parallel()

			cmd := command(t.Context(), "git", "status")

			assert.Equal(t, []string{"git", "status"}, cmd.Args)
			assert.Equal(t, 5*time.Second, cmd.WaitDelay)
		})
	})
}

func Test_remoteBranchCommit(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("origin のブランチが指すコミットを返す", func(t *testing.T) {
			dir := newRepo(t)
			t.Chdir(dir)

			got, err := remoteBranchCommit(hostRunner(), "production")

			require.NoError(t, err)
			assert.Equal(t, strings.TrimSpace(gitOutputIn(t, dir, "rev-parse", "production")), got)
		})

		t.Run("末尾だけが同じ名前のブランチは、無いとして空を返す", func(t *testing.T) {
			dir := newRepo(t)
			t.Chdir(dir)
			gitIn(t, dir, "branch", "old/release/v1.3.0")
			gitIn(t, dir, "branch", "refs/heads/release/v1.3.0")

			got, err := remoteBranchCommit(hostRunner(), "release/v1.3.0")

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		// 読めないことを「無い」と扱うと、在るブランチを push で進めてしまう。
		t.Run("origin を読めなければ、無いとは扱わずに失敗する", func(t *testing.T) {
			dir := newRepo(t)
			t.Chdir(dir)
			gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing"))

			_, err := remoteBranchCommit(hostRunner(), "production")

			require.Error(t, err)
		})
	})
}

func Test_ensureBranch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元に無ければ、分岐元の先端から切る", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()

			require.NoError(t, ensureBranch(f.runner(), "tip", "release/v1.3.0"))
			assert.Equal(t, []string{localBranchCall, branchCreateCall}, f.calls)
		})

		t.Run("手元に在るのが下の階層のブランチだけなら、無いとして切る", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[localBranchCall] = "tip\trefs/heads/release/v1.3.0/topic\n"

			require.NoError(t, ensureBranch(f.runner(), "tip", "release/v1.3.0"))
			assert.Equal(t, []string{localBranchCall, branchCreateCall}, f.calls)
		})

		t.Run("手元のブランチが分岐元の先端を指していれば、切らずに切り替える", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[localBranchCall] = "tip\trefs/heads/release/v1.3.0\n"

			require.NoError(t, ensureBranch(f.runner(), "tip", "release/v1.3.0"))
			assert.Equal(t, []string{localBranchCall, branchSwitchCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元のブランチが別のコミットを指していれば、切り替えず、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[localBranchCall] = "other\trefs/heads/release/v1.3.0\n"

			err := ensureBranch(f.runner(), "tip", "release/v1.3.0")

			require.ErrorIs(t, err, errBranchElsewhere)
			require.ErrorContains(t, err, "release/v1.3.0")
			assert.Equal(t, []string{localBranchCall}, f.calls)
		})

		t.Run("手元のブランチを読めなければ、切らずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = localBranchCall

			require.ErrorIs(t, ensureBranch(f.runner(), "tip", "release/v1.3.0"), errFakeCommand)
			assert.Equal(t, []string{localBranchCall}, f.calls)
		})
	})
}

func Test_publishBranch(t *testing.T) {
	t.Parallel()

	publish := func(f *fakeRunner) error { return publishBranch(f.runner(), "production", "release/v1.3.0") }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("origin にも手元にも無ければ、切って push する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()

			require.NoError(t, publish(f))
			assert.Equal(t, []string{
				fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchCreateCall, remoteBranchCall, branchPushCall,
			}, f.calls)
		})

		t.Run("手元にだけ先端と同じブランチが在れば、push から続ける", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[localBranchCall] = "tip\trefs/heads/release/v1.3.0\n"

			require.NoError(t, publish(f))
			assert.Equal(t, []string{
				fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchSwitchCall, remoteBranchCall, branchPushCall,
			}, f.calls)
		})

		t.Run("切り替えている間に origin に同じコミットの同名ブランチができれば、push せずに成功する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			r := f.runner()
			r.run = func(s step) error {
				if s.String() == branchCreateCall {
					f.outputs[remoteBranchCall] = "tip\trefs/heads/release/v1.3.0\n"
				}

				return f.run(s)
			}

			require.NoError(t, publishBranch(r, "production", "release/v1.3.0"))
			assert.Equal(t, []string{
				fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchCreateCall, remoteBranchCall,
			}, f.calls)
		})

		t.Run("origin に先端と同じブランチが在れば、作業ツリーも手元のブランチも見ずに成功する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[remoteBranchCall] = "tip\trefs/heads/release/v1.3.0\n"

			require.NoError(t, publish(f))
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("origin に先端と違うブランチが在れば、名前を出し、何も変えずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[remoteBranchCall] = "other\trefs/heads/release/v1.3.0\n"

			err := publish(f)

			require.ErrorIs(t, err, errBranchExists)
			require.ErrorContains(t, err, "release/v1.3.0")
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall}, f.calls)
		})

		t.Run("分岐元を取得できなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = fetchCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall}, f.calls)
		})

		t.Run("分岐元の先端を読めなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = tipCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall}, f.calls)
		})

		t.Run("分岐元の先端が空で返れば、名前を出して、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := taggableRunner()

			err := publish(f)

			require.ErrorIs(t, err, errNoBaseTip)
			require.ErrorContains(t, err, "production")
			assert.Equal(t, []string{fetchCall, tipCall}, f.calls)
		})

		t.Run("origin のブランチを確かめられなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = remoteBranchCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall}, f.calls)
		})

		t.Run("作業ツリーの状態を取得できなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = statusCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall, statusCall}, f.calls)
		})

		t.Run("手元のブランチを読めなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = localBranchCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall}, f.calls)
		})

		t.Run("ブランチを切れなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = branchCreateCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchCreateCall}, f.calls)
		})

		t.Run("手元のブランチへ切り替えられなければ、そこで止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[localBranchCall] = "tip\trefs/heads/release/v1.3.0\n"
			f.failOn = branchSwitchCall

			require.ErrorIs(t, publish(f), errFakeCommand)
			assert.Equal(t, []string{fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchSwitchCall}, f.calls)
		})

		t.Run("切り替えている間に origin に別のコミットの同名ブランチができれば、push しない", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			r := f.runner()
			r.run = func(s step) error {
				if s.String() == branchCreateCall {
					f.outputs[remoteBranchCall] = "other\trefs/heads/release/v1.3.0\n"
				}

				return f.run(s)
			}

			require.ErrorIs(t, publishBranch(r, "production", "release/v1.3.0"), errBranchExists)
			assert.Equal(t, []string{
				fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchCreateCall, remoteBranchCall,
			}, f.calls)
		})

		t.Run("push の直前に origin を読めなければ、push しない", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			r := f.runner()
			r.run = func(s step) error {
				if s.String() == branchCreateCall {
					f.failOn = remoteBranchCall
				}

				return f.run(s)
			}

			require.ErrorIs(t, publishBranch(r, "production", "release/v1.3.0"), errFakeCommand)
			assert.Equal(t, []string{
				fetchCall, tipCall, remoteBranchCall, statusCall, localBranchCall, branchCreateCall, remoteBranchCall,
			}, f.calls)
		})

		t.Run("push できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = branchPushCall

			require.ErrorIs(t, publish(f), errFakeCommand)
		})
	})
}

func Test_resolveNext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// 手元のタグを起点にすると、他所で打たれた最新タグを見落とし、push に失敗したタグを公開済みとみなす。
		t.Run("origin のタグだけを起点に次バージョンを決める", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{
				tagListCall: "aaa\trefs/tags/v1.2.3\nbbb\trefs/tags/v1.10.0\n",
				"git tag":   "v1.2.3\nv1.10.0\nv1.11.0\n",
			}}

			current, next, err := resolveNext(f.runner(), "minor")
			require.NoError(t, err)
			assert.Equal(t, "v1.10.0", current.String())
			assert.Equal(t, "v1.11.0", next.String())
			assert.Equal(t, []string{tagListCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("タグ一覧を取得できなければエラーにする", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: tagListCall}

			_, _, err := resolveNext(f.runner(), "patch")
			require.ErrorIs(t, err, errFakeCommand)
		})

		t.Run("起点となるタグが無ければ初期タグを促す", func(t *testing.T) {
			t.Parallel()

			_, _, err := resolveNext((&fakeRunner{}).runner(), "patch")
			require.ErrorIs(t, err, errNoTag)
		})

		t.Run("未知の粒度は次バージョンを決めずに返す", func(t *testing.T) {
			t.Parallel()

			_, _, err := resolveNext(taggableRunner().runner(), "hotfix")
			require.ErrorIs(t, err, errUnknownBump)
		})
	})
}

func Test_ensureCleanWorktree(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が無ければ、何も見せずに通す", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			require.NoError(t, ensureCleanWorktree(f.runner()))
			assert.Equal(t, []string{statusCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が在れば、何が変わっているかを見せて失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{statusCall: " M main.go\n"}}

			require.ErrorIs(t, ensureCleanWorktree(f.runner()), errDirtyWorktree)
			assert.Equal(t, []string{statusCall, "git status --short --untracked-files=normal"}, f.calls)
		})

		t.Run("状態を取得できなければ失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: statusCall}

			require.ErrorIs(t, ensureCleanWorktree(f.runner()), errFakeCommand)
		})
	})
}

func Test_syncProduction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元にだけ在るコミットが無ければ、取得してから切り替える", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}

			require.NoError(t, syncProduction(f.runner()))
			assert.Equal(t, append([]string{fetchCall, aheadCall}, commands(syncProductionSteps())...), f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元の production にだけ在るコミットが在れば、切り替えずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{outputs: map[string]string{aheadCall: "local-commit commit\trefs/heads/production\n"}}

			require.ErrorIs(t, syncProduction(f.runner()), errUnpublishedCommits)
			assert.Equal(t, []string{fetchCall, aheadCall}, f.calls)
		})

		t.Run("origin の production を取得できなければ、切り替えずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: fetchCall}

			require.ErrorIs(t, syncProduction(f.runner()), errFakeCommand)
			assert.Equal(t, []string{fetchCall}, f.calls)
		})

		t.Run("手元にだけ在るコミットの有無を読めなければ、切り替えずに失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: aheadCall}

			require.ErrorIs(t, syncProduction(f.runner()), errFakeCommand)
			assert.Equal(t, []string{fetchCall, aheadCall}, f.calls)
		})
	})
}

func Test_ensureTag(t *testing.T) {
	t.Parallel()

	note := notePath("v1.2.4")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元に次の版のタグが無ければ打つ", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			require.NoError(t, ensureTag(f.runner(), "v1.2.4", note))
			assert.Equal(t, []string{localTagCall, annotateTagCall}, f.calls)
		})

		t.Run("手元の注釈付きタグが先端を指していれば、打ち直さない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "tag-object head\n", headCall: "head\n"}}

			require.NoError(t, ensureTag(f.runner(), "v1.2.4", note))
			assert.Equal(t, []string{localTagCall, headCall}, f.calls)
		})

		t.Run("手元の注釈の無いタグが先端を指していても、打ち直さない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "head \n", headCall: "head\n"}}

			require.NoError(t, ensureTag(f.runner(), "v1.2.4", note))
			assert.Equal(t, []string{localTagCall, headCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元のタグが先端と違うコミットを指していれば、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "tag-object old\n", headCall: "head\n"}}

			err := ensureTag(f.runner(), "v1.2.4", note)
			require.ErrorIs(t, err, errTagElsewhere)
			require.ErrorContains(t, err, "v1.2.4")
		})

		t.Run("手元のタグを読めなければ、打たずに失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: localTagCall}

			require.ErrorIs(t, ensureTag(f.runner(), "v1.2.4", note), errFakeCommand)
			assert.NotContains(t, f.calls, annotateTagCall)
		})

		t.Run("先端を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localTagCall: "tag-object head\n"}, failOn: headCall}

			require.ErrorIs(t, ensureTag(f.runner(), "v1.2.4", note), errFakeCommand)
		})

		t.Run("タグを打てなければ失敗する", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: annotateTagCall}

			require.ErrorIs(t, ensureTag(f.runner(), "v1.2.4", note), errFakeCommand)
		})
	})
}

func Test_publishTag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push できれば、origin を確かめずに成功する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}

			require.NoError(t, publishTag(f.runner(), "v1.2.4"))
			assert.Equal(t, []string{tagPushCall}, f.calls)
		})

		t.Run("push が失敗を返しても、同じタグが origin に在れば成功する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: tagPushCall, outputs: map[string]string{
				localObjectCall: "tag-object\n", remoteObjectCall: "tag-object\trefs/tags/v1.2.4\n",
			}}

			require.NoError(t, publishTag(f.runner(), "v1.2.4"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push に失敗し、origin に同じタグが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: tagPushCall, outputs: map[string]string{localObjectCall: "tag-object\n"}}

			err := publishTag(f.runner(), "v1.2.4")
			require.ErrorIs(t, err, errFakeCommand)
			assert.NotContains(t, err.Error(), "公開")
		})

		t.Run("公開されたかを確かめられなければ、確かめるコマンドを案内して失敗する", func(t *testing.T) {
			t.Parallel()

			r := (&fakeRunner{}).runner()
			errPush := xerrors.New("push failed")
			r.run = func(step) error { return errPush }
			r.output = func(string, ...string) (string, error) { return "", errFakeCommand }

			err := publishTag(r, "v1.2.4")
			require.ErrorIs(t, err, errPush)
			assert.Contains(t, err.Error(), remoteObjectCall+" を成功するまで")
			assert.Contains(t, err.Error(), "名前が refs/tags/v1.2.4 の行の ID を "+localObjectCall+" と比べて")
		})

		t.Run("origin に中身の違う同じ名前のタグが在れば、走らせ直す前に確かめるよう案内して失敗する", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: tagPushCall, outputs: map[string]string{
				localObjectCall: "tag-object\n", remoteObjectCall: "other-object\trefs/tags/v1.2.4\n",
			}}

			err := publishTag(f.runner(), "v1.2.4")
			require.ErrorIs(t, err, errTagTaken)
			assert.Contains(t, err.Error(), "v1.2.4")
		})
	})
}

func Test_tagObjects(t *testing.T) {
	t.Parallel()

	answer := func(remote string) *fakeRunner {
		return &fakeRunner{outputs: map[string]string{localObjectCall: "tag-object\n", remoteObjectCall: remote}}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元と origin のオブジェクト ID を返す", func(t *testing.T) {
			t.Parallel()

			local, remote, err := tagObjects(answer("other-object\trefs/tags/v1.2.4\n").runner(), "v1.2.4")

			require.NoError(t, err)
			assert.Equal(t, "tag-object", local)
			assert.Equal(t, "other-object", remote)
		})

		t.Run("末尾だけが同じ名前のタグは、origin のタグとして返さない", func(t *testing.T) {
			t.Parallel()

			_, remote, err := tagObjects(answer("tag-object\trefs/tags/x/refs/tags/v1.2.4\n").runner(), "v1.2.4")

			require.NoError(t, err)
			assert.Empty(t, remote)
		})

		t.Run("origin にタグが無ければ、手元の ID だけを返す", func(t *testing.T) {
			t.Parallel()

			local, remote, err := tagObjects(answer("").runner(), "v1.2.4")

			require.NoError(t, err)
			assert.Equal(t, "tag-object", local)
			assert.Empty(t, remote)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元のタグを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := tagObjects((&fakeRunner{failOn: localObjectCall}).runner(), "v1.2.4")

			require.ErrorIs(t, err, errFakeCommand)
		})

		t.Run("origin を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := tagObjects((&fakeRunner{failOn: remoteObjectCall}).runner(), "v1.2.4")

			require.ErrorIs(t, err, errFakeCommand)
		})
	})
}

func Test_inspectTarget(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("設定も remote も相手を変えなければ通す", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{}

			require.NoError(t, inspectTarget(f.runner()))
			assert.Equal(t, []string{settingsCall, remotesCall}, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("GIT_CONFIG が在れば、git を 1 度も呼ばずに止める", func(t *testing.T) {
			t.Setenv("GIT_CONFIG", os.DevNull)

			f := &fakeRunner{}

			require.ErrorIs(t, inspectTarget(f.runner()), ghtarget.ErrConfigOverridden)
			assert.Empty(t, f.calls)
		})

		t.Run("接続を別のコマンドに任せる設定が在れば、remote を見る前に止める", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{outputs: map[string]string{settingsCall: "remote.origin.vcs\nwork\x00"}}

			require.ErrorIs(t, inspectTarget(f.runner()), ghtarget.ErrDelegated)
			assert.Equal(t, []string{settingsCall}, f.calls)
		})
	})
}

//nolint:paralleltest // t.Chdir でプロセスの作業ディレクトリを変えるため並列化不可
func Test_runTag(t *testing.T) {
	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("production へ合わせ、ノートを確かめてからタグ・push・Release の順に進む", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()

			require.NoError(t, runTag(f.runner(), []string{"-bump", "patch"}))
			assert.Equal(t, []string{
				settingsCall,
				remotesCall,
				statusCall,
				tagListCall,
				fetchCall,
				aheadCall,
				switchCall,
				resetCall,
				localTagCall,
				annotateTagCall,
				tagPushCall,
				releaseCreateCall,
			}, f.calls)
		})

		t.Run("手元の production が古くても、切り替えのフックは新しい go.mod を見る", func(t *testing.T) {
			dir, _ := staleClone(t)
			t.Chdir(dir)
			published := withoutPublishing(t, "")

			require.NoError(t, runTag(published, []string{"-bump", "patch"}))

			seen, err := os.ReadFile(".git/seen")
			require.NoError(t, err)
			assert.Equal(t, "new\n", string(seen))
		})

		t.Run("手元に、origin と違うタグや名前の似たタグが在っても、この版のタグだけを公開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "config", "push.followTags", "true")
			gitIn(t, dir, "tag", "-f", "-a", "v1.2.3", "-m", "different")
			gitIn(t, dir, "tag", "-a", "unpublished", "-m", "unpublished")
			gitIn(t, dir, "tag", "-a", "v1.2.40", "-m", "similar")

			published := gitOutputIn(t, origin, "rev-parse", "v1.2.3")

			require.NoError(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}))
			assert.Equal(t, "v1.2.3\nv1.2.4\n", gitOutputIn(t, origin, "tag"))
			assert.Equal(t, published, gitOutputIn(t, origin, "rev-parse", "v1.2.3"))
		})

		t.Run("origin の取得先や転送先の設定が違い、紛らわしい名前のタグが在っても、production の最新に、この版の名前で公開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
			gitIn(t, dir, "config", "remote.origin.push", "refs/tags/*:refs/tags/moved-*")
			gitIn(t, dir, "tag", "origin/production", "production")

			require.NoError(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}))
			assert.Equal(t, "v1.2.3\nv1.2.4\n", gitOutputIn(t, origin, "tag"))
			assert.Equal(t, gitOutputIn(t, origin, "rev-parse", "production"), gitOutputIn(t, origin, "rev-parse", "v1.2.4^{commit}"))
		})

		t.Run("push が届いた後で失敗を返しても、この版の Release まで進む", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			r := withoutPublishing(t, "")
			host := r.run
			ran := make([]string, 0)
			r.run = func(s step) error {
				ran = append(ran, s.String())
				if err := host(s); err != nil {
					return err
				}

				if s.String() == tagPushCall {
					return errFakeCommand
				}

				return nil
			}

			require.NoError(t, runTag(r, []string{"-bump", "patch"}))
			assert.Equal(t, releaseCreateCall, ran[len(ran)-1])
			assert.Equal(t, "v1.2.3\nv1.2.4\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("push に失敗した後で走らせ直すと、同じ版の push から再開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			require.ErrorIs(t, runTag(withoutPublishing(t, tagPushCall), []string{"-bump", "patch"}), errFakeCommand)
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))

			tagged := gitOutputIn(t, dir, "rev-parse", "v1.2.4")

			require.NoError(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}))
			assert.Equal(t, "v1.2.3\nv1.2.4\n", gitOutputIn(t, origin, "tag"))
			assert.Equal(t, tagged, gitOutputIn(t, origin, "rev-parse", "v1.2.4"))
		})
	})

	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("異常系", func(t *testing.T) {
		t.Run("環境変数 GH_REPO が在れば、git の設定を読んだだけで止まる", func(t *testing.T) {
			t.Setenv("GH_REPO", "example-org/other")

			f := taggableRunner()

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), ghtarget.ErrOverridden)
			assert.Equal(t, []string{settingsCall}, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("remote の一覧を読めなければ、その失敗を返して先へ進まない", func(t *testing.T) {
			f := taggableRunner()
			f.failOn = remotesCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.Equal(t, []string{settingsCall, remotesCall}, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("相手を確かめ終えるまで、ほかのコマンドを 1 つも実行しない", func(t *testing.T) {
			f := splitRunner(taggableRunner())

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), ghtarget.ErrOriginSplit)
			assert.Equal(t, []string{settingsCall, remotesCall, settingsCall, readURLCall, pushURLCall}, f.calls)
		})

		t.Run("origin のほかに remote が在れば、何も変えずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "remote", "add", "upstream", newRepo(t))

			before := gitOutputIn(t, dir, "for-each-ref")
			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runTag(r, []string{"-bump", "patch"}), ghtarget.ErrOtherRemotes)
			assert.Empty(t, *ran)
			assert.Equal(t, before, gitOutputIn(t, dir, "for-each-ref"))
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("push 先が origin の読み取り先と違うリポジトリなら、どちらにもタグを公開せずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			fork := newRepo(t)
			t.Chdir(dir)
			gitIn(t, dir, "remote", "set-url", "--push", "origin", fork)

			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runTag(r, []string{"-bump", "patch"}), ghtarget.ErrOriginSplit)
			assert.Empty(t, *ran)
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
			assert.Empty(t, gitOutputIn(t, fork, "tag"))
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("解釈できないフラグでは手順を 1 つも実行しない", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()

			err := runTag(f.runner(), []string{"-no-such-flag"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to parse flags")
			assert.Empty(t, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("未知の粒度では production へ切り替える前に中止する", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "bogus"}), errUnknownBump)
			assert.NotContains(t, f.calls, switchCall)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("production へ合わせられなければノートを見ずにタグを打たない", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()
			f.failOn = resetCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.NotContains(t, f.calls, annotateTagCall)
		})

		// ノートはタグと Release の本文になるので、無いまま進むと本文の無いリリースが残る。
		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("production にノートが無ければ production へ合わせた後で中止する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			f := taggableRunner()

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errNoReleaseNote)
			assert.Contains(t, f.calls, switchCall)
			assert.NotContains(t, f.calls, annotateTagCall)
			assert.NotContains(t, f.calls, tagPushCall)
			assert.NotContains(t, f.calls, releaseCreateCall)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("タグを作れなければ push も Release 作成も行わない", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()
			f.failOn = annotateTagCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.NotContains(t, f.calls, tagPushCall)
			assert.NotContains(t, f.calls, releaseCreateCall)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("タグを push できなければ Release を作らない", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()
			f.failOn = tagPushCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.NotContains(t, f.calls, releaseCreateCall)
		})

		t.Run("未コミットの変更が在れば、origin も見ずに中止する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			f := taggableRunner()
			f.outputs[statusCall] = " M main.go\n"

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errDirtyWorktree)
			assert.Equal(t, []string{settingsCall, remotesCall, statusCall, "git status --short --untracked-files=normal"}, f.calls)
		})

		t.Run("未追跡のファイルを見せない設定でも、未追跡のファイルが在れば中止する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "config", "status.showUntrackedFiles", "no")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked"), nil, 0o600))

			require.ErrorIs(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}), errDirtyWorktree)
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("別の worktree が production を使っていれば、枝を動かさずに止める", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "-c", "core.hooksPath="+os.DevNull, "worktree", "add", "-q", filepath.Join(t.TempDir(), "held"), "production")

			before := gitOutputIn(t, dir, "rev-parse", "production", "HEAD")

			require.Error(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}))
			assert.Equal(t, before, gitOutputIn(t, dir, "rev-parse", "production", "HEAD"))
			assert.Equal(t, "work\n", gitOutputIn(t, dir, "branch", "--show-current"))
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("切り替えのフックが失敗すれば、タグを打たずに止める", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
			require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o600))

			err := runTag(withoutPublishing(t, ""), []string{"-bump", "patch"})
			require.ErrorContains(t, err, switchCall)
			assert.Equal(t, gitOutputIn(t, origin, "rev-parse", "production"), gitOutputIn(t, dir, "rev-parse", "HEAD"))
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, dir, "tag"))
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("手元の production にだけ在るコミットを、捨てずに止める", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "switch", "-q", "production")
			gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "local only")
			gitIn(t, dir, "switch", "-q", "work")

			before := gitOutputIn(t, dir, "rev-parse", "production", "HEAD")

			require.ErrorIs(t, runTag(withoutPublishing(t, ""), []string{"-bump", "patch"}), errUnpublishedCommits)
			assert.Equal(t, before, gitOutputIn(t, dir, "rev-parse", "production", "HEAD"))
			assert.Equal(t, "v1.2.3\n", gitOutputIn(t, origin, "tag"))
		})

		t.Run("手元の次の版のタグが別のコミットを指していれば、何も push しない", func(t *testing.T) {
			t.Chdir(noteDir(t))
			logged := captureLog(t)
			f := taggableRunner()
			f.outputs[localTagCall] = "tag-object old\n"
			f.outputs[headCall] = "head\n"

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errTagElsewhere)
			assert.Contains(t, logged(), "\ngit tag -d v1.2.4\n")
			assert.NotContains(t, f.calls, annotateTagCall)
			assert.NotContains(t, f.calls, tagPushCall)
			assert.NotContains(t, f.calls, releaseCreateCall)
		})

		t.Run("Release だけを作れなければ、残りのコマンドを 1 行で案内して失敗する", func(t *testing.T) {
			t.Chdir(noteDir(t))
			logged := captureLog(t)
			f := taggableRunner()
			f.failOn = releaseCreateCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.Contains(t, logged(),
				"この版のタグは公開済みです。走らせ直さず、次のコマンドを実行してください\n"+releaseCreateCall+"\n")
		})

		t.Run("push に失敗したときは、公開済みとは案内しない", func(t *testing.T) {
			t.Chdir(noteDir(t))
			logged := captureLog(t)
			f := taggableRunner()
			f.failOn = tagPushCall

			require.ErrorIs(t, runTag(f.runner(), []string{"-bump", "patch"}), errFakeCommand)
			assert.NotContains(t, logged(), "公開済み")
		})
	})
}

func Test_runBranch(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("衝突も汚れも無ければブランチを切って push しデフォルトブランチを移す", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()

			require.NoError(t, runBranch(f.runner(), []string{"-bump", "minor"}))
			assert.Equal(t, []string{
				settingsCall,
				remotesCall,
				tagListCall,
				fetchCall,
				tipCall,
				remoteBranchCall,
				statusCall,
				localBranchCall,
				branchCreateCall,
				remoteBranchCall,
				branchPushCall,
				defaultBranchCall,
			}, f.calls)
		})

		t.Run("push に失敗した後で走らせ直すと、同じブランチの push から再開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			pushTip := branchPushStep(strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "production")), "release/v1.3.0").String()
			require.ErrorIs(t, runBranch(withoutPublishing(t, pushTip), []string{"-bump", "minor"}), errFakeCommand)
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))

			r, ran := recorded(withoutPublishing(t, ""))

			require.NoError(t, runBranch(r, []string{"-bump", "minor"}))
			assert.Equal(t, []string{fetchCall, branchSwitchCall, pushTip, defaultBranchCall}, *ran)
			assert.Equal(t, gitOutputIn(t, origin, "rev-parse", "production"), gitOutputIn(t, origin, "rev-parse", "release/v1.3.0"))
		})

		t.Run("デフォルトブランチの切り替えに失敗した後で走らせ直すと、切り替えだけを行う", func(t *testing.T) {
			dir, _ := staleClone(t)
			t.Chdir(dir)

			require.ErrorIs(t, runBranch(withoutPublishing(t, defaultBranchCall), []string{"-bump", "minor"}), errFakeCommand)

			r, ran := recorded(withoutPublishing(t, ""))

			require.NoError(t, runBranch(r, []string{"-bump", "minor"}))
			assert.Equal(t, []string{fetchCall, defaultBranchCall}, *ran)
		})

		t.Run("origin の取得先や転送先の設定が違い、紛らわしい名前のタグが在っても、分岐元の最新から同じ名前で公開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
			gitIn(t, dir, "config", "remote.origin.push", "refs/heads/*:refs/heads/moved-*")
			gitIn(t, dir, "tag", "origin/production", "production")

			require.NoError(t, runBranch(withoutPublishing(t, ""), []string{"-bump", "minor"}))
			assert.Equal(t, gitOutputIn(t, origin, "rev-parse", "production"), gitOutputIn(t, origin, "rev-parse", "refs/heads/release/v1.3.0"))
		})

		t.Run("接頭辞と分岐元はフラグで差し替えられ、すべての手順がその分岐元とブランチを指す", func(t *testing.T) {
			t.Parallel()

			f := taggableRunner()
			f.outputs["git rev-parse refs/remotes/origin/staging"] = "staging-tip\n"

			require.NoError(t, runBranch(f.runner(), []string{"-bump", "patch", "-prefix", "hotfix", "-base", "staging"}))
			assert.Equal(t, []string{
				settingsCall,
				remotesCall,
				tagListCall,
				"git fetch --no-tags --refmap= origin +refs/heads/staging:refs/remotes/origin/staging",
				"git rev-parse refs/remotes/origin/staging",
				"git ls-remote --heads origin refs/heads/hotfix/v1.2.4",
				statusCall,
				"git for-each-ref --format=%(objectname)%09%(refname) refs/heads/hotfix/v1.2.4",
				"git switch -c hotfix/v1.2.4 staging-tip^{commit}",
				"git ls-remote --heads origin refs/heads/hotfix/v1.2.4",
				"git push --no-follow-tags origin staging-tip^{commit}:refs/heads/hotfix/v1.2.4",
				"gh repo edit --default-branch hotfix/v1.2.4",
			}, f.calls)
		})

		t.Run("push が届いた後で失敗を返しても、走らせ直すと、替えた分岐元のままデフォルトブランチの切り替えだけを行う", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, origin, "branch", "staging", "v1.2.3")
			gitIn(t, dir, "fetch", "-q", "origin")
			gitIn(t, origin, "switch", "-q", "staging")
			gitIn(t, origin, "commit", "-q", "--allow-empty", "-m", "newer staging")

			args := []string{"-bump", "patch", "-prefix", "hotfix", "-base", "staging"}
			tip := strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "staging"))
			r := withoutPublishing(t, "")
			host := r.run
			r.run = func(s step) error {
				if err := host(s); err != nil {
					return err
				}

				if s.String() == branchPushStep(tip, "hotfix/v1.2.4").String() {
					return errFakeCommand
				}

				return nil
			}

			require.ErrorIs(t, runBranch(r, args), errFakeCommand)
			assert.Equal(t, tip, strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "hotfix/v1.2.4")))

			again, ran := recorded(withoutPublishing(t, ""))

			require.NoError(t, runBranch(again, args))
			assert.Equal(t, []string{fetchTipStep("staging").String(), "gh repo edit --default-branch hotfix/v1.2.4"}, *ran)
		})

		t.Run("手元に、分岐元のコミットの ID と同じ綴りの名前のブランチが在っても、分岐元のコミットを公開する", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			tip := strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "production"))
			gitIn(t, dir, "update-ref", "refs/heads/"+tip, "HEAD")

			require.NoError(t, runBranch(withoutPublishing(t, ""), []string{"-bump", "minor"}))
			assert.Equal(t, tip, strings.TrimSpace(gitOutputIn(t, dir, "rev-parse", "HEAD")))
			assert.Equal(t, tip, strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "refs/heads/release/v1.3.0")))
		})

		t.Run("取得の設定が手元の同名ブランチを宛先にしていても、書き換えずに見比べて止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "branch", "release/v1.3.0")
			gitIn(t, dir, "config", "remote.origin.fetch", "+refs/heads/production:refs/heads/release/v1.3.0")

			before := gitOutputIn(t, dir, "rev-parse", "release/v1.3.0")

			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runBranch(r, []string{"-bump", "minor"}), errBranchElsewhere)
			assert.Equal(t, []string{fetchCall}, *ran)
			assert.Equal(t, before, gitOutputIn(t, dir, "rev-parse", "release/v1.3.0"))
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("環境変数 GH_REPO が在れば、git の設定を読んだだけで止まる", func(t *testing.T) {
			t.Setenv("GH_REPO", "example-org/other")

			f := branchableRunner()

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), ghtarget.ErrOverridden)
			assert.Equal(t, []string{settingsCall}, f.calls)
		})

		t.Run("remote の一覧を読めなければ、その失敗を返して先へ進まない", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = remotesCall

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), errFakeCommand)
			assert.Equal(t, []string{settingsCall, remotesCall}, f.calls)
		})

		t.Run("相手を確かめ終えるまで、ほかのコマンドを 1 つも実行しない", func(t *testing.T) {
			t.Parallel()

			f := splitRunner(branchableRunner())

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), ghtarget.ErrOriginSplit)
			assert.Equal(t, []string{settingsCall, remotesCall, settingsCall, readURLCall, pushURLCall}, f.calls)
		})

		t.Run("origin のほかに remote が在れば、何も変えずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "remote", "add", "upstream", newRepo(t))

			before := gitOutputIn(t, dir, "for-each-ref")
			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runBranch(r, []string{"-bump", "minor"}), ghtarget.ErrOtherRemotes)
			assert.Empty(t, *ran)
			assert.Equal(t, before, gitOutputIn(t, dir, "for-each-ref"))
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
		})

		t.Run("push 先が origin の読み取り先と違うリポジトリなら、どちらにもブランチを公開せずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			fork := newRepo(t)
			t.Chdir(dir)
			gitIn(t, dir, "remote", "set-url", "--push", "origin", fork)

			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runBranch(r, []string{"-bump", "minor"}), ghtarget.ErrOriginSplit)
			assert.Empty(t, *ran)
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
			assert.Empty(t, gitOutputIn(t, fork, "branch", "--list", "release/*"))
		})

		t.Run("解釈できないフラグでは手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()

			f := taggableRunner()

			err := runBranch(f.runner(), []string{"-no-such-flag"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to parse flags")
			assert.Empty(t, f.calls)
		})

		// タグ不在は tag 側と原因が同じでも復旧手順が違うため、案内を差し替える。
		t.Run("起点となるタグが無ければ初期タグ作成の案内へ差し替える", func(t *testing.T) {
			t.Parallel()

			err := runBranch((&fakeRunner{}).runner(), []string{"-bump", "patch"})
			require.ErrorIs(t, err, errNoTagForBranch)
			require.NotErrorIs(t, err, errNoTag)
		})

		// 取得に失敗したときは、原因の特定に元のエラーが要る。
		t.Run("タグの取得に失敗した場合は案内へ差し替えない", func(t *testing.T) {
			t.Parallel()

			f := &fakeRunner{failOn: tagListCall}

			err := runBranch(f.runner(), []string{"-bump", "patch"})
			require.ErrorIs(t, err, errFakeCommand)
			require.NotErrorIs(t, err, errNoTagForBranch)
		})

		t.Run("origin のブランチが分岐元より古ければ、進めず、デフォルトブランチも移さない", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			logged := captureLog(t)
			gitIn(t, origin, "branch", "release/v1.3.0", "v1.2.3")

			before := gitOutputIn(t, origin, "rev-parse", "release/v1.3.0")
			r, ran := recorded(withoutPublishing(t, ""))

			require.ErrorIs(t, runBranch(r, []string{"-bump", "minor"}), errBranchExists)
			assert.Contains(t, logged(), "\n"+defaultBranchCall+"\n")
			assert.Equal(t, []string{fetchCall}, *ran)
			assert.Equal(t, before, gitOutputIn(t, origin, "rev-parse", "release/v1.3.0"))
			assert.Equal(t, "work\n", gitOutputIn(t, dir, "branch", "--show-current"))
		})

		t.Run("push に失敗した後で分岐元が進んでいれば、手元のブランチを残したまま止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)

			pushTip := branchPushStep(strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "production")), "release/v1.3.0").String()
			require.ErrorIs(t, runBranch(withoutPublishing(t, pushTip), []string{"-bump", "minor"}), errFakeCommand)

			logged := captureLog(t)
			before := gitOutputIn(t, dir, "rev-parse", "release/v1.3.0")
			gitIn(t, origin, "commit", "-q", "--allow-empty", "-m", "newer")

			require.ErrorIs(t, runBranch(withoutPublishing(t, ""), []string{"-bump", "minor"}), errBranchElsewhere)
			assert.Contains(t, logged(), "\ngit branch -m release/v1.3.0 release/v1.3.0-old\n")
			assert.Equal(t, before, gitOutputIn(t, dir, "rev-parse", "release/v1.3.0"))
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
		})

		t.Run("下の階層のブランチが在ってブランチを切れなければ、公開せずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "branch", "release/v1.3.0/topic")

			before := gitOutputIn(t, dir, "rev-parse", "release/v1.3.0/topic")
			r, ran := recorded(withoutPublishing(t, ""))
			tip := strings.TrimSpace(gitOutputIn(t, origin, "rev-parse", "production"))

			require.Error(t, runBranch(r, []string{"-bump", "minor"}))
			assert.Equal(t, []string{fetchCall, createBranchStep(tip, "release/v1.3.0").String()}, *ran)
			assert.Equal(t, before, gitOutputIn(t, dir, "rev-parse", "release/v1.3.0/topic"))
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
		})

		t.Run("別の worktree が手元の同名ブランチを使っていれば、公開せずに止まる", func(t *testing.T) {
			dir, origin := staleClone(t)
			t.Chdir(dir)
			gitIn(t, dir, "fetch", "-q", "origin")
			gitIn(t, dir, "-c", "core.hooksPath="+os.DevNull, "worktree", "add", "-q", "-b", "release/v1.3.0",
				filepath.Join(t.TempDir(), "held"), "origin/production")

			r, ran := recorded(withoutPublishing(t, ""))

			require.Error(t, runBranch(r, []string{"-bump", "minor"}))
			assert.Equal(t, []string{fetchCall, branchSwitchCall}, *ran)
			assert.Equal(t, "work\n", gitOutputIn(t, dir, "branch", "--show-current"))
			assert.Empty(t, gitOutputIn(t, origin, "branch", "--list", "release/*"))
		})

		t.Run("origin のブランチを確かめられなければ、何も変えずに止まる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = remoteBranchCall

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), errFakeCommand)
			assert.Equal(t, []string{settingsCall, remotesCall, tagListCall, fetchCall, tipCall, remoteBranchCall}, f.calls)
		})

		t.Run("デフォルトブランチだけを移せなければ、残りのコマンドを 1 行で案内して失敗する", func(t *testing.T) {
			dir, _ := staleClone(t)
			t.Chdir(dir)
			logged := captureLog(t)

			require.ErrorIs(t, runBranch(withoutPublishing(t, defaultBranchCall), []string{"-bump", "minor"}), errFakeCommand)
			assert.Contains(t, logged(), "\n"+defaultBranchCall+"\n")
		})

		// 未コミットの変更を抱えたままブランチを切ると、切り替え先へ変更が付いて回る。
		t.Run("作業ツリーが汚れていれば中止し何が汚れているかを見せる", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.outputs[statusCall] = " M main.go\n"

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), errDirtyWorktree)
			assert.Contains(t, f.calls, "git status --short --untracked-files=normal")
			assert.NotContains(t, f.calls, branchCreateCall)
			assert.NotContains(t, f.calls, branchPushCall)
			assert.NotContains(t, f.calls, defaultBranchCall)
		})

		t.Run("ブランチを push できなければデフォルトブランチを移さない", func(t *testing.T) {
			t.Parallel()

			f := branchableRunner()
			f.failOn = branchPushCall

			require.ErrorIs(t, runBranch(f.runner(), []string{"-bump", "minor"}), errFakeCommand)
			assert.NotContains(t, f.calls, defaultBranchCall)
		})
	})
}

func Test_parseFlags(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグを解釈して値を取り込む", func(t *testing.T) {
			t.Parallel()
			fs := flag.NewFlagSet("tag", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			bumpKind := fs.String("bump", "", "")

			require.NoError(t, parseFlags(fs, []string{"-bump", "minor"}))
			assert.Equal(t, "minor", *bumpKind)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ヘルプ要求は通常のエラーと区別して返す", func(t *testing.T) {
			t.Parallel()
			fs := flag.NewFlagSet("tag", flag.ContinueOnError)
			fs.SetOutput(io.Discard)

			err := parseFlags(fs, []string{"-h"})

			require.ErrorIs(t, err, errHelpRequested)
		})

		t.Run("未知のフラグはヘルプ要求と混同せずエラーにする", func(t *testing.T) {
			t.Parallel()
			fs := flag.NewFlagSet("tag", flag.ContinueOnError)
			fs.SetOutput(io.Discard)

			err := parseFlags(fs, []string{"-bogus"})

			require.Error(t, err)
			assert.NotErrorIs(t, err, errHelpRequested)
		})
	})
}

//nolint:paralleltest // t.Chdir を使うため並列化不可
func Test_execute(t *testing.T) {
	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("正常系", func(t *testing.T) {
		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("tag はタグ作成の手順へ振り分ける", func(t *testing.T) {
			writeNote(t)
			f := taggableRunner()

			require.NoError(t, execute(f.runner(), []string{"tag", "-bump", "patch"}))
			assert.Contains(t, f.calls, annotateTagCall)
			assert.Contains(t, f.calls, tagPushCall)
			assert.Contains(t, f.calls, releaseCreateCall)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("branch はブランチ作成の手順へ振り分ける", func(t *testing.T) {
			f := branchableRunner()

			require.NoError(t, execute(f.runner(), []string{"branch", "-bump", "minor"}))
			assert.Contains(t, f.calls, branchCreateCall)
			assert.Contains(t, f.calls, branchPushCall)
			assert.Contains(t, f.calls, defaultBranchCall)
		})

		// ヘルプを異常終了にすると、同じリポジトリの他ツールと終了コードが食い違う。
		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("tag のヘルプ要求は失敗にせず手順を 1 つも実行しない", func(t *testing.T) {
			f := taggableRunner()

			require.NoError(t, execute(f.runner(), []string{"tag", "-h"}))
			assert.Empty(t, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("branch のヘルプ要求は失敗にせず手順を 1 つも実行しない", func(t *testing.T) {
			f := taggableRunner()

			require.NoError(t, execute(f.runner(), []string{"branch", "-h"}))
			assert.Empty(t, f.calls)
		})
	})

	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("異常系", func(t *testing.T) {
		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("サブコマンドが無ければ使い方を示して手順を 1 つも実行しない", func(t *testing.T) {
			f := taggableRunner()

			require.ErrorIs(t, execute(f.runner(), nil), errUsage)
			assert.Empty(t, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("未知のサブコマンドでは手順を 1 つも実行しない", func(t *testing.T) {
			f := taggableRunner()

			require.ErrorIs(t, execute(f.runner(), []string{"bogus"}), errUnknownSubcommand)
			assert.Empty(t, f.calls)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("tag の失敗はヘルプ要求と区別してそのまま返す", func(t *testing.T) {
			require.ErrorIs(t, execute((&fakeRunner{}).runner(), []string{"tag", "-bump", "patch"}), errNoTag)
		})

		//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
		t.Run("branch の失敗はヘルプ要求と区別してそのまま返す", func(t *testing.T) {
			require.ErrorIs(t, execute((&fakeRunner{}).runner(), []string{"branch", "-bump", "patch"}), errNoTagForBranch)
		})
	})
}
