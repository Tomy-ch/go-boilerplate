package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

// repositoryRoot は、このパッケージのフォルダから見たリポジトリの直下。
const repositoryRoot = "../../.."

func Test_runShare(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("fetchは飛ばしたrunと取得したグラフの鮮度を出す", func(t *testing.T) {
			t.Chdir(t.TempDir())
			old := sampleArtifactRun()
			expired := old
			expired.ID++
			expired.CreatedAt = expired.CreatedAt.Add(time.Hour)
			run := expiredThenValidRunner(t, expired, old)

			var out bytes.Buffer

			require.NoError(t, runShare([]string{"fetch"}, func(string) string { return testArtifactBranch }, run, &out))
			assert.Contains(t, out.String(), "飛ばした run 13 ")
			assert.Contains(t, out.String(), "鮮度: 一致\n")
			assert.FileExists(t, filepath.Join(consumerOutput, graphArtifactFile))
		})
		t.Run("queryはGraphifyの答えを標準出力へ返す", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", lockFilename, "graphifyy==0.9.130 \\\n")
			testShareFile(t, ".", "graph.json", `{"built_at_commit":"`+testArtifactGraph+`"}`)
			bin := t.TempDir()
			script := []byte("#!/bin/sh\nprintf '%s:%s\\n' \"$1\" \"$2\"\n")
			//nolint:gosec // テスト用の実行ファイルなので実行権限が要ります。
			require.NoError(t, os.WriteFile(filepath.Join(bin, "graphify"), script, 0o700))
			t.Setenv("PATH", bin+":/usr/bin:/bin")
			values := map[string]string{"Q": "問い", "GRAPH": "graph.json"}
			run := versionRunner(testArtifactGraph)
			var out bytes.Buffer

			require.NoError(t, runShare([]string{"query"}, func(key string) string { return values[key] }, run, &out))
			assert.Equal(t, "query:問い\n", out.String())
		})
		t.Run("bundleは固定の版と現在時刻を配布物へ書く", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, graphOutput, graphArtifactFile, `{"built_at_commit":"`+testArtifactGraph+`"}`)
			testShareFile(t, graphOutput, metadataArtifactFile, `{"schema_version":"1.0.0"}`)
			testShareFile(t, graphOutput, manifestArtifactFile, "{}")
			testShareFile(t, ".", lockFilename, "graphifyy==0.9.130 \\\n")
			values := map[string]string{
				"GITHUB_REPOSITORY": testArtifactRepo, "GITHUB_REF_NAME": testArtifactBranch, "GITHUB_SHA": testArtifactCommit,
				"GITHUB_RUN_ID": "12", "GITHUB_RUN_ATTEMPT": "1",
				"GITHUB_WORKFLOW_REF": testArtifactRepo + "/.github/workflows/graphify-sync.yaml@refs/heads/" + testArtifactBranch,
			}
			run := versionRunner(testArtifactCommit)
			before := time.Now().Add(-time.Second)

			require.NoError(t, runShare([]string{"bundle"}, func(key string) string { return values[key] }, run, &bytes.Buffer{}))
			raw, err := os.ReadFile(filepath.Join(publishedOutput, "graphify", provenanceArtifactFile))
			require.NoError(t, err)
			var got shareProvenance
			require.NoError(t, json.Unmarshal(raw, &got))
			assert.Equal(t, "0.9.130", got.GraphifyVersion)
			generated, err := time.Parse(time.RFC3339, got.GeneratedAt)
			require.NoError(t, err)
			assert.WithinRange(t, generated, before, time.Now())
		})
		t.Run("semantic-stampは意味キャッシュの中身が変わったときだけ値を変える", func(t *testing.T) {
			t.Chdir(t.TempDir())
			stamp := func() string {
				var out bytes.Buffer
				require.NoError(t, runShare([]string{"semantic-stamp"}, nil, nil, &out))
				return out.String()
			}
			testShareFile(t, graphOutput, "cache/semantic/entry.json", "before")
			before := stamp()
			testShareFile(t, graphOutput, graphArtifactFile, "{}")
			assert.Equal(t, before, stamp())
			testShareFile(t, graphOutput, "cache/semantic/entry.json", "after")
			assert.NotEqual(t, before, stamp())
		})
		t.Run("seedは取得したグラフを生成の置き場へ複製する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", pinFilename, "spec_fingerprint = \""+testArtifactPin+"\"\n")
			var out bytes.Buffer

			require.NoError(t, runShare([]string{"seed"}, seedEnv(""), singleSeedRunner(t, sampleArtifactRun()), &out))
			assert.Contains(t, out.String(), "run 12\n")
			assert.FileExists(t, filepath.Join(graphOutput, graphArtifactFile))
			assert.FileExists(t, filepath.Join(graphOutput, manifestArtifactFile))
		})
	})

	t.Run("明示指定は公開元を一行だけ出す", func(t *testing.T) {
		t.Chdir(t.TempDir())
		var out bytes.Buffer
		run := func(name string, args ...string) (string, error) {
			require.Equal(t, "git", name)
			require.Equal(t, []string{"check-ref-format", "refs/heads/release/v2.3.0"}, args)
			return "", nil
		}

		require.NoError(t, runShare([]string{"resolve"}, func(key string) string {
			require.Equal(t, "GRAPHIFY_BRANCH", key)
			return "release/v2.3.0"
		}, run, &out))
		assert.Equal(t, "release/v2.3.0\n", out.String())
	})

	t.Run("不明な操作は出力せず失敗する", func(t *testing.T) {
		t.Chdir(t.TempDir())
		var out bytes.Buffer
		require.ErrorIs(t, runShare([]string{"unknown"}, func(string) string { return "" }, nil, &out), errShareUsage)
		assert.Empty(t, out.String())
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("操作の指定が1つでなければ使い方を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, runShare(nil, nil, nil, &bytes.Buffer{}), errShareUsage)
			require.ErrorIs(t, runShare([]string{"fetch", "seed"}, nil, nil, &bytes.Buffer{}), errShareUsage)
		})
		t.Run("取得元のブランチを特定できなければresolveもfetchも出力せず失敗する", func(t *testing.T) {
			t.Parallel()
			run := func(string, ...string) (string, error) { return "", nil }
			env := func(string) string { return "feature/x" }
			var out bytes.Buffer

			require.ErrorIs(t, runShare([]string{"resolve"}, env, run, &out), errGraphifyOverride)
			require.ErrorIs(t, runShare([]string{"fetch"}, env, run, &out), errGraphifyOverride)
			assert.Empty(t, out.String())
		})
		t.Run("fetchはoriginがGitHubでなければ成果物を照会しない", func(t *testing.T) {
			t.Parallel()
			run := func(name string, args ...string) (string, error) {
				require.Equal(t, "git", name)
				if args[0] == "remote" {
					return "https://example.com/repo.git\n", nil
				}
				return "", nil
			}

			err := runShare([]string{"fetch"}, func(string) string { return testArtifactBranch }, run, &bytes.Buffer{})
			require.ErrorIs(t, err, errGraphifyOrigin)
		})
		t.Run("fetchは成果物が無ければ取得済みと案内しない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			run := func(name string, args ...string) (string, error) {
				switch {
				case name == "gh":
					return "[]", nil
				case args[0] == "remote":
					return "https://github.com/" + testArtifactRepo + ".git\n", nil
				default:
					return "", nil
				}
			}
			var out bytes.Buffer

			err := runShare([]string{"fetch"}, func(string) string { return testArtifactBranch }, run, &out)
			require.ErrorIs(t, err, errNoArtifact)
			assert.Empty(t, out.String())
		})
		t.Run("semantic-stampは通常ファイル以外を含む意味キャッシュの値を出さない", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, graphOutput, "cache/semantic/entry.json", "entry")
			require.NoError(t, os.Symlink("entry.json", filepath.Join(graphOutput, semanticCache, "link.json")))
			var out bytes.Buffer

			require.ErrorIs(t, runShare([]string{"semantic-stamp"}, nil, nil, &out), errUnsafeBundleFile)
			assert.Empty(t, out.String())
		})
		t.Run("bundleは生成元を確かめられなければ配布物を作らない", func(t *testing.T) {
			t.Chdir(t.TempDir())

			err := runShare([]string{"bundle"}, func(string) string { return "" }, nil, &bytes.Buffer{})
			require.ErrorIs(t, err, errBundleSource)
			assert.NoDirExists(t, publishedOutput)
		})
	})
}

