package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/markertree"
)

const (
	marker       = "sample-api"
	setupDir     = "scripts/setup"
	sharedDir    = "lib"
	verifierName = "verify-sample-removal"
	snapshotFile = setupDir + "/.sample-removal-snapshot.json"
	snapshotPerm = 0o600
)

// 生成物は、印を落としても作り直すと戻る。
var excludedPaths = []string{
	"docs/portal/guides",
	"docs/coverage",
	"docs/db-schema",
	"docs/godoc",
	"graphify-out",
	"tmp",
}

type sampleDomain struct {
	name        string
	description string
	residues    []string
	paths       []string
}

// snapshot は、検証の道具へ渡す撤去の記録。
type snapshot struct {
	RegisteredPaths []string      `json:"registeredPaths"`
	Residues        []string      `json:"residues"`
	Renumbered      []renumbering `json:"renumbered,omitempty"`
	BaseCommit      string        `json:"baseCommit"`
	MissingBefore   []string      `json:"missingBefore,omitempty"` // 撤去を始める前から無かったパス
	AddedBefore     []string      `json:"addedBefore,omitempty"`   // 撤去を始める前にステージ済みだった、commit に無いパス
}

func registeredPaths() []string {
	var paths []string

	for _, domain := range sampleDomains {
		paths = append(paths, domain.paths...)
	}

	return paths
}

func residueWords() []string {
	var words []string

	for _, domain := range sampleDomains {
		words = append(words, domain.residues...)
	}

	return words
}

func stripFiles(root string, dryRun bool) ([]markertree.File, error) {
	return markertree.Strip(root, marker, isScanTarget, dryRun)
}

// isScanTarget は、rel の印を落とすかを返す。丸ごと消すものは、dry-run でも本番と同じ結果になるように外す。
func isScanTarget(rel string) bool {
	return !slices.ContainsFunc(slices.Concat(excludedPaths, markerLiteralFiles, registeredPaths()), func(excluded string) bool {
		return rel == excluded || strings.HasPrefix(rel, excluded+"/")
	})
}

// writeSnapshot は、消したパスと、番号を詰めたマイグレーションと、撤去の前の Git の状態を書き残す。撤去の宣言はこの道具と一緒に消えるので、後の検証はこれだけを読む。
func writeSnapshot(root string, record snapshot) error {
	var content bytes.Buffer

	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(record); err != nil {
		return xerrors.Wrap(err, "撤去の記録を JSON にできません")
	}

	name := filepath.Join(root, filepath.FromSlash(snapshotFile))

	// 先に消して、前の記録がリンクでもリンク先を書き換えないようにする。
	if err := os.Remove(name); err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(err, "撤去の記録を書き込めません")
	}

	return xerrors.Wrap(os.WriteFile(name, content.Bytes(), snapshotPerm), "撤去の記録を書き込めません")
}

func removeEmptyDirectories(root string, deleted []string) []string {
	var removed []string

	for _, rel := range ancestors(deleted) {
		name := filepath.Join(root, filepath.FromSlash(rel))

		if info, err := os.Lstat(name); err != nil || !info.IsDir() {
			continue
		}

		// 空でないディレクトリは消えない。末尾の区切りは、確かめた後にファイルへ替わったものを消さないため。
		if os.Remove(name+string(filepath.Separator)) == nil {
			removed = append(removed, rel)
		}
	}

	return removed
}

func ancestors(rels []string) []string {
	var found []string

	for _, rel := range rels {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if !slices.Contains(found, dir) {
				found = append(found, dir)
			}
		}
	}

	slices.SortStableFunc(found, func(a, b string) int {
		return cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/"))
	})

	return found
}

func unusedSharedPaths(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(setupDir)))
	if err != nil {
		return nil, xerrors.Wrap(err, setupDir+" を読めません")
	}

	for _, entry := range entries {
		if entry.IsDir() && !slices.Contains([]string{sharedDir, toolName, verifierName}, entry.Name()) {
			return nil, nil
		}
	}

	return []string{setupDir + "/" + sharedDir}, nil
}
