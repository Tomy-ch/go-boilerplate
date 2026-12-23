package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

func Test_runShare(t *testing.T) {
	t.Parallel()

	t.Run("明示指定は公開元を一行だけ出す", func(t *testing.T) {
		t.Parallel()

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
		t.Parallel()

		var out bytes.Buffer
		require.ErrorIs(t, runShare([]string{"unknown"}, func(string) string { return "" }, nil, &out), errShareUsage)
		assert.Empty(t, out.String())
	})
}

func Test_restoreSeed(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	run := func(name string, args ...string) (string, error) {
		require.Equal(t, "gh", name)
		require.Equal(t, []string{"run", "list"}, args[:2])
		return "[]", nil
	}
	env := map[string]string{"GITHUB_REPOSITORY": "Tomy-ch/go-boilerplate", "GITHUB_REF_NAME": "release/v2.3.0"}

	require.NoError(t, restoreSeed(func(key string) string { return env[key] }, run, &out))
	assert.Contains(t, out.String(), "有効な seed 成果物がありません")
}

func Test_copySeed(t *testing.T) {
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
}

func Test_describeCommit(t *testing.T) {
	t.Parallel()

	commit := strings.Repeat("a", 40)
	assert.Equal(t, commit, describeCommit(&commit))
	assert.Equal(t, "未確認または未収録", describeCommit(nil))
}

func Test_commandOutput(t *testing.T) {
	t.Parallel()

	out, err := commandOutput("git", "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "git version")

	out, err = commandOutput("git", "--invalid-graphify-option")
	require.Error(t, err)
	assert.NotEmpty(t, out)

	_, err = commandOutput("sh")
	require.ErrorIs(t, err, errShareCommand)
}

func Test_buildProvenance(t *testing.T) {
	t.Parallel()

	source, seed := t.TempDir(), t.TempDir()
	sourceSHA, graphSHA := strings.Repeat("a", 40), strings.Repeat("b", 40)
	testShareFile(t, source, "graph.json", `{"built_at_commit":"`+graphSHA+`"}`)
	testShareFile(t, source, "spec-pin.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")
	pinPath := filepath.Join(source, "spec-pin.toml")
	env := map[string]string{
		"GITHUB_RUN_ID": "15", "GITHUB_RUN_ATTEMPT": "2",
		"GITHUB_REPOSITORY": "Tomy-ch/go-boilerplate", "GITHUB_REF_NAME": "release/v2.3.0",
		"GITHUB_SHA":          sourceSHA,
		"GITHUB_WORKFLOW_REF": "Tomy-ch/go-boilerplate/.github/workflows/graphify-sync.yaml@refs/heads/release/v2.3.0",
	}

	head := sourceSHA
	run := func(name string, args ...string) (string, error) {
		require.Equal(t, "git", name)
		require.Equal(t, []string{"rev-parse", "HEAD"}, args)
		return head + "\n", nil
	}
	got, err := buildProvenance(func(key string) string { return env[key] }, run, source, seed, pinPath)
	require.NoError(t, err)
	assert.Equal(t, sourceSHA, got.SourceCommit)
	assert.Equal(t, graphSHA, got.GraphCommit)
	assert.Equal(t, 2, got.RunAttempt)
	assert.Nil(t, got.SemanticCommit)

	head = graphSHA
	_, err = buildProvenance(func(key string) string { return env[key] }, run, source, seed, pinPath)
	require.ErrorIs(t, err, errBundleSource)
}

func Test_checkSeedCompatibility(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	testShareFile(t, dir, "pin.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")
	pinPath := filepath.Join(dir, "pin.toml")
	source, previous := strings.Repeat("a", 40), strings.Repeat("b", 40)
	seed := shareProvenance{SourceCommit: previous, PromptPin: "d5fd89c46bb5"}
	run := func(name string, args ...string) (string, error) {
		require.Equal(t, "git", name)
		require.Equal(t, []string{"merge-base", "--is-ancestor", previous, source}, args)
		return "", nil
	}
	require.NoError(t, checkSeedCompatibility(seed, source, pinPath, run))
	seed.PromptPin = "different"
	require.ErrorIs(t, checkSeedCompatibility(seed, source, pinPath, nil), errSeedIncompatible)
}

func Test_readPromptPin(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	testShareFile(t, dir, "valid.toml", "spec_fingerprint = \"d5fd89c46bb5\"\n")
	got, err := readPromptPin(filepath.Join(dir, "valid.toml"))
	require.NoError(t, err)
	assert.Equal(t, "d5fd89c46bb5", got)

	testShareFile(t, dir, "invalid.toml", "spec_fingerprint = \"invalid\"\n")
	_, err = readPromptPin(filepath.Join(dir, "invalid.toml"))
	require.ErrorIs(t, err, errPromptPin)
}

func Test_applySemanticProvenance(t *testing.T) {
	t.Parallel()

	source, seed := t.TempDir(), t.TempDir()
	sourceSHA, legacy := strings.Repeat("a", 40), strings.Repeat("b", 40)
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
	p := shareProvenance{Workflow: "graphify-sync.yaml", SourceCommit: sourceSHA, PromptPin: "d5fd89c46bb5"}
	require.NoError(t, applySemanticProvenance(&p, false, run, source, seed))
	assert.Nil(t, p.SemanticCommit)
	require.NotNil(t, p.SemanticDiffBaseCommit)
	assert.Equal(t, legacy, *p.SemanticDiffBaseCommit)

	baseline := strings.Repeat("c", 40)
	testShareFile(t, seed, "provenance.json", `{"promptPin":"d5fd89c46bb5","semanticCommit":"`+legacy+
		`","semanticDiffBaseCommit":"`+baseline+`"}`)
	require.NoError(t, applySemanticProvenance(&p, true, nil, source, seed))
	require.NotNil(t, p.SemanticCommit)
	assert.Equal(t, legacy, *p.SemanticCommit)
	require.NotNil(t, p.SemanticDiffBaseCommit)
	assert.Equal(t, baseline, *p.SemanticDiffBaseCommit)

	p.Workflow = "graphify-extract.yaml"
	require.NoError(t, applySemanticProvenance(&p, true, nil, source, seed))
	require.NotNil(t, p.SemanticCommit)
	assert.Equal(t, sourceSHA, *p.SemanticCommit)
	require.NotNil(t, p.SemanticDiffBaseCommit)
	assert.Equal(t, sourceSHA, *p.SemanticDiffBaseCommit)
}

func Test_semanticFiles(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	files, err := semanticFiles(source)
	require.NoError(t, err)
	assert.Empty(t, files)
	testShareFile(t, source, "cache/semantic/entry.json", "semantic cache")
	files, err = semanticFiles(source)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join("cache", "semantic", "entry.json")}, files)
}