// expiredThenValidRunner は、新しい方の run の成果物が期限切れで、次の run から取得できる状況を再現します。
func expiredThenValidRunner(t *testing.T, expired, valid artifactRun) commandRunner {
	t.Helper()
	return func(name string, args ...string) (string, error) {
		switch {
		case name == "gh" && args[1] == "list" && args[5] == valid.Workflow:
			return artifactJSON(t, []artifactRun{expired, valid}), nil
		case name == "gh" && args[1] == "list":
			return "[]", nil
		case name == "gh" && args[2] == "13":
			return "no valid artifacts found to download\n", xerrors.New("gh failed")
		case name == "gh":
			writeArtifactFixture(t, args[8], valid, userGraphArtifact)
			return "", nil
		case args[0] == "remote":
			return "https://github.com/" + testArtifactRepo + ".git\n", nil
		case args[0] == "rev-parse":
			return testArtifactGraph + "\n", nil
		default:
			return "", nil
		}
	}
}

func versionRunner(commit string) commandRunner {
	return func(name string, _ ...string) (string, error) {
		if name == "graphify" {
			return "graphify 0.9.130\n", nil
		}
		return commit + "\n", nil
	}
}

func Test_describeFetched(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証対象ではなくグラフの生成元とHEADを比べた鮮度を示す", func(t *testing.T) {
			t.Parallel()
			head := strings.Repeat("a", 40)
			run := resolveTestRunner(t,
				resolveTestStep{argv: []string{"git", "rev-parse", "--verify", "HEAD"}, out: head + "\n"},
				resolveTestStep{argv: []string{"git", "merge-base", "--is-ancestor", testArtifactGraph, head}},
			)
			source, semantic := strings.Repeat("c", 40), strings.Repeat("d", 40)
			result := artifactResult{RunID: 12, Provenance: shareProvenance{
				SourceCommit: source, GraphCommit: testArtifactGraph, SemanticCommit: &semantic,
			}}

			got := describeFetched(run, testArtifactBranch, result)
			assert.Equal(t, "共有グラフ: ブランチ release/v2.3.0 / run 12 / "+consumerOutput+"/graph.json\n"+
				"検証対象: "+source+" / グラフ生成元: "+testArtifactGraph+" / 意味抽出元: "+semantic+"\n"+
				"比較先 HEAD: "+head+" / 鮮度: 古い\n", got)
		})
	})
}

func Test_restoreSeed(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("成果物が無ければ構造生成から開始すると出力して続行する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out bytes.Buffer
			run := func(name string, args ...string) (string, error) {
				require.Equal(t, "gh", name)
				require.Equal(t, []string{"run", "list"}, args[:2])
				return "[]", nil
			}

			require.NoError(t, restoreSeed(seedEnv(""), run, &out))
			assert.Contains(t, out.String(), "有効な seed 成果物がありません")
		})
		t.Run("履歴上の最新seedのpinが異なれば旧pinと現在のpinを出力しseedを複製せず続行する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			testShareFile(t, ".", pinFilename, "spec_fingerprint = \"d5fd89c46bb5\"\n")
			var out bytes.Buffer

			require.NoError(t, restoreSeed(seedEnv(""), singleSeedRunner(t, sampleArtifactRun()), &out))
			assert.Contains(t, out.String(), testArtifactPin)
			assert.Contains(t, out.String(), "d5fd89c46bb5")
			assert.NoDirExists(t, graphOutput)
		})
		t.Run("照会上限に達しても手動実行で許可されていれば構造生成から続行する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out bytes.Buffer

			require.NoError(t, restoreSeed(seedEnv("true"), runLimitRunner(t), &out))
			assert.Contains(t, out.String(), "手動実行のため構造生成から開始します")
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Run("照会上限に達して許可が無ければ飛ばしたrunだけを出力して停止する", func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out bytes.Buffer

			err := restoreSeed(seedEnv("false"), runLimitRunner(t), &out)
			require.ErrorIs(t, err, errArtifactRunLimit)
			assert.Contains(t, out.String(), "飛ばした run 12 ")
			assert.NotContains(t, out.String(), "構造生成から開始")
		})
		t.Run("Actionsのリポジトリが無ければ照会せず失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, restoreSeed(seedEnvWithout("GITHUB_REPOSITORY"), nil, &bytes.Buffer{}), errSeedContext)
		})
		t.Run("Actionsのブランチが無ければ照会せず失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, restoreSeed(seedEnvWithout("GITHUB_REF_NAME"), nil, &bytes.Buffer{}), errSeedContext)
		})
	})
}

