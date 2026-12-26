package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	graphOutput     = "graphify-out"
	consumerOutput  = "graphify-out/shared"
	startingSeed    = "tmp/graphify-share/seed"
	publishedOutput = "tmp/graphify-share/publish"
	semanticCache   = "cache/semantic"
	pinFilename     = ".agents/graphify/spec-pin.toml"
	lockFilename    = "python/graphify.txt"
	generatedAtForm = "2006-01-02T15:04:05Z"
	shareDirMode    = 0o750
	shareFileMode   = 0o600
)

var (
	commitPattern       = regexp.MustCompile(`^[a-f0-9]{40}$`)
	pinPattern          = regexp.MustCompile(`(?m)^spec_fingerprint = "([a-f0-9]{12})"$`)
	lockedVersion       = regexp.MustCompile(`(?m)^graphifyy(?:\[[^\]]*\])?==([0-9]+(?:\.[0-9]+)+)(?:\s|$)`)
	errShareUsage       = xerrors.New("使い方: graphify-share resolve|fetch|query|seed|semantic-stamp|bundle")
	errShareCommand     = xerrors.New("Graphify 共有操作で扱えないコマンドです")
	errSeedContext      = xerrors.New("seed の取得には Actions のリポジトリとブランチが必要です")
	errSeedSource       = xerrors.New("seed を照合する Actions のコミットが不正です")
	errSeedIncompatible = xerrors.New("seed の生成元が現在のコミット履歴に含まれません")
	errSeedPinChanged   = xerrors.New("履歴上の最新 seed は抽出仕様の pin が現在と異なります")
	errSeedAncestry     = xerrors.New("seed の生成元の履歴を照合できません")
	errSeedPrompt       = xerrors.New("seed の抽出仕様が現在の pin と一致しません")
	errBundleSource     = xerrors.New("Actions の成果物生成元を確認できません")
	errGraphCommit      = xerrors.New("graph.json の生成元コミットを確認できません")
	errPromptPin        = xerrors.New("抽出仕様の fingerprint を確認できません")
	errPromptPinMissing = xerrors.New("抽出仕様の pin が無いのに意味キャッシュがあります")
	errGraphifyVersion  = xerrors.New("Graphify の版が固定と一致することを確認できません")
	errUnsafeBundleFile = xerrors.New("共有対象に通常ファイル以外が含まれています")
)

type commandRunner func(name string, args ...string) (string, error)

type shareProvenance struct {
	Version                int     `json:"version"`
	Repository             string  `json:"repository"`
	Branch                 string  `json:"branch"`
	Workflow               string  `json:"workflow"`
	RunID                  int64   `json:"runId"`
	RunAttempt             int     `json:"runAttempt"`
	SourceCommit           string  `json:"sourceCommit"`
	GraphCommit            string  `json:"graphCommit"`
	PromptPin              *string `json:"promptPin"`
	SemanticCommit         *string `json:"semanticCommit"`
	SemanticDiffBaseCommit *string `json:"semanticDiffBaseCommit"`
	GraphifyVersion        string  `json:"graphifyVersion"`
	GeneratedAt            string  `json:"generatedAt"`
}

type bundleSource struct {
	graphDir string
	seedDir  string
	pinPath  string
	lockPath string
	now      time.Time
}