func Test_writeBundles(t *testing.T) {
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
}

func Test_copyBundleFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	testShareFile(t, dir, "source.json", "{}")
	source := filepath.Join(dir, "source.json")
	destination := filepath.Join(dir, "out/graph.json")
	require.NoError(t, copyBundleFile(source, destination))
	assert.FileExists(t, destination)

	link := filepath.Join(dir, "link.json")
	require.NoError(t, os.Symlink(source, link))
	require.ErrorIs(t, copyBundleFile(link, destination), errUnsafeBundleFile)
}

func TestGraphifySourceMake(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	makefile, err := filepath.Abs(filepath.Join("..", "..", ".makefiles", "graphify", "export.mk"))
	require.NoError(t, err)
	require.NoError(t, os.Symlink("/bin/sh", filepath.Join(dir, "go")))
	stub := "[ \"$*\" = './scripts/graphify-share resolve' ] || exit 2\n" +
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

func testShareFile(t *testing.T, dir, name, content string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func Test_readShareFile(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	dir := filepath.Join(parent, "share")
	testShareFile(t, dir, "graph.json", "{}")
	testShareFile(t, parent, "elsewhere.json", "outside share")

	data, err := readShareFile(dir, "graph.json")
	require.NoError(t, err)
	assert.JSONEq(t, "{}", string(data))
	_, err = readShareFile(dir, "../elsewhere.json")
	require.Error(t, err)
}

func Test_writeShareFile(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	dir := filepath.Join(parent, "share")
	require.NoError(t, os.Mkdir(dir, shareDirMode))

	require.NoError(t, writeShareFile(dir, provenanceArtifactFile, []byte("{}")))
	assert.FileExists(t, filepath.Join(dir, provenanceArtifactFile))
	require.Error(t, writeShareFile(dir, "../elsewhere.json", []byte("{}")))
	assert.NoFileExists(t, filepath.Join(parent, "elsewhere.json"))
}