func seedEnv(allowColdStart string) func(string) string {
	values := map[string]string{
		"GITHUB_REPOSITORY":         testArtifactRepo,
		"GITHUB_REF_NAME":           testArtifactBranch,
		"GITHUB_SHA":                strings.Repeat("c", 40),
		"GRAPHIFY_ALLOW_COLD_START": allowColdStart,
	}
	return func(key string) string { return values[key] }
}

func seedEnvWithout(missing string) func(string) string {
	env := seedEnv("false")
	return func(key string) string {
		if key == missing {
			return ""
		}
		return env(key)
	}
}

func singleSeedRunner(t *testing.T, item artifactRun) commandRunner {
	t.Helper()
	return func(name string, args ...string) (string, error) {
		switch {
		case name == "git":
			return "", nil
		case args[1] != "list":
			writeArtifactFixture(t, args[8], item, seedGraphArtifact)
			return "", nil
		case args[5] == item.Workflow:
			return artifactJSON(t, []artifactRun{item}), nil
		default:
			return "[]", nil
		}
	}
}

func runLimitRunner(t *testing.T) commandRunner {
	t.Helper()
	item := sampleArtifactRun()
	runs := make([]artifactRun, artifactRunLimit)
	for i := range runs {
		runs[i] = item
		runs[i].ID += int64(i)
	}
	return func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			return artifactJSON(t, runs), nil
		}
		return "no artifact matches any of the names or patterns provided", xerrors.New("gh failed")
	}
}

func Test_copySeed(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("seedのグラフと意味キャッシュを複製し保存先の既存ファイルを残す", func(t *testing.T) {
			t.Parallel()
			source, destination := t.TempDir(), t.TempDir()
			testShareFile(t, source, "graph.json", "new graph")
			testShareFile(t, source, "manifest.json", "new manifest")
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			testShareFile(t, destination, "GRAPH_REPORT.md", "existing report")

			require.NoError(t, copySeed(source, destination))

			data, err := testArtifactRoot(t, destination).ReadFile(graphArtifactFile)
			require.NoError(t, err)
			assert.Equal(t, "new graph", string(data))
			assert.FileExists(t, filepath.Join(destination, "cache/semantic/entry.json"))
			assert.FileExists(t, filepath.Join(destination, "GRAPH_REPORT.md"))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("seedにグラフが無ければ成功としない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, copySeed(t.TempDir(), t.TempDir()), os.ErrNotExist)
		})
		t.Run("意味キャッシュに通常ファイル以外があれば何も複製しない", func(t *testing.T) {
			t.Parallel()
			source, destination := t.TempDir(), t.TempDir()
			testShareFile(t, source, graphArtifactFile, "{}")
			testShareFile(t, source, "cache/semantic/entry.json", "{}")
			require.NoError(t, os.Symlink("entry.json", filepath.Join(source, semanticCache, "link.json")))

			require.ErrorIs(t, copySeed(source, destination), errUnsafeBundleFile)
			assert.NoFileExists(t, filepath.Join(destination, graphArtifactFile))
		})
	})
}

func Test_describeCommit(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("コミットがあればそのSHAを返す", func(t *testing.T) {
			t.Parallel()
			commit := strings.Repeat("a", 40)
			assert.Equal(t, commit, describeCommit(&commit))
		})
		t.Run("コミットが無ければ未収録と返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "未確認または未収録", describeCommit(nil))
		})
	})
}

func Test_commandOutput(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("コマンドの標準出力を返す", func(t *testing.T) {
			t.Parallel()
			out, err := commandOutput("git", "--version")
			require.NoError(t, err)
			assert.Contains(t, out, "git version")
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("コマンドが失敗すれば出力とともにエラーを返す", func(t *testing.T) {
			t.Parallel()
			out, err := commandOutput("git", "--invalid-graphify-option")
			require.Error(t, err)
			assert.NotEmpty(t, out)
		})
		t.Run("graphifyは許可されていて実行の成否だけを返す", func(t *testing.T) {
			t.Parallel()
			_, err := commandOutput("graphify", "--version")
			require.NotErrorIs(t, err, errShareCommand)
		})
		t.Run("許可されていないコマンドは実行せずエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := commandOutput("sh")
			require.ErrorIs(t, err, errShareCommand)
		})
	})
}