func main() {
	log.SetFlags(0)
	if err := runShare(os.Args[1:], os.Getenv, commandOutput, os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func runShare(args []string, env func(string) string, run commandRunner, out io.Writer) error {
	if len(args) != 1 {
		return errShareUsage
	}

	switch args[0] {
	case "resolve":
		branch, err := resolveSourceBranch(env("GRAPHIFY_BRANCH"), run)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, branch)
		return err
	case "fetch":
		branch, err := resolveSourceBranch(env("GRAPHIFY_BRANCH"), run)
		if err != nil {
			return err
		}
		repository, err := originRepository(run)
		if err != nil {
			return err
		}
		result, err := fetchArtifact(run, "github.com/"+repository, branch, userGraphArtifact, consumerOutput, nil, out)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(out, describeFetched(run, branch, result))
		return err
	case "query":
		return queryGraph(env, run, askGraphify, out, os.Stderr)
	case "seed":
		return restoreSeed(env, run, out)
	case "semantic-stamp":
		files, err := semanticFiles(graphOutput)
		if err != nil {
			return err
		}
		digest := sha256.New()
		for _, name := range files {
			data, err := readShareFile(graphOutput, name)
			if err != nil {
				return xerrors.Wrap(err, "意味キャッシュを読み込めません")
			}
			_, _ = fmt.Fprintf(digest, "%s\x00%x\n", name, sha256.Sum256(data))
		}
		_, err = fmt.Fprintln(out, hex.EncodeToString(digest.Sum(nil)))
		return err
	case "bundle":
		provenance, err := buildProvenance(env, run, bundleSource{
			graphDir: graphOutput, seedDir: startingSeed, pinPath: pinFilename, lockPath: lockFilename, now: time.Now(),
		})
		if err != nil {
			return err
		}
		return writeBundles(graphOutput, publishedOutput, provenance)
	default:
		return errShareUsage
	}
}

func describeFetched(run commandRunner, branch string, result artifactResult) string {
	p := result.Provenance
	head, freshness := graphFreshness(run, p.GraphCommit)
	return fmt.Sprintf("共有グラフ: ブランチ %s / run %d / %s/graph.json\n"+
		"検証対象: %s / グラフ生成元: %s / 意味抽出元: %s\n"+
		"比較先 HEAD: %s / 鮮度: %s\n",
		branch, result.RunID, consumerOutput, p.SourceCommit, p.GraphCommit, describeCommit(p.SemanticCommit), head, freshness)
}

func restoreSeed(env func(string) string, run commandRunner, out io.Writer) error {
	repository, branch := env("GITHUB_REPOSITORY"), env("GITHUB_REF_NAME")
	if repository == "" || branch == "" {
		return errSeedContext
	}
	compatible := func(p shareProvenance) error {
		return checkSeedCompatibility(p, env("GITHUB_SHA"), pinFilename, run)
	}
	result, err := fetchArtifact(run, "github.com/"+repository, branch, seedGraphArtifact, startingSeed, compatible, out)
	if message, proceed := seedFallback(err, env("GRAPHIFY_ALLOW_COLD_START") == "true"); proceed {
		_, err = fmt.Fprintln(out, message)
		return err
	}
	if err != nil {
		return err
	}
	if err := copySeed(startingSeed, graphOutput); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "共有 seed: ブランチ %s / run %d\n", branch, result.RunID)
	return err
}

func checkSeedCompatibility(p shareProvenance, source, pinPath string, run commandRunner) error {
	if !commitPattern.MatchString(source) {
		return errSeedSource
	}
	pin, err := readPromptPin(pinPath)
	if err != nil {
		return err
	}
	if _, err := run("git", "merge-base", "--is-ancestor", p.SourceCommit, source); err != nil {
		var exitErr *exec.ExitError
		if xerrors.As(err, &exitErr) && (exitErr.ExitCode() == 1 || exitErr.ExitCode() == 128) {
			return errSeedIncompatible
		}
		return errSeedAncestry
	}
	if !samePromptPin(p.PromptPin, pin) {
		return xerrors.Wrap(errSeedPinChanged,
			fmt.Sprintf("run %d の seed は pin %s、現在の pin は %s", p.RunID, describePromptPin(p.PromptPin), describePromptPin(pin)))
	}
	return nil
}

func seedFallback(err error, allowColdStart bool) (string, bool) {
	switch {
	case xerrors.Is(err, errNoArtifact):
		return "有効な seed 成果物がありません。利用できる Git 追跡データか構造生成から開始します。", true
	case xerrors.Is(err, errSeedPinChanged):
		return err.Error() + "\n旧 pin の seed は引き継がず、構造生成から開始します。" +
			"意味情報は新しい pin の Graphify Extract が再構築するまで未収録です。", true
	case xerrors.Is(err, errArtifactRunLimit) && allowColdStart:
		return "照会した範囲に有効な seed 成果物がありません。手動実行のため構造生成から開始します。", true
	default:
		return "", false
	}
}

