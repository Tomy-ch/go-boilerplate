package main

import (
	"bufio"
	"bytes"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// pinnedFingerprint は、テストで既定に使う pin の fingerprint。
const pinnedFingerprint = "d5fd89c46bb5"

// runGit は、dir で git を実行します。失敗は出力ごとテストの失敗にします。
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // 引数はテスト内で組み立てた固定値
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// repositoryWith は、与えたパスにファイルを持つ git リポジトリを作ってそのパスを返します。
// staged は index に載せるパスで、それ以外は未追跡のまま残します。
func repositoryWith(t *testing.T, files map[string]string, staged ...string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "repo")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	runGit(t, dir, "init", "--quiet")

	for name, body := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	for _, name := range staged {
		runGit(t, dir, "add", name)
	}

	return dir
}

// captureLog は標準ロガーの出力を捕まえます。
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buffer := &bytes.Buffer{}
	previous := log.Writer()
	flags := log.Flags()
	log.SetOutput(buffer)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
	})

	return buffer
}

// staticList は追跡パスを固定で返す列挙手段を作ります。
func staticList(tracked ...string) func(string) ([]string, error) {
	return func(string) ([]string, error) { return tracked, nil }
}

// staticRead は内容を固定で返す読み出し手段を作ります。未登録のパスは読み込み失敗になります。
// pin ファイルは既定で有効なものを返すので、pin 自体が主題のケースだけが上書きします。
func staticRead(bodies map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		body, ok := bodies[name]
		if !ok && name == defaultPin {
			return []byte("# comment\ngraphify_version = \"0.9.25\"\nspec_fingerprint = \"" +
				pinnedFingerprint + "\"\n"), nil
		}
		if !ok {
			return nil, os.ErrNotExist
		}

		return []byte(body), nil
	}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("配布成果物の検査で Git の追跡状態を参照しない", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeArtifactFixture(t, dir, map[string]string{"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}"})
		read := func(name string) ([]byte, error) {
			if name == defaultPin {
				return staticRead(nil)(name)
			}

			return os.ReadFile(name) //nolint:gosec // テスト内の一時ディレクトリだけを読み込みます。
		}

		err := run([]string{"-artifact", "-dir", dir}, func(string) ([]string, error) {
			return nil, xerrors.New("Git の index を参照しました")
		}, read)
		require.NoError(t, err)
	})
	t.Run("出力が Git に追跡されていなければ通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run(nil, staticList(), staticRead(nil)))
	})
	t.Run("以前の許可対象も Git に追跡されていれば拒否する", func(t *testing.T) {
		t.Parallel()
		err := run(nil, staticList("graphify-out/graph.json"), staticRead(nil))

		require.ErrorIs(t, err, errUnexpectedTracked)
		assert.Contains(t, err.Error(), "graphify-out/graph.json")
	})
	t.Run("Git の追跡状態が取得できなければ失敗する", func(t *testing.T) {
		t.Parallel()
		cause := xerrors.New("index is unavailable")

		err := run(nil, func(string) ([]string, error) { return nil, cause }, staticRead(nil))
		require.ErrorIs(t, err, cause)
	})
	t.Run("抽出仕様の指紋が一致しなければ失敗する", func(t *testing.T) {
		t.Parallel()
		const spec = "extraction-spec.md"

		err := run([]string{"-spec", spec}, staticList(), staticRead(map[string]string{spec: "hello"}))
		require.ErrorIs(t, err, errSpecPinMismatch)
	})
	t.Run("ヘルプ要求は失敗にしない", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, run([]string{"-h"}, nil, nil))
	})
	t.Run("未知のフラグは検査せずに失敗する", func(t *testing.T) {
		t.Parallel()
		require.ErrorContains(t, run([]string{"-bogus"}, nil, nil), "failed to parse flags")
	})
	t.Run("pinを読めなければ追跡状態を見ずに失敗する", func(t *testing.T) {
		t.Parallel()
		read := func(string) ([]byte, error) { return nil, os.ErrPermission }

		require.ErrorIs(t, run(nil, nil, read), os.ErrPermission)
	})
}

func writeArtifactFixture(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, body := range files {
		file := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	}
}