func Test_buildProvenance(t *testing.T) {
	t.Parallel()
	generated := time.Date(2026, time.December, 26, 2, 43, 0, 987, time.FixedZone("JST", 9*60*60))
	setup := func(t *testing.T) (bundleSource, func(string) string) {
		t.Helper()
		source, seed := t.TempDir(), t.TempDir()
		testShareFile(t, source, "graph.json", `{"built_at_commit":"`+strings.Repeat("b", 40)+`"}`)
		testShareFile(t, source, "spec-pin.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")
		testShareFile(t, source, "graphify.txt", "graphifyy==0.9.130 \\\n    --hash=sha256:00\n")
		values := map[string]string{
			"GITHUB_RUN_ID": "15", "GITHUB_RUN_ATTEMPT": "2",
			"GITHUB_REPOSITORY": "CompBaseline/go-boilerplate", "GITHUB_REF_NAME": "release/v2.3.0",
			"GITHUB_SHA":          strings.Repeat("a", 40),
			"GITHUB_WORKFLOW_REF": "CompBaseline/go-boilerplate/.github/workflows/graphify-sync.yaml@refs/heads/release/v2.3.0",
		}
		return bundleSource{
			graphDir: source, seedDir: seed, now: generated,
			pinPath: filepath.Join(source, "spec-pin.toml"), lockPath: filepath.Join(source, "graphify.txt"),
		}, func(key string) string { return values[key] }
	}
	head := func(t *testing.T, sha string) commandRunner {
		t.Helper()
		return func(name string, args ...string) (string, error) {
			if name == "graphify" {
				return "graphify 0.9.130\n", nil
			}
			require.Equal(t, "git", name)
			require.Equal(t, []string{"rev-parse", "HEAD"}, args)
			return sha + "\n", nil
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("実行元とグラフのコミットを記録し意味情報は未収録とする", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)

			got, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.NoError(t, err)
			assert.Equal(t, strings.Repeat("a", 40), got.SourceCommit)
			assert.Equal(t, strings.Repeat("b", 40), got.GraphCommit)
			assert.Equal(t, 2, got.RunAttempt)
			assert.Nil(t, got.SemanticCommit)
		})
		t.Run("version2として版の値とUTCの秒までの生成時刻を記録する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)

			got, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.NoError(t, err)
			assert.Equal(t, 2, got.Version)
			assert.Equal(t, "0.9.130", got.GraphifyVersion)
			assert.Equal(t, "2026-12-25T17:43:00Z", got.GeneratedAt)
			assert.True(t, validProvenanceFormat(got))
		})
		t.Run("pinのファイルが無ければ意味の欄をnullで書き出す", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			source.pinPath = filepath.Join(source.graphDir, "missing.toml")

			got, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.NoError(t, err)
			raw := artifactJSON(t, got)
			assert.Contains(t, raw, `"promptPin":null`)
			assert.Contains(t, raw, `"semanticCommit":null`)
			assert.Contains(t, raw, `"semanticDiffBaseCommit":null`)
		})
		t.Run("Extractで意味情報を更新した場合は実行元のコミットを意味抽出元として記録する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			extract := func(key string) string {
				switch key {
				case "GITHUB_WORKFLOW_REF":
					return "CompBaseline/go-boilerplate/.github/workflows/graphify-extract.yaml@refs/heads/release/v2.3.0"
				case "GRAPHIFY_SEMANTIC_UPDATED":
					return "true"
				default:
					return env(key)
				}
			}

			got, err := buildProvenance(extract, head(t, strings.Repeat("a", 40)), source)
			require.NoError(t, err)
			require.NotNil(t, got.SemanticCommit)
			assert.Equal(t, strings.Repeat("a", 40), *got.SemanticCommit)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("Graphifyの版がlockと違えば配布用の記録を作らず失敗する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			testShareFile(t, source.graphDir, "graphify.txt", "graphifyy==0.9.131\n")

			_, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.ErrorIs(t, err, errGraphifyVersion)
		})
		t.Run("pinの形式が不正なら意味の層なしに落とさず失敗する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			testShareFile(t, source.graphDir, "spec-pin.toml", "spec_fingerprint = \"broken\"\n")

			_, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.ErrorIs(t, err, errPromptPin)
		})
		t.Run("作業ツリーのHEADが実行元と異なればエラーを返す", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)

			_, err := buildProvenance(env, head(t, strings.Repeat("b", 40)), source)
			require.ErrorIs(t, err, errBundleSource)
		})
		t.Run("公開を担わないworkflowからは記録を作らない", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			other := func(key string) string {
				if key == "GITHUB_WORKFLOW_REF" {
					return "CompBaseline/go-boilerplate/.github/workflows/other.yaml@refs/heads/release/v2.3.0"
				}
				return env(key)
			}

			_, err := buildProvenance(other, nil, source)
			require.ErrorIs(t, err, errBundleSource)
		})
		t.Run("グラフが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			source.graphDir = t.TempDir()

			_, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
		t.Run("グラフが生成元のコミットを持たなければ失敗する", func(t *testing.T) {
			t.Parallel()
			source, env := setup(t)
			testShareFile(t, source.graphDir, graphArtifactFile, `{"nodes":[]}`)

			_, err := buildProvenance(env, head(t, strings.Repeat("a", 40)), source)
			require.ErrorIs(t, err, errGraphCommit)
		})
	})
}

func Test_graphifyVersion(t *testing.T) {
	t.Parallel()
	lock := func(t *testing.T, contents string) string {
		t.Helper()
		dir := t.TempDir()
		testShareFile(t, dir, "graphify.txt", contents)
		return filepath.Join(dir, "graphify.txt")
	}
	tool := func(t *testing.T, out string, err error) commandRunner {
		t.Helper()
		return func(name string, args ...string) (string, error) {
			require.Equal(t, "graphify", name)
			require.Equal(t, []string{"--version"}, args)
			return out, err
		}
	}
	const pinned = "numpy==2.4.0 \\\n    --hash=sha256:00\ngraphifyy==0.9.130 \\\n    --hash=sha256:00\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("実物とlockが一致すれば版の値だけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := graphifyVersion(tool(t, "graphify 0.9.130\n", nil), lock(t, pinned))
			require.NoError(t, err)
			assert.Equal(t, "0.9.130", got)
		})
		t.Run("extraを付けた固定からも版の値だけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := graphifyVersion(tool(t, "graphify 0.9.130\n", nil), lock(t, "graphifyy[sql]==0.9.130\n"))
			require.NoError(t, err)
			assert.Equal(t, "0.9.130", got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("実物の版がlockと異なれば両方の版を示して失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphifyVersion(tool(t, "graphify 0.9.13\n", nil), lock(t, pinned))
			require.ErrorIs(t, err, errGraphifyVersion)
			require.ErrorContains(t, err, "graphify 0.9.13")
			require.ErrorContains(t, err, "0.9.130")
		})
		t.Run("graphifyが失敗すれば出力が正しくても原因を示して失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphifyVersion(tool(t, "graphify 0.9.130\n", xerrors.New("exit status 1")), lock(t, pinned))
			require.ErrorIs(t, err, errGraphifyVersion)
			require.ErrorContains(t, err, "exit status 1")
		})
		t.Run("版の出力に名前が無ければ値が同じでも失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphifyVersion(tool(t, "0.9.130\n", nil), lock(t, pinned))
			require.ErrorIs(t, err, errGraphifyVersion)
		})
		t.Run("lockに版の固定が無ければ実物に訊かず失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphifyVersion(nil, lock(t, "graphifyy>=0.9.130\n"))
			require.ErrorIs(t, err, errGraphifyVersion)
		})
		t.Run("lockが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := graphifyVersion(nil, filepath.Join(t.TempDir(), "graphify.txt"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_samePromptPin(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("別の変数でも値が同じなら一致とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, samePromptPin(new("d5fd89c46bb5"), new("d5fd89c46bb5")))
		})
		t.Run("値が異なれば不一致とする", func(t *testing.T) {
			t.Parallel()
			assert.False(t, samePromptPin(new("d5fd89c46bb5"), new("0123456789ab")))
		})
		t.Run("どちらも無ければ一致とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, samePromptPin(nil, nil))
		})
		t.Run("片方だけ無ければ不一致とする", func(t *testing.T) {
			t.Parallel()
			assert.False(t, samePromptPin(nil, new("d5fd89c46bb5")))
			assert.False(t, samePromptPin(new("d5fd89c46bb5"), nil))
		})
	})
}