func copySeed(source, destination string) error {
	files, err := semanticFiles(source)
	if err != nil {
		return err
	}
	files = append(files, graphArtifactFile, manifestArtifactFile)
	for _, name := range files {
		if err := copyBundleFile(filepath.Join(source, name), filepath.Join(destination, name)); err != nil {
			return err
		}
	}
	return nil
}

func describeCommit(commit *string) string {
	if commit == nil {
		return "未確認または未収録"
	}
	return *commit
}

func samePromptPin(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func describePromptPin(pin *string) string {
	if pin == nil {
		return "なし"
	}
	return *pin
}

func commandOutput(name string, args ...string) (string, error) {
	ctx := context.Background()
	var command *exec.Cmd
	switch name {
	case "git":
		command = exec.CommandContext(ctx, "git", args...) //nolint:gosec // Git の操作と引数は呼び出し元で組み立て、シェルには渡しません。
	case "gh":
		command = exec.CommandContext(ctx, "gh", args...) //nolint:gosec // gh の読み取り操作とリポジトリ・ref は呼び出し元で検査します。
	case "graphify":
		command = exec.CommandContext(ctx, "graphify", args...) //nolint:gosec // 引数は呼び出し元の固定値だけで、シェルには渡しません。
	default:
		return "", errShareCommand
	}
	output, err := command.Output()
	var exitErr *exec.ExitError
	if xerrors.As(err, &exitErr) {
		return string(exitErr.Stderr), err
	}
	return string(output), err
}

func buildProvenance(env func(string) string, run commandRunner, source bundleSource) (shareProvenance, error) {
	runID, runErr := strconv.ParseInt(env("GITHUB_RUN_ID"), 10, 64)
	attempt, attemptErr := strconv.Atoi(env("GITHUB_RUN_ATTEMPT"))
	workflowRef, _, _ := strings.Cut(env("GITHUB_WORKFLOW_REF"), "@")
	p := shareProvenance{
		Version: provenanceVersion, Repository: env("GITHUB_REPOSITORY"), Branch: env("GITHUB_REF_NAME"),
		Workflow: filepath.Base(workflowRef),
		RunID:    runID, RunAttempt: attempt, SourceCommit: env("GITHUB_SHA"),
		GeneratedAt: source.now.UTC().Format(generatedAtForm),
	}
	if runErr != nil || attemptErr != nil || runID <= 0 || attempt <= 0 ||
		p.Repository == "" || p.Branch == "" || !commitPattern.MatchString(p.SourceCommit) ||
		(p.Workflow != "graphify-sync.yaml" && p.Workflow != "graphify-extract.yaml") {
		return p, errBundleSource
	}
	head, err := run("git", "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != p.SourceCommit {
		return p, xerrors.Wrap(errBundleSource, "checkout HEAD と Actions SHA が一致しません")
	}

	graph, err := readShareFile(source.graphDir, graphArtifactFile)
	if err != nil {
		return p, xerrors.Wrap(err, "graph.json を読み込めません")
	}
	var info struct {
		BuiltAtCommit string `json:"built_at_commit"` //nolint:tagliatelle // Graphify が生成する外部 JSON のキーです。
	}
	if json.Unmarshal(graph, &info) != nil || !commitPattern.MatchString(info.BuiltAtCommit) {
		return p, errGraphCommit
	}
	p.GraphCommit = info.BuiltAtCommit

	p.GraphifyVersion, err = graphifyVersion(run, source.lockPath)
	if err != nil {
		return p, err
	}
	p.PromptPin, err = readPromptPin(source.pinPath)
	if err != nil {
		return p, err
	}

	err = applySemanticProvenance(&p, env("GRAPHIFY_SEMANTIC_UPDATED") == "true", run, source.graphDir, source.seedDir)
	return p, err
}

func graphifyVersion(run commandRunner, lockPath string) (string, error) {
	lock, err := readShareFile(filepath.Dir(lockPath), filepath.Base(lockPath))
	if err != nil {
		return "", xerrors.Wrap(err, "Graphify の lock を読み込めません")
	}
	match := lockedVersion.FindSubmatch(lock)
	if match == nil {
		return "", xerrors.Wrap(errGraphifyVersion, lockPath+" に版の固定がありません")
	}
	locked := string(match[1])
	out, err := run("graphify", "--version")
	if err != nil {
		return "", xerrors.Wrap(errGraphifyVersion, fmt.Sprintf("graphify --version を実行できません: %v: %s", err, strings.TrimSpace(out)))
	}
	installed, found := strings.CutPrefix(strings.TrimSpace(out), "graphify ")
	if !found || installed != locked {
		return "", xerrors.Wrap(errGraphifyVersion, fmt.Sprintf("実物は %q、lock は %q", strings.TrimSpace(out), locked))
	}
	return locked, nil
}

func readPromptPin(path string) (*string, error) {
	var pin *string
	data, err := readShareFile(filepath.Dir(path), filepath.Base(path))
	switch {
	case err == nil:
		match := pinPattern.FindSubmatch(data)
		if match == nil {
			return nil, errPromptPin
		}
		value := string(match[1])
		pin = &value
	case !xerrors.Is(err, fs.ErrNotExist):
		return nil, xerrors.Wrap(err, "抽出仕様の pin を読み込めません")
	}
	return pin, nil
}

func applySemanticProvenance(p *shareProvenance, updated bool, run commandRunner, source, seed string) error {
	if p.PromptPin == nil {
		files, err := semanticFiles(source)
		if err == nil && len(files) > 0 {
			return errPromptPinMissing
		}
		return err
	}
	if updated && p.Workflow == "graphify-extract.yaml" {
		p.SemanticCommit, p.SemanticDiffBaseCommit = &p.SourceCommit, &p.SourceCommit
		return nil
	}

	data, err := readShareFile(seed, provenanceArtifactFile)
	if err == nil {
		var previous shareProvenance
		if json.Unmarshal(data, &previous) != nil || !samePromptPin(previous.PromptPin, p.PromptPin) {
			return errSeedPrompt
		}
		p.SemanticCommit, p.SemanticDiffBaseCommit = previous.SemanticCommit, previous.SemanticDiffBaseCommit
		return nil
	}
	if !xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(err, "seed の生成元を読み込めません")
	}

	files, err := semanticFiles(source)
	if err != nil || len(files) == 0 {
		return err
	}
	path := filepath.ToSlash(filepath.Join(source, semanticCache))
	tracked, err := run("git", "ls-files", "--", path)
	if err != nil {
		return xerrors.Wrap(err, "旧 Graphify キャッシュの追跡状況を取得できません")
	}
	if strings.TrimSpace(tracked) == "" {
		return nil
	}
	legacy, err := run("git", "log", "-1", "--diff-filter=AM", "--format=%H", "--", path)
	base := strings.TrimSpace(legacy)
	if err == nil && commitPattern.MatchString(base) {
		p.SemanticDiffBaseCommit = &base
	}
	return nil
}