func Test_verifyArtifact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配布メタデータを含む公開用成果物を検査する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactFixture(t, dir, map[string]string{"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}"})

			require.NoError(t, verifyArtifact(dir, pinnedFingerprint, os.ReadFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配布ファイルを読めない場合は失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactFixture(t, dir, map[string]string{"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}"})

			require.ErrorIs(t, verifyArtifact(dir, pinnedFingerprint, staticRead(nil)), os.ErrNotExist)
		})

		t.Run("意味抽出キャッシュ内のマシン固有パスも拒否する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			name := semanticCache + "/p" + pinnedFingerprint + "/" + strings.Repeat("a", 64) + ".json"
			writeArtifactFixture(t, dir, map[string]string{
				"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}", name: `{"source_file":"/home/runner/repository"}`,
			})

			require.ErrorIs(t, verifyArtifact(dir, pinnedFingerprint, os.ReadFile), errMachineLocalPath)
		})
		t.Run("配布に要るファイルが欠けていれば中身を読まずに失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, verifyArtifact(t.TempDir(), "d5fd89c46bb5", nil), errMissingArtifactFile)
		})
	})
}

func Test_verifyArtifactJSON(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("APIパスをマシン固有のパスとして扱わない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, verifyArtifactJSON([]byte(`{"nodes":[{"label":"/v1/users"}]}`)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Windows のホームパスを JSON のエスケープ後も検出する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, verifyArtifactJSON([]byte(`{"source":"C:\\Users\\agent\\workspace"}`)), errMachineLocalPath)
		})

		t.Run("Unicode エスケープを使ったホームパスも検出する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, verifyArtifactJSON([]byte(`{"source":"\u002fhome\u002fagent"}`)), errMachineLocalPath)
		})

		t.Run("不正な JSON は配布前に拒否する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, verifyArtifactJSON([]byte(`{"broken":`)), errMalformedArtifact)
		})
		t.Run("macOS のホームパスを拒否する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, verifyArtifactJSON([]byte(`{"source":"/Users/x/workspace"}`)), errMachineLocalPath)
		})

		t.Run("root のホームパスを拒否する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, verifyArtifactJSON([]byte(`{"source":"/root/workspace"}`)), errMachineLocalPath)
		})
	})
}

func Test_listArtifact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("正しい名前空間の seed を含めて列挙する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			name := semanticCache + "/p" + pinnedFingerprint + "/" + strings.Repeat("a", 64) + ".json"
			writeArtifactFixture(t, dir, map[string]string{
				"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}", "manifest.json": "{}", name: "{}",
			})

			got, err := listArtifact(dir, pinnedFingerprint)

			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"graph.json", "metadata.json", "provenance.json", "manifest.json", name}, got)
		})

		t.Run("ハッシュ先頭2文字のシャード配下の seed を含めて列挙する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			name := semanticCache + "/p" + pinnedFingerprint + "/aa/" + strings.Repeat("a", 64) + ".json"
			writeArtifactFixture(t, dir, map[string]string{
				"graph.json": "{}", "metadata.json": "{}", "provenance.json": "{}", name: "{}",
			})

			got, err := listArtifact(dir, pinnedFingerprint)

			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"graph.json", "metadata.json", "provenance.json", name}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成元メタデータの無い成果物は拒否する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactFixture(t, dir, map[string]string{"graph.json": "{}", "metadata.json": "{}"})

			_, err := listArtifact(dir, pinnedFingerprint)

			require.ErrorIs(t, err, errMissingArtifactFile)
		})

		t.Run("名前が正しくてもシンボリックリンクは拒否する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			target := filepath.Join(t.TempDir(), "external.json")
			require.NoError(t, os.WriteFile(target, []byte("{}"), 0o600))
			require.NoError(t, os.Symlink(target, filepath.Join(dir, "graph.json")))

			_, err := listArtifact(dir, pinnedFingerprint)

			require.ErrorIs(t, err, errUnexpectedArtifact)
		})

		t.Run("存在しない配布ディレクトリを空の成果物として扱わない", func(t *testing.T) {
			t.Parallel()

			_, err := listArtifact(filepath.Join(t.TempDir(), "missing"), pinnedFingerprint)

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_allowedArtifactEntry(t *testing.T) {
	t.Parallel()

	cachePrefix := semanticCache + "/p" + pinnedFingerprint
	cacheFile := strings.Repeat("a", 64) + ".json"
	for name, tc := range map[string]struct {
		path string
		mode fs.FileMode
		want bool
	}{
		"ルート":              {".", fs.ModeDir, true},
		"必須の配布ファイル":        {"provenance.json", 0, true},
		"seed 用の manifest": {"manifest.json", 0, true},
		"pin の名前空間":        {cachePrefix, fs.ModeDir, true},
		"pin の名前空間を使うセマンティックキャッシュ": {cachePrefix + "/" + cacheFile, 0, true},
		"別の pin の名前空間":             {semanticCache + "/pother/" + cacheFile, 0, false},
		"AST キャッシュ":                {"cache/ast", fs.ModeDir, false},
		"ホスト固有の設定":                 {".graphify_root", 0, false},
		"ファイルは通常のファイルに限る":          {"graph.json", fs.ModeSymlink, false},
		"キャッシュ直下の未検証ファイル":          {semanticCache + "/" + cacheFile, 0, false},
		"セマンティックキャッシュ内の追加ディレクトリ":   {cachePrefix + "/other", fs.ModeDir, false},
		"ハッシュ先頭2文字のシャード":           {cachePrefix + "/aa", fs.ModeDir, true},
		"シャード配下のセマンティックキャッシュ":      {cachePrefix + "/aa/" + cacheFile, 0, true},
		"シャード名と一致しないキャッシュ":         {cachePrefix + "/ab/" + cacheFile, 0, false},
		"シャード配下の追加ディレクトリ":          {cachePrefix + "/aa/bb", fs.ModeDir, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, allowedArtifactEntry(tc.path, pinnedFingerprint, tc.mode))
		})
	}
}