func Test_describePromptPin(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("pinがあればその値を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "d5fd89c46bb5", describePromptPin(new("d5fd89c46bb5")))
		})
		t.Run("pinが無ければなしと返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "なし", describePromptPin(nil))
		})
	})
}

func Test_checkSeedCompatibility(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	testShareFile(t, dir, "pin.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")
	pinPath := filepath.Join(dir, "pin.toml")
	source, previous := strings.Repeat("a", 40), strings.Repeat("b", 40)
	ancestry := func(result error) commandRunner {
		return func(name string, args ...string) (string, error) {
			require.Equal(t, "git", name)
			require.Equal(t, []string{"merge-base", "--is-ancestor", previous, source}, args)
			return "", result
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("履歴上にありpinが一致するseedを受け付ける", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("d5fd89c46bb5")}
			require.NoError(t, checkSeedCompatibility(seed, source, pinPath, ancestry(nil)))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("履歴上にあるseedのpinが異なれば旧pinと現在のpinを添えてpin変更を返す", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("0123456789ab"), RunID: 42}
			err := checkSeedCompatibility(seed, source, pinPath, ancestry(nil))
			require.ErrorIs(t, err, errSeedPinChanged)
			assert.Contains(t, err.Error(), "run 42")
			assert.Contains(t, err.Error(), "0123456789ab")
			assert.Contains(t, err.Error(), "d5fd89c46bb5")
		})
		t.Run("履歴外のseedはpinが異なってもpin変更ではなく非互換として飛ばす", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("0123456789ab")}
			err := checkSeedCompatibility(seed, source, pinPath, ancestry(exitError(t, 1)))
			require.ErrorIs(t, err, errSeedIncompatible)
			assert.NotErrorIs(t, err, errSeedPinChanged)
		})
		t.Run("履歴に無いcommitを指すseedはgitが128で終わっても非互換として飛ばす", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("d5fd89c46bb5")}
			err := checkSeedCompatibility(seed, source, pinPath, ancestry(exitError(t, 128)))
			require.ErrorIs(t, err, errSeedIncompatible)
		})
		t.Run("照合するActionsのコミットが不正ならgitを呼ばずに停止する", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("d5fd89c46bb5")}
			err := checkSeedCompatibility(seed, "invalid", pinPath, nil)
			require.ErrorIs(t, err, errSeedSource)
		})
		t.Run("履歴の照合自体が失敗すればseedを飛ばさず停止する", func(t *testing.T) {
			t.Parallel()
			seed := shareProvenance{SourceCommit: previous, PromptPin: new("d5fd89c46bb5")}
			err := checkSeedCompatibility(seed, source, pinPath, ancestry(exitError(t, 2)))
			require.ErrorIs(t, err, errSeedAncestry)
		})
		t.Run("現在のpinが不正ならgitを呼ばずに停止する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "spec-pin.toml", "broken")

			err := checkSeedCompatibility(shareProvenance{}, strings.Repeat("c", 40), filepath.Join(dir, "spec-pin.toml"), nil)
			require.ErrorIs(t, err, errPromptPin)
		})
	})
}

func Test_seedFallback(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("成果物が無ければ構造生成から続行する", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errNoArtifact, false)
			assert.True(t, proceed)
			assert.Contains(t, message, "有効な seed 成果物がありません")
		})
		t.Run("pin変更なら照会上限の許可が無くても理由と再抽出の案内を出して続行する", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(xerrors.Wrap(errSeedPinChanged, "run 42 の seed は pin 0123456789ab"), false)
			assert.True(t, proceed)
			assert.Contains(t, message, "run 42 の seed は pin 0123456789ab")
			assert.Contains(t, message, "Graphify Extract")
		})
		t.Run("照会上限は手動実行で許可されたときだけ手動実行の旨を出して続行する", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errArtifactRunLimit, true)
			assert.True(t, proceed)
			assert.Contains(t, message, "手動実行のため構造生成から開始します")
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("取得に成功していれば構造生成に流さず取得したseedを使う", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(nil, true)
			assert.False(t, proceed)
			assert.Empty(t, message)
		})
		t.Run("照会上限は許可が無ければ停止する", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errArtifactRunLimit, false)
			assert.False(t, proceed)
			assert.Empty(t, message)
		})
		t.Run("ダウンロード失敗は許可があっても構造生成に流さない", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errArtifactDownload, true)
			assert.False(t, proceed)
			assert.Empty(t, message)
		})
		t.Run("run一覧の照会失敗は許可があっても構造生成に流さない", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errArtifactRunList, true)
			assert.False(t, proceed)
			assert.Empty(t, message)
		})
		t.Run("履歴の照合失敗は許可があっても構造生成に流さない", func(t *testing.T) {
			t.Parallel()
			message, proceed := seedFallback(errSeedAncestry, true)
			assert.False(t, proceed)
			assert.Empty(t, message)
		})
	})
}

func exitError(t *testing.T, code int) error {
	t.Helper()
	err := exec.CommandContext(t.Context(), "sh", "-c", "exit "+strconv.Itoa(code)).Run() //nolint:gosec // 終了コードはテスト内で渡す整数だけで外部入力を含まない
	require.Error(t, err)
	return err
}

func Test_readPromptPin(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("pinファイルの指紋を返す", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "valid.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")

			got, err := readPromptPin(filepath.Join(dir, "valid.toml"))
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, "d5fd89c46bb5", *got)
		})
		t.Run("ファイルが無ければ意味の層が無いものとしてnilを返す", func(t *testing.T) {
			t.Parallel()
			got, err := readPromptPin(filepath.Join(t.TempDir(), "missing.toml"))
			require.NoError(t, err)
			assert.Nil(t, got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("指紋の形式が不正ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "invalid.toml", "spec_fingerprint = \"invalid\"\n")

			_, err := readPromptPin(filepath.Join(dir, "invalid.toml"))
			require.ErrorIs(t, err, errPromptPin)
		})
		t.Run("ファイルとして読めなければpin無しに落とさずエラーを返す", func(t *testing.T) {
			t.Parallel()
			got, err := readPromptPin(filepath.Join(t.TempDir(), "."))
			require.Error(t, err)
			assert.Nil(t, got)
		})
	})
}