func semanticFiles(source string) ([]string, error) {
	cache := filepath.Join(source, semanticCache)
	var files []string
	err := filepath.WalkDir(cache, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return errUnsafeBundleFile
		}
		name, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		files = append(files, name)
		return nil
	})
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return files, err
}

func writeBundles(source, destination string, p shareProvenance) error {
	provenance, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	files, err := semanticFiles(source)
	if err != nil {
		return err
	}
	consumer := []string{graphArtifactFile, metadataArtifactFile}
	seed := append([]string{graphArtifactFile, metadataArtifactFile, manifestArtifactFile}, files...)
	for _, bundle := range []struct {
		name  string
		files []string
	}{{userGraphArtifact, consumer}, {seedGraphArtifact, seed}} {
		dir := filepath.Join(destination, bundle.name)
		for _, file := range bundle.files {
			if err := copyBundleFile(filepath.Join(source, file), filepath.Join(dir, file)); err != nil {
				return err
			}
		}
		if err := writeShareFile(dir, provenanceArtifactFile, provenance); err != nil {
			return err
		}
	}
	return nil
}

func copyBundleFile(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errUnsafeBundleFile
	}
	data, err := readShareFile(filepath.Dir(source), filepath.Base(source))
	if err != nil {
		return err
	}
	dir := filepath.Dir(destination)
	if err := os.MkdirAll(dir, shareDirMode); err != nil {
		return err
	}
	return writeShareFile(dir, filepath.Base(destination), data)
}

func readShareFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(name)
}

func writeShareFile(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.WriteFile(name, data, shareFileMode)
}
