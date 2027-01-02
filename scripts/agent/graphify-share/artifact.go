package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	userGraphArtifact      = "graphify"
	seedGraphArtifact      = "graphify-seed"
	artifactRunLimit       = 100
	provenanceVersion      = 2
	graphArtifactFile      = "graph.json"
	metadataArtifactFile   = "metadata.json"
	provenanceArtifactFile = "provenance.json"
	manifestArtifactFile   = "manifest.json"
)

var (
	artifactWorkflows      = [...]string{"graphify-sync.yaml", "graphify-extract.yaml"}
	artifactPromptPin      = regexp.MustCompile(`^[0-9a-f]{12}$`)
	artifactCacheFile      = regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
	artifactCacheShard     = regexp.MustCompile(`^[0-9a-f]{2}$`)
	artifactVersion        = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+$`)
	errNoArtifact          = xerrors.New("取得できる共有グラフの成果物がありません")
	errArtifactRunLimit    = xerrors.New("直近の成功 run に使える成果物が無く、それより古い run は照会していません")
	errArtifactRunList     = xerrors.New("GitHub Actions の成功 run を照会できません")
	errArtifactRunResponse = xerrors.New("GitHub Actions の run 一覧の形式が不正です")
	errArtifactDownload    = xerrors.New("GitHub Actions の成果物をダウンロードできません")
	errArtifactInvalid     = xerrors.New("共有グラフの成果物の形式または生成元が不正です")
	errArtifactVersion     = xerrors.New("この道具が知らない version の共有グラフです。base を取り込んでください")
	errArtifactDestination = xerrors.New("共有グラフの保存先が空のディレクトリまたは以前の取得先ではありません")
	errArtifactName        = xerrors.New("共有グラフの成果物名が不正です")
	errSeedOwnerMismatch   = xerrors.New("seed の所有者が現在のリポジトリと一致しません")
)

type artifactResult struct {
	RunID      int64
	Provenance shareProvenance
}

type artifactRun struct {
	ID         int64     `json:"databaseId"`
	Attempt    int       `json:"attempt"`
	Conclusion string    `json:"conclusion"`
	Branch     string    `json:"headBranch"`
	Commit     string    `json:"headSha"`
	CreatedAt  time.Time `json:"createdAt"`
	Event      string    `json:"event"`
	Workflow   string    `json:"-"`
}

func fetchArtifact(
	run commandRunner,
	repo, branch, artifactName, destination string,
	compatible func(shareProvenance) error,
	out io.Writer,
) (artifactResult, error) {
	if artifactName != userGraphArtifact && artifactName != seedGraphArtifact {
		return artifactResult{}, errArtifactName
	}
	destination, err := artifactDestination(destination)
	if err != nil {
		return artifactResult{}, err
	}
	lock, err := lockArtifactDestination(destination)
	if err != nil {
		return artifactResult{}, err
	}
	defer func() { _ = lock.Close() }()
	if err := recoverArtifactDirectory(destination); err != nil {
		return artifactResult{}, err
	}
	runs, truncated, err := listArtifactRuns(run, repo, branch)
	if err != nil {
		return artifactResult{}, err
	}

	for _, candidate := range runs {
		result, err := fetchArtifactRun(run, candidate, repo, artifactName, destination, compatible)
		if xerrors.Is(err, errNoArtifact) || xerrors.Is(err, errSeedIncompatible) || xerrors.Is(err, errSeedOwnerMismatch) {
			if _, err := fmt.Fprintf(out, "飛ばした run %d (%s): %s\n", candidate.ID, candidate.Workflow, skipReason(err)); err != nil {
				return artifactResult{}, err
			}
			continue
		}

		return result, err
	}
	if truncated {
		return artifactResult{}, errArtifactRunLimit
	}

	return artifactResult{}, errNoArtifact
}

func skipReason(err error) string {
	if xerrors.Is(err, errNoArtifact) {
		return "成果物が無いか、保存期限を過ぎています"
	}
	return err.Error()
}

func listArtifactRuns(run commandRunner, repo, branch string) ([]artifactRun, bool, error) {
	var candidates []artifactRun
	truncated := false
	for _, workflow := range artifactWorkflows {
		out, err := run("gh", "run", "list", "--repo", repo, "--workflow", workflow, "--branch", branch, "--status", "success",
			"--limit", strconv.Itoa(artifactRunLimit), "--json", "databaseId,attempt,conclusion,headBranch,headSha,createdAt,event")
		if err != nil {
			return nil, false, xerrors.Wrap(errArtifactRunList, workflow)
		}

		var runs []artifactRun
		if err := json.Unmarshal([]byte(out), &runs); err != nil || runs == nil {
			return nil, false, xerrors.Wrap(errArtifactRunResponse, workflow)
		}
		truncated = truncated || len(runs) >= artifactRunLimit
		for _, item := range runs {
			switch item.Event {
			case "push", "workflow_dispatch":
			default:
				continue
			}
			if !validListedArtifactRun(item, branch) {
				return nil, false, xerrors.Wrap(errArtifactRunResponse, workflow)
			}
			item.Workflow = workflow
			candidates = append(candidates, item)
		}
	}
	slices.SortFunc(candidates, func(left, right artifactRun) int {
		if order := right.CreatedAt.Compare(left.CreatedAt); order != 0 {
			return order
		}

		return cmp.Compare(right.ID, left.ID)
	})

	return candidates, truncated, nil
}

func validListedArtifactRun(run artifactRun, branch string) bool {
	return run.Conclusion == "success" && run.Branch == branch && run.ID > 0 && run.Attempt > 0 &&
		!run.CreatedAt.IsZero() && commitPattern.MatchString(run.Commit)
}

func fetchArtifactRun(
	run commandRunner,
	candidate artifactRun,
	repo, artifactName, destination string,
	compatible func(shareProvenance) error,
) (artifactResult, error) {
	staging, err := os.MkdirTemp(filepath.Dir(destination), ".graphify-download-")
	if err != nil {
		return artifactResult{}, xerrors.Wrap(err, "共有グラフの一時保存先を作成")
	}
	defer func() { _ = os.RemoveAll(staging) }()

	runID := strconv.FormatInt(candidate.ID, 10)
	name := artifactName + "-" + strconv.Itoa(candidate.Attempt)
	out, err := run("gh", "run", "download", runID, "--repo", repo, "--name", name, "--dir", staging)
	if err != nil {
		switch strings.TrimSpace(out) {
		case "no valid artifacts found to download", "no artifact matches any of the names or patterns provided":
			return artifactResult{}, errNoArtifact
		default:
			return artifactResult{}, xerrors.Wrap(errArtifactDownload, "run "+runID)
		}
	}

	provenance, err := validateDownloadedArtifact(staging, artifactName, repo, candidate)
	if err != nil {
		return artifactResult{}, xerrors.Wrap(err, "run "+runID)
	}
	if compatible != nil {
		if err := compatible(provenance); err != nil {
			return artifactResult{}, err
		}
	}
	if err := installArtifactDirectory(staging, destination); err != nil {
		return artifactResult{}, err
	}

	return artifactResult{RunID: candidate.ID, Provenance: provenance}, nil
}

func validateDownloadedArtifact(dir, artifactName, repo string, candidate artifactRun) (shareProvenance, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return shareProvenance{}, xerrors.Wrap(err, "取得した成果物のディレクトリを開く")
	}
	defer func() { _ = root.Close() }()

	provenanceInfo, err := root.Lstat(provenanceArtifactFile)
	if err != nil || !provenanceInfo.Mode().IsRegular() {
		return shareProvenance{}, xerrors.Wrap(errArtifactInvalid, provenanceArtifactFile)
	}
	if err := checkProvenanceKeys(root); err != nil {
		return shareProvenance{}, err
	}
	var provenance shareProvenance
	if err := decodeArtifactFile(root, provenanceArtifactFile, &provenance); err != nil {
		return shareProvenance{}, err
	}
	ownerRepo := repo
	if _, remainder, ok := strings.Cut(repo, "/"); ok && strings.Contains(remainder, "/") {
		ownerRepo = remainder
	}
	if !validProvenanceFormat(provenance) || provenance.Branch != candidate.Branch ||
		provenance.RunID != candidate.ID || provenance.RunAttempt != candidate.Attempt || provenance.Workflow != candidate.Workflow ||
		provenance.SourceCommit != candidate.Commit || !commitPattern.MatchString(provenance.GraphCommit) ||
		!validSemanticProvenance(provenance) {
		return shareProvenance{}, xerrors.Wrap(errArtifactInvalid, provenanceArtifactFile)
	}
	if !strings.EqualFold(provenance.Repository, ownerRepo) {
		oldOwner, oldName, hasOwner := strings.Cut(provenance.Repository, "/")
		_, name, _ := strings.Cut(ownerRepo, "/")
		if artifactName == seedGraphArtifact && hasOwner && oldOwner != "" && strings.EqualFold(oldName, name) {
			return shareProvenance{}, errSeedOwnerMismatch
		}
		return shareProvenance{}, xerrors.Wrap(errArtifactInvalid, provenanceArtifactFile)
	}
	if err := validateArtifactFiles(root, artifactName, provenance); err != nil {
		return shareProvenance{}, err
	}
	if err := validateArtifactJSON(root, artifactName, provenance); err != nil {
		return shareProvenance{}, err
	}

	return provenance, nil
}

func checkProvenanceKeys(root *os.Root) error {
	var keys struct {
		Version                int             `json:"version"`
		PromptPin              json.RawMessage `json:"promptPin"`
		SemanticCommit         json.RawMessage `json:"semanticCommit"`
		SemanticDiffBaseCommit json.RawMessage `json:"semanticDiffBaseCommit"`
	}
	if err := decodeArtifactFile(root, provenanceArtifactFile, &keys); err != nil {
		return err
	}
	if keys.Version > provenanceVersion {
		return xerrors.Wrap(errArtifactVersion, "version "+strconv.Itoa(keys.Version))
	}
	if keys.Version == provenanceVersion && (keys.PromptPin == nil || keys.SemanticCommit == nil || keys.SemanticDiffBaseCommit == nil) {
		return xerrors.Wrap(errArtifactInvalid, "意味の層の欄がありません")
	}
	return nil
}

func validProvenanceFormat(p shareProvenance) bool {
	switch p.Version {
	case 1:
		return p.PromptPin != nil && p.GraphifyVersion == "" && p.GeneratedAt == ""
	case provenanceVersion:
		generated, err := time.Parse(generatedAtForm, p.GeneratedAt)
		return err == nil && generated.Format(generatedAtForm) == p.GeneratedAt && artifactVersion.MatchString(p.GraphifyVersion)
	default:
		return false
	}
}

func validSemanticProvenance(p shareProvenance) bool {
	if p.PromptPin == nil {
		return p.SemanticCommit == nil && p.SemanticDiffBaseCommit == nil
	}
	return artifactPromptPin.MatchString(*p.PromptPin) &&
		(p.SemanticCommit == nil || commitPattern.MatchString(*p.SemanticCommit)) &&
		(p.SemanticDiffBaseCommit == nil || commitPattern.MatchString(*p.SemanticDiffBaseCommit))
}

func validateArtifactFiles(root *os.Root, artifactName string, provenance shareProvenance) error {
	required := map[string]bool{
		graphArtifactFile: false, metadataArtifactFile: false, provenanceArtifactFile: false,
	}
	if artifactName == seedGraphArtifact {
		required[manifestArtifactFile] = false
	}
	cacheDir := ""
	if artifactName == seedGraphArtifact && provenance.PromptPin != nil {
		cacheDir = "cache/semantic/p" + *provenance.PromptPin
	}
	containsSemanticCache := false
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		if _, expected := required[name]; expected && entry.Type().IsRegular() {
			required[name] = true

			return nil
		}
		if cacheDir != "" && isSeedCacheEntry(name, cacheDir, entry) {
			containsSemanticCache = containsSemanticCache || !entry.IsDir()

			return nil
		}

		return xerrors.Wrap(errArtifactInvalid, "成果物に共有対象外のファイルがあります")
	})
	if err != nil {
		return xerrors.Wrap(err, "共有対象ファイルを検証")
	}
	if err := requireArtifactFiles(required); err != nil {
		return err
	}
	if artifactName == seedGraphArtifact && provenance.SemanticCommit != nil && !containsSemanticCache {
		return xerrors.Wrap(errArtifactInvalid, "意味抽出元に対応するキャッシュがありません")
	}

	return nil
}

func requireArtifactFiles(required map[string]bool) error {
	for name, present := range required {
		if !present {
			return xerrors.Wrap(errArtifactInvalid, name+" がありません")
		}
	}

	return nil
}

func isSeedCacheEntry(name, cacheDir string, entry fs.DirEntry) bool {
	if entry.IsDir() {
		return name == "cache" || name == "cache/semantic" || name == cacheDir ||
			path.Dir(name) == cacheDir && artifactCacheShard.MatchString(path.Base(name))
	}
	if !entry.Type().IsRegular() || !artifactCacheFile.MatchString(path.Base(name)) {
		return false
	}
	parent := path.Dir(name)
	if parent == cacheDir {
		return true
	}

	return path.Dir(parent) == cacheDir && artifactCacheShard.MatchString(path.Base(parent)) &&
		strings.HasPrefix(path.Base(name), path.Base(parent))
}

func validateArtifactJSON(root *os.Root, artifactName string, provenance shareProvenance) error {
	var graph struct {
		BuiltAtCommit string          `json:"built_at_commit"` //nolint:tagliatelle // Graphify が書くフィールド名。
		Nodes         json.RawMessage `json:"nodes"`
		Links         json.RawMessage `json:"links"`
	}
	if err := decodeArtifactFile(root, graphArtifactFile, &graph); err != nil {
		return err
	}
	if graph.BuiltAtCommit != provenance.GraphCommit || len(graph.Nodes) == 0 || graph.Nodes[0] != '[' ||
		len(graph.Links) == 0 || graph.Links[0] != '[' {
		return xerrors.Wrap(errArtifactInvalid, graphArtifactFile)
	}
	var metadata struct {
		SchemaVersion string `json:"schema_version"` //nolint:tagliatelle // 既存の交換形式。
	}
	if err := decodeArtifactFile(root, metadataArtifactFile, &metadata); err != nil {
		return err
	}
	if metadata.SchemaVersion == "" {
		return xerrors.Wrap(errArtifactInvalid, metadataArtifactFile)
	}
	if artifactName == seedGraphArtifact {
		var manifest map[string]json.RawMessage
		if err := decodeArtifactFile(root, manifestArtifactFile, &manifest); err != nil {
			return err
		}
		if manifest == nil {
			return xerrors.Wrap(errArtifactInvalid, manifestArtifactFile)
		}
	}

	return nil
}

func decodeArtifactFile(root *os.Root, name string, value any) error {
	raw, err := root.ReadFile(name)
	if err != nil {
		return xerrors.Wrap(errArtifactInvalid, name+" を読み込めません")
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return xerrors.Wrap(errArtifactInvalid, name+" を解釈できません")
	}

	return nil
}

func artifactDestination(destination string) (string, error) {
	destination = filepath.Clean(destination)
	if destination == "." || destination == ".." || filepath.Dir(destination) == destination {
		return "", errArtifactDestination
	}
	if err := os.MkdirAll(filepath.Dir(destination), shareDirMode); err != nil {
		return "", xerrors.Wrap(err, "共有グラフの保存先の親ディレクトリを作成")
	}

	return destination, nil
}

func lockArtifactDestination(destination string) (*os.File, error) {
	// os.Root は O_NOFOLLOW を渡しても root 内のリンクを辿るため、os.OpenFile で開く。
	lock, err := os.OpenFile(destination+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, shareFileMode) //nolint:gosec // 開発者が指定した保存先の隣に置くロック。
	if err != nil {
		return nil, xerrors.Wrap(err, "共有グラフのロックを開く")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, xerrors.Wrap(err, "共有グラフの他の取得処理が実行中です")
	}
	return lock, nil
}

func recoverArtifactDirectory(destination string) error {
	previous := destination + ".previous"
	info, err := os.Lstat(previous)
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return xerrors.Wrap(err, "共有グラフの退避先を確認")
	}
	if !info.IsDir() {
		return errArtifactDestination
	}
	marker, err := os.Lstat(filepath.Join(previous, provenanceArtifactFile))
	if err != nil || !marker.Mode().IsRegular() {
		return errArtifactDestination
	}
	_, err = os.Lstat(destination)
	if xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(os.Rename(previous, destination), "中断された共有グラフの交換を復元")
	}
	if err != nil {
		return xerrors.Wrap(err, "共有グラフの保存先を確認")
	}
	return xerrors.Wrap(os.RemoveAll(previous), "交換済みの共有グラフの退避先を整理")
}

func installArtifactDirectory(staging, destination string) error {
	info, err := os.Lstat(destination)
	if xerrors.Is(err, os.ErrNotExist) {
		return xerrors.Wrap(os.Rename(staging, destination), "検証済みの共有グラフを設置")
	}
	if err != nil {
		return xerrors.Wrap(err, "共有グラフの保存先を確認")
	}
	if !info.IsDir() {
		return errArtifactDestination
	}
	entries, err := os.ReadDir(destination)
	if err != nil {
		return xerrors.Wrap(err, "共有グラフの保存先を読む")
	}
	if len(entries) == 0 {
		if err := os.Remove(destination); err != nil {
			return xerrors.Wrap(err, "空の保存先を置き換え")
		}
		return xerrors.Wrap(os.Rename(staging, destination), "空の保存先に検証済みの共有グラフを設置")
	}
	if !slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return entry.Name() == provenanceArtifactFile && entry.Type().IsRegular()
	}) {
		return errArtifactDestination
	}

	return replaceArtifactDirectory(staging, destination)
}

func replaceArtifactDirectory(staging, destination string) error {
	previous := destination + ".previous"
	if err := os.Rename(destination, previous); err != nil {
		return xerrors.Wrap(err, "取得済みの共有グラフを退避")
	}
	if err := os.Rename(staging, destination); err != nil {
		if restoreErr := os.Rename(previous, destination); restoreErr != nil {
			return xerrors.Join(err, xerrors.Wrap(restoreErr, "共有グラフを復元できません。退避先は "+previous))
		}
		return xerrors.Wrap(err, "検証済みの共有グラフを設置")
	}

	_ = os.RemoveAll(previous)
	return nil
}