func Test_applySemanticProvenance(t *testing.T) {
	t.Parallel()
	sourceSHA, legacy, baseline := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	seedWithSemantic := func(t *testing.T) string {
		t.Helper()
		seed := t.TempDir()
		testShareFile(t, seed, "provenance.json", `{"promptPin":"d5fd89c46bb5","semanticCommit":"`+legacy+
			`","semanticDiffBaseCommit":"`+baseline+`"}`)
		return seed
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("seedが無ければ意味キャッシュの最終更新コミットを差分基準にする", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			run := func(name string, args ...string) (string, error) {
				require.Equal(t, "git", name)
				switch args[0] {
				case "ls-files":
					return "tracked", nil
				case "log":
					assert.Contains(t, args, "--diff-filter=AM")
					return legacy + "\n", nil
				default:
					return "", xerrors.New("unexpected Git command")
				}
			}
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, false, run, source, t.TempDir()))
			assert.Nil(t, p.SemanticCommit)
			require.NotNil(t, p.SemanticDiffBaseCommit)
			assert.Equal(t, legacy, *p.SemanticDiffBaseCommit)
		})
		t.Run("Syncはseedの意味情報コミットと差分基準を引き継ぐ", func(t *testing.T) {
			t.Parallel()
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, true, nil, t.TempDir(), seedWithSemantic(t)))
			require.NotNil(t, p.SemanticCommit)
			assert.Equal(t, legacy, *p.SemanticCommit)
			require.NotNil(t, p.SemanticDiffBaseCommit)
			assert.Equal(t, baseline, *p.SemanticDiffBaseCommit)
		})
		t.Run("pinもキャッシュも無ければ意味の欄を付けずseedも読まない", func(t *testing.T) {
			t.Parallel()
			p := shareProvenance{Workflow: "graphify-extract.yaml", SourceCommit: sourceSHA}

			require.NoError(t, applySemanticProvenance(&p, true, nil, t.TempDir(), seedWithSemantic(t)))
			assert.Nil(t, p.SemanticCommit)
			assert.Nil(t, p.SemanticDiffBaseCommit)
		})
		t.Run("Extractは実行元のコミットを意味情報コミットと差分基準にする", func(t *testing.T) {
			t.Parallel()
			p := shareProvenance{Workflow: "graphify-extract.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, true, nil, t.TempDir(), seedWithSemantic(t)))
			require.NotNil(t, p.SemanticCommit)
			assert.Equal(t, sourceSHA, *p.SemanticCommit)
			require.NotNil(t, p.SemanticDiffBaseCommit)
			assert.Equal(t, sourceSHA, *p.SemanticDiffBaseCommit)
		})
		t.Run("Gitが追跡していない意味キャッシュから差分基準を作らない", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			run := func(_ string, args ...string) (string, error) {
				require.Equal(t, "ls-files", args[0])
				return "", nil
			}
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, false, run, source, t.TempDir()))
			assert.Nil(t, p.SemanticDiffBaseCommit)
		})
		t.Run("Extractでも意味情報が更新されていなければseedのコミットを引き継ぐ", func(t *testing.T) {
			t.Parallel()
			p := shareProvenance{Workflow: "graphify-extract.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, false, nil, t.TempDir(), seedWithSemantic(t)))
			require.NotNil(t, p.SemanticCommit)
			assert.Equal(t, legacy, *p.SemanticCommit)
		})
		t.Run("意味キャッシュを足したコミットが見つからなければ差分基準を記録しない", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			run := func(_ string, args ...string) (string, error) {
				if args[0] == "ls-files" {
					return "tracked", nil
				}
				return "\n", nil
			}
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.NoError(t, applySemanticProvenance(&p, false, run, source, t.TempDir()))
			assert.Nil(t, p.SemanticDiffBaseCommit)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("pinが無いのに意味キャッシュがあれば配布物を作らず失敗する", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA}

			require.ErrorIs(t, applySemanticProvenance(&p, false, nil, source, t.TempDir()), errPromptPinMissing)
		})
		t.Run("pinが無く意味キャッシュを読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "outside.json", "outside")
			require.NoError(t, os.MkdirAll(filepath.Join(source, "cache", "semantic"), 0o750))
			require.NoError(t, os.Symlink(filepath.Join(source, "outside.json"), filepath.Join(source, "cache", "semantic", "entry.json")))
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA}

			require.ErrorIs(t, applySemanticProvenance(&p, false, nil, source, t.TempDir()), errUnsafeBundleFile)
		})
		t.Run("seedのpinが現在と異なれば意味情報コミットを引き継がず失敗する", func(t *testing.T) {
			t.Parallel()
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("0123456789ab")}

			require.ErrorIs(t, applySemanticProvenance(&p, false, nil, t.TempDir(), seedWithSemantic(t)), errSeedPrompt)
			assert.Nil(t, p.SemanticCommit)
		})
		t.Run("seedのpinがnullなら意味情報コミットを引き継がず失敗する", func(t *testing.T) {
			t.Parallel()
			seed := t.TempDir()
			testShareFile(t, seed, "provenance.json", `{"promptPin":null}`)
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.ErrorIs(t, applySemanticProvenance(&p, false, nil, t.TempDir(), seed), errSeedPrompt)
		})
		t.Run("seedの生成元の型が合わなければpinが一致していても失敗する", func(t *testing.T) {
			t.Parallel()
			seed := t.TempDir()
			testShareFile(t, seed, "provenance.json", `{"promptPin":"d5fd89c46bb5","runId":"x"}`)
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.ErrorIs(t, applySemanticProvenance(&p, false, nil, t.TempDir(), seed), errSeedPrompt)
		})
		t.Run("seedの生成元を読めなければseedが無いものとせず失敗する", func(t *testing.T) {
			t.Parallel()
			seed := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(seed, provenanceArtifactFile), 0o750))
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.ErrorContains(t, applySemanticProvenance(&p, false, nil, t.TempDir(), seed), "seed の生成元を読み込めません")
		})
		t.Run("追跡状況を取得できなければ追跡していないものとせず失敗する", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
			failed := xerrors.New("git failed")
			run := func(string, ...string) (string, error) { return "", failed }
			p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: new("d5fd89c46bb5")}

			require.ErrorIs(t, applySemanticProvenance(&p, false, run, source, t.TempDir()), failed)
		})
	})
}