func Test_semanticCacheFile(t *testing.T) {
	t.Parallel()

	hash := "ab" + strings.Repeat("c", 62)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前空間直下のキャッシュを受け付ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, semanticCacheFile(hash+".json"))
		})

		t.Run("ハッシュ先頭2文字のシャード配下のキャッシュを受け付ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, semanticCacheFile("ab/"+hash+".json"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ハッシュ先頭と一致しないシャードを拒否する", func(t *testing.T) {
			t.Parallel()

			assert.False(t, semanticCacheFile("cd/"+hash+".json"))
		})

		t.Run("ハッシュ名でないファイルを拒否する", func(t *testing.T) {
			t.Parallel()

			assert.False(t, semanticCacheFile("ab/local.json"))
		})

		t.Run("2段以上の階層を拒否する", func(t *testing.T) {
			t.Parallel()

			assert.False(t, semanticCacheFile("ab/ab/"+hash+".json"))
		})
	})
}

func Test_listTracked(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("コミット前でもindexに載っていれば昇順で返す", func(t *testing.T) {
			t.Chdir(repositoryWith(t,
				map[string]string{
					"graphify-out/nodes.json":       "{}",
					"graphify-out/graph.json":       "{}",
					"graphify-out/cache/entry.json": "{}",
					"untouched.txt":                 "x",
				},
				"graphify-out",
			))

			tracked, err := listTracked("graphify-out")

			require.NoError(t, err)
			assert.Equal(t, []string{
				"graphify-out/cache/entry.json",
				"graphify-out/graph.json",
				"graphify-out/nodes.json",
			}, tracked)
		})

		t.Run("ディスクにあっても未追跡なら空を返す", func(t *testing.T) {
			t.Chdir(repositoryWith(t, map[string]string{"graphify-out/graph.json": "{}"}))

			tracked, err := listTracked("graphify-out")

			require.NoError(t, err)
			assert.Empty(t, tracked)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("gitリポジトリの外では空ではなくエラーを返す", func(t *testing.T) {
			t.Chdir(t.TempDir())

			tracked, err := listTracked("graphify-out")

			require.Error(t, err)
			assert.Nil(t, tracked)
		})
	})
}