func Test_semanticFiles(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("意味キャッシュが無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			files, err := semanticFiles(t.TempDir())
			require.NoError(t, err)
			assert.Empty(t, files)
		})
		t.Run("意味キャッシュのファイルを相対パスで返す", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")

			files, err := semanticFiles(source)
			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join("cache", "semantic", "entry.json")}, files)
		})
	})
}

func Test_writeBundles(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("閲覧用にはmanifestを含めずseedにはmanifestと意味キャッシュを含める", func(t *testing.T) {
			t.Parallel()
			source, destination := t.TempDir(), t.TempDir()
			for _, name := range []string{"graph.json", "metadata.json", "manifest.json", "cache/semantic/entry.json"} {
				testShareFile(t, source, name, "{}")
			}

			require.NoError(t, writeBundles(source, destination, shareProvenance{Version: 1}))
			assert.FileExists(t, filepath.Join(destination, userGraphArtifact, "provenance.json"))
			assert.NoFileExists(t, filepath.Join(destination, userGraphArtifact, "manifest.json"))
			assert.FileExists(t, filepath.Join(destination, seedGraphArtifact, "manifest.json"))
			assert.FileExists(t, filepath.Join(destination, seedGraphArtifact, "cache/semantic/entry.json"))
		})
		t.Run("書き出した両方の成果物は取得側の検証を通る", func(t *testing.T) {
			t.Parallel()
			item, source, destination := sampleArtifactRun(), t.TempDir(), t.TempDir()
			writeArtifactFixture(t, source, item, seedGraphArtifact)
			writeArtifactTestFile(t, source, "cache/semantic/p"+testArtifactPin+"/"+strings.Repeat("a", 64)+".json", "{}")
			p, err := validateDownloadedArtifact(source, seedGraphArtifact, testArtifactRepo, item)
			require.NoError(t, err)
			p.SemanticCommit, p.SemanticDiffBaseCommit = &item.Commit, &item.Commit

			require.NoError(t, writeBundles(source, destination, p))

			_, err = validateDownloadedArtifact(filepath.Join(destination, userGraphArtifact), userGraphArtifact, testArtifactRepo, item)
			require.NoError(t, err)
			_, err = validateDownloadedArtifact(filepath.Join(destination, seedGraphArtifact), seedGraphArtifact, testArtifactRepo, item)
			require.NoError(t, err)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("seedに要るmanifestが無ければ成功としない", func(t *testing.T) {
			t.Parallel()
			source := t.TempDir()
			testShareFile(t, source, graphArtifactFile, "{}")
			testShareFile(t, source, metadataArtifactFile, "{}")

			require.ErrorIs(t, writeBundles(source, t.TempDir(), shareProvenance{}), os.ErrNotExist)
		})
		t.Run("意味キャッシュに通常ファイル以外があれば何も書き出さない", func(t *testing.T) {
			t.Parallel()
			source, destination := t.TempDir(), t.TempDir()
			testShareFile(t, source, "cache/semantic/entry.json", "{}")
			require.NoError(t, os.Symlink("entry.json", filepath.Join(source, semanticCache, "link.json")))

			require.ErrorIs(t, writeBundles(source, destination, shareProvenance{}), errUnsafeBundleFile)
			assert.NoDirExists(t, filepath.Join(destination, userGraphArtifact))
		})
	})
}

func Test_copyBundleFile(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("通常ファイルを保存先のディレクトリを作って複製する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "source.json", "{}")
			destination := filepath.Join(dir, "out/graph.json")

			require.NoError(t, copyBundleFile(filepath.Join(dir, "source.json"), destination))
			assert.FileExists(t, destination)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("シンボリックリンクは複製せずエラーを返す", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "source.json", "{}")
			link := filepath.Join(dir, "link.json")
			require.NoError(t, os.Symlink(filepath.Join(dir, "source.json"), link))

			require.ErrorIs(t, copyBundleFile(link, filepath.Join(dir, "out/graph.json")), errUnsafeBundleFile)
		})
		t.Run("保存先のディレクトリを作れなければ失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			testShareFile(t, dir, "source.json", "{}")
			testShareFile(t, dir, "out", "not a directory")

			require.ErrorIs(t, copyBundleFile(filepath.Join(dir, "source.json"), filepath.Join(dir, "out", "graph.json")), syscall.ENOTDIR)
		})
	})
}

func TestGraphifySourceMake(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	makefile, err := filepath.Abs(filepath.Join(repositoryRoot, ".makefiles", "graphify", "export.mk"))
	require.NoError(t, err)
	require.NoError(t, os.Symlink("/bin/sh", filepath.Join(dir, "go")))
	stub := "[ \"$*\" = './scripts/agent/graphify-share resolve' ] || exit 2\n" +
		"printf '%s\\n' \"$GRAPHIFY_BRANCH\"\n"
	testShareFile(t, dir, "run", stub)

	//nolint:gosec // このリポジトリの固定 Makefile と固定ターゲットをテストします。
	cmd := exec.CommandContext(
		t.Context(),
		"make",
		"--no-print-directory",
		"-f",
		makefile,
		"graphify-source-branch",
		"GRAPHIFY_BRANCH=release/v2.3.0",
	)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "release/v2.3.0\n", string(out))
}

func TestGraphifyMakefileOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("問いを固定するファイルをほかのファイルより先に読む", func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join(repositoryRoot, "makefile"))
			require.NoError(t, err)
			before, _, found := strings.Cut(string(raw), "\ninclude .makefiles/graphify/export.mk\n")
			require.True(t, found)
			assert.NotRegexp(t, `(?m)^[ \t]*-?s?include\b`, before)
			raw, err = os.ReadFile(filepath.Join(repositoryRoot, ".makefiles", "graphify", "export.mk"))
			require.NoError(t, err)
			beforePin, _, found := strings.Cut(string(raw), "\noverride Q := $(value Q)\n")
			require.True(t, found)
			assert.NotRegexp(t, `(?m)^[^#\n]*\$[({]shell`, beforePin)
			assert.NotRegexp(t, `(?m)^[^#\n]*\$[({]shell`, before)
		})
	})
}

func TestGraphifyInstallMake(t *testing.T) {
	t.Parallel()

	makefile, err := filepath.Abs(filepath.Join(repositoryRoot, ".makefiles", "graphify", "export.mk"))
	require.NoError(t, err)
	install := func(t *testing.T, script string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		testShareFile(t, dir, ".claude/scripts/bootstrap-external-skills.sh", script)
		//nolint:gosec // このリポジトリの固定 Makefile と固定ターゲットをテストします。
		cmd := exec.CommandContext(t.Context(), "make", "--no-print-directory", "-f", makefile, "graphify-install")
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("固定版を入れるスクリプトをbashで引数なしで呼ぶ", func(t *testing.T) {
			t.Parallel()
			out, err := install(t, "case $BASH in */bash) echo \"bash $#\" ;; esac\n")
			require.NoError(t, err)
			assert.Equal(t, "bash 0\n", out)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("スクリプトが失敗すれば失敗する", func(t *testing.T) {
			t.Parallel()
			out, err := install(t, "echo called\nexit 3\n")
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, "called\n", out)
		})
	})
}

func TestGraphifyQueryMake(t *testing.T) {
	t.Parallel()

	makefile, err := filepath.Abs(filepath.Join(repositoryRoot, ".makefiles", "graphify", "export.mk"))
	require.NoError(t, err)
	question := `$(shell touch expanded) $(touch expanded) "引用" 'x' \ $HOME $$ #c`
	command := func(t *testing.T, args, env []string) *exec.Cmd {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.Symlink("/bin/sh", filepath.Join(dir, "go")))
		testShareFile(t, dir, "run", "[ \"$*\" = './scripts/agent/graphify-share query' ] || exit 2\n"+
			"printf '%s\\n%s\\n%s\\n' \"$Q\" \"$GRAPH\" \"${PATH%%:*}\"\n")
		//nolint:gosec // このリポジトリの固定 Makefile と固定ターゲットをテストします。
		cmd := exec.CommandContext(t.Context(), "make",
			append([]string{"--no-print-directory", "-f", makefile, "graphify-query"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append(env,
			"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))...)
		return cmd
	}
	install := func(t *testing.T, cache string) string {
		t.Helper()
		bin := filepath.Join(cache, "go-boilerplate", "graphify", "bin")
		require.NoError(t, os.MkdirAll(bin, 0o700))
		require.NoError(t, os.Symlink("/bin/sh", filepath.Join(bin, "graphify")))
		return bin
	}
	passed := question + "\ngraph $x.json\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("引数の問いとグラフを展開せず固定版のPATHとともに渡す", func(t *testing.T) {
			t.Parallel()
			cache := t.TempDir()
			bin := install(t, cache)
			cmd := command(t, []string{"Q=" + question, "GRAPH=graph $x.json"}, []string{"XDG_CACHE_HOME=" + cache})

			out, err := cmd.Output()
			require.NoError(t, err)
			assert.Equal(t, passed+bin+"\n", string(out))
			assert.NoFileExists(t, filepath.Join(cmd.Dir, "expanded"))
		})
		t.Run("環境変数の問いとグラフを展開せず固定版のPATHとともに渡す", func(t *testing.T) {
			t.Parallel()
			cache := t.TempDir()
			bin := install(t, cache)
			cmd := command(t, nil, []string{"Q=" + question, "GRAPH=graph $x.json", "XDG_CACHE_HOME=" + cache})

			out, err := cmd.Output()
			require.NoError(t, err)
			assert.Equal(t, passed+bin+"\n", string(out))
			assert.NoFileExists(t, filepath.Join(cmd.Dir, "expanded"))
		})
		t.Run("キャッシュの場所が未指定ならホームの固定版を使う", func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			bin := install(t, filepath.Join(home, ".cache"))
			cmd := command(t, []string{"Q=" + question, "GRAPH=graph $x.json"}, []string{"HOME=" + home, "XDG_CACHE_HOME="})

			out, err := cmd.Output()
			require.NoError(t, err)
			assert.Equal(t, passed+bin+"\n", string(out))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("後に読むファイルが読み込み時にシェルを呼んでも問いを実行しない", func(t *testing.T) {
			t.Parallel()
			cmd := command(t, []string{"Q=" + question, "GRAPH=graph $x.json", "-n"}, nil)
			testShareFile(t, cmd.Dir, "root.mk", "include "+makefile+"\nLATER := $(shell true)\n")
			cmd.Args[3] = "root.mk"

			require.NoError(t, cmd.Run())
			assert.NoFileExists(t, filepath.Join(cmd.Dir, "expanded"))
		})
		t.Run("固定版が無ければPATHの別のGraphifyを使わず入れ方を示す", func(t *testing.T) {
			t.Parallel()
			cmd := command(t, []string{"Q=x"}, []string{"XDG_CACHE_HOME=" + t.TempDir()})
			require.NoError(t, os.Symlink("/bin/sh", filepath.Join(cmd.Dir, "graphify")))

			out, err := cmd.Output()
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Empty(t, string(out))
			assert.Contains(t, string(exitErr.Stderr), "make graphify-install")
		})
	})
}

func testShareFile(t *testing.T, dir, name, content string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func Test_readShareFile(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) string {
		t.Helper()
		parent := t.TempDir()
		dir := filepath.Join(parent, "share")
		testShareFile(t, dir, "graph.json", "{}")
		testShareFile(t, parent, "elsewhere.json", "outside share")
		return dir
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("共有ディレクトリ内のファイルを読む", func(t *testing.T) {
			t.Parallel()
			data, err := readShareFile(setup(t), "graph.json")
			require.NoError(t, err)
			assert.JSONEq(t, "{}", string(data))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("共有ディレクトリの外を指すパスは読まずエラーを返す", func(t *testing.T) {
			t.Parallel()
			_, err := readShareFile(setup(t), "../elsewhere.json")
			require.Error(t, err)
		})
	})
}

func Test_writeShareFile(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (string, string) {
		t.Helper()
		parent := t.TempDir()
		dir := filepath.Join(parent, "share")
		require.NoError(t, os.Mkdir(dir, shareDirMode))
		return parent, dir
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("共有ディレクトリ内にファイルを書く", func(t *testing.T) {
			t.Parallel()
			_, dir := setup(t)

			require.NoError(t, writeShareFile(dir, provenanceArtifactFile, []byte("{}")))
			assert.FileExists(t, filepath.Join(dir, provenanceArtifactFile))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("共有ディレクトリの外を指すパスには書かずエラーを返す", func(t *testing.T) {
			t.Parallel()
			parent, dir := setup(t)

			require.Error(t, writeShareFile(dir, "../elsewhere.json", []byte("{}")))
			assert.NoFileExists(t, filepath.Join(parent, "elsewhere.json"))
		})
	})
}