// captureLog が標準ロガーという共有状態を差し替えるため、Test_verifySpec は並列化しない。
// 一致したことは戻り値では区別できず、ログにしか出ない。
//
//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_verifySpec(t *testing.T) {
	// 「hello」の fingerprint は Test_promptFingerprint が graphify 本体との一致を実測した値。
	const spec = ".agents/graphify/extraction-spec.md"

	const helloFingerprint = "2cf24dba5fb0"

	t.Run("正常系", func(t *testing.T) {
		t.Run("pin と一致すれば一致した fingerprint をログに出す", func(t *testing.T) {
			logged := captureLog(t)

			err := verifySpec(spec, helloFingerprint, staticRead(map[string]string{spec: "hello"}))

			require.NoError(t, err)
			assert.Contains(t, logged.String(), helloFingerprint)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("pin と食い違えば実測値と pin の両方を添えて拒む", func(t *testing.T) {
			err := verifySpec(spec, pinnedFingerprint, staticRead(map[string]string{spec: "hello"}))

			require.ErrorIs(t, err, errSpecPinMismatch)
			assert.Contains(t, err.Error(), helloFingerprint)
			assert.Contains(t, err.Error(), pinnedFingerprint)
		})

		t.Run("spec を読めなければ一致とみなさずエラーにする", func(t *testing.T) {
			err := verifySpec(spec, pinnedFingerprint, staticRead(nil))

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.Contains(t, err.Error(), spec)
		})
	})
}

func Test_promptFingerprint(t *testing.T) {
	t.Parallel()

	// 期待値は graphify.cache.prompt_fingerprint に同じ入力を通して採った実測値。ここが
	// upstream とずれると名前空間が食い違い、pin もキャッシュも意味を失う。
	cases := map[string]struct {
		body string
		want string
	}{
		"空文字":             {"", "e3b0c44298fc"},
		"改行なしの1語":         {"hello", "2cf24dba5fb0"},
		"CRLFはLFと同じ結果になる": {"a\r\nb\r\n", "7e18f737311b"},
		"行末の空白は落とす":       {"a   \nb\t\n", "7e18f737311b"},
		"前後の空行と空白は落とす":    {"\n\n  a  \n\n", "ca978112ca1b"},
		"複数行":             {"# spec\n\nFILE_LIST\nCHUNK_PATH\n", "877d2b368e72"},
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for name, tt := range cases {
			t.Run(name+"のfingerprintがgraphify本体と一致する", func(t *testing.T) {
				t.Parallel()

				assert.Equal(t, tt.want, promptFingerprint([]byte(tt.body)))
			})
		}

		t.Run("常に12桁を返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, promptFingerprint([]byte("anything")), fingerprintLength)
		})

		t.Run("CRだけの改行もLFへ正規化する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, promptFingerprint([]byte("a\nb")), promptFingerprint([]byte("a\rb")))
		})
	})
}

func Test_readPinnedFingerprint(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントと空行を読み飛ばしてfingerprintを返す", func(t *testing.T) {
			t.Parallel()
			body := "# 見出し\n\ngraphify_version = \"0.9.25\"\nspec_fingerprint = \"d5fd89c46bb5\"\n"

			got, err := readPinnedFingerprint("pin.toml", staticRead(map[string]string{"pin.toml": body}))

			require.NoError(t, err)
			assert.Equal(t, "d5fd89c46bb5", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み込めなければエラーにする", func(t *testing.T) {
			t.Parallel()

			_, err := readPinnedFingerprint("absent.toml", staticRead(nil))

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("代入として解釈できない行は読み飛ばさずエラーにする", func(t *testing.T) {
			t.Parallel()
			body := "spec_fingerprint = \"d5fd89c46bb5\"\nspec_fingerprint: bare\n"

			_, err := readPinnedFingerprint("pin.toml", staticRead(map[string]string{"pin.toml": body}))

			require.ErrorIs(t, err, errPinInvalidLine)
			assert.Contains(t, err.Error(), "2 行目")
		})

		t.Run("同じキーの再定義は後勝ちにせずエラーにする", func(t *testing.T) {
			t.Parallel()
			body := "spec_fingerprint = \"aaaaaaaaaaaa\"\nspec_fingerprint = \"bbbbbbbbbbbb\"\n"

			_, err := readPinnedFingerprint("pin.toml", staticRead(map[string]string{"pin.toml": body}))

			require.ErrorIs(t, err, errPinDuplicateKey)
		})

		t.Run("spec_fingerprintが無ければエラーにする", func(t *testing.T) {
			t.Parallel()
			body := "graphify_version = \"0.9.25\"\n"

			_, err := readPinnedFingerprint("pin.toml", staticRead(map[string]string{"pin.toml": body}))

			require.ErrorIs(t, err, errPinMissingKey)
		})

		t.Run("空文字のspec_fingerprintは宣言されていないものとして扱う", func(t *testing.T) {
			t.Parallel()
			body := "spec_fingerprint = \"\"\n"

			_, err := readPinnedFingerprint("pin.toml", staticRead(map[string]string{"pin.toml": body}))

			require.ErrorIs(t, err, errPinMissingKey)
		})
		t.Run("長すぎて走査できない行の先を無いものとして扱わない", func(t *testing.T) {
			t.Parallel()
			body := "spec_fingerprint = \"d5fd89c46bb5\"\n# " + strings.Repeat("x", bufio.MaxScanTokenSize)

			_, err := readPinnedFingerprint("pin.toml", func(string) ([]byte, error) { return []byte(body), nil })
			require.ErrorIs(t, err, bufio.ErrTooLong)
		})
	})
}
