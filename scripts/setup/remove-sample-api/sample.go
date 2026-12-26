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
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markers"
)

const (
	marker       = "sample-api"
	setupDir     = "scripts/setup"
	sharedDir    = "lib"
	verifierName = "verify-sample-removal"
	snapshotFile = setupDir + "/.sample-removal-snapshot.json"
	snapshotPerm = 0o600
)

var (
	excludedDirectories = []string{".git", "node_modules", "vendor"}

	// 生成物は、印を落としても作り直すと戻る。
	excludedPaths = []string{
		"docs/portal/guides",
		"docs/coverage",
		"docs/db-schema",
		"docs/godoc",
		"graphify-out",
		"tmp",
	}
)

type strippedFile struct {
	rel     string
	removed int
}

func registeredPaths() []string {
	var paths []string

	for _, domain := range sampleDomains {
		paths = append(paths, domain.paths...)
	}

	return paths
}

func stripFiles(root string, dryRun bool) ([]strippedFile, error) {
	targets, err := files.List(root, func(rel string) bool {
		return slices.Contains(excludedDirectories, path.Base(rel))
	}, isScanTarget)
	if err != nil {
		return nil, err
	}

	var stripped []strippedFile

	for _, rel := range targets {
		removed := 0

		changed, err := files.Update(root, rel, func(content string) (string, error) {
			result, err := markers.Strip(content, marker)
			removed = result.Removed

			return result.Content, err
		}, dryRun)
		if err != nil {
			return nil, err
		}

		if changed {
			stripped = append(stripped, strippedFile{rel: rel, removed: removed})
		}
	}

	return stripped, nil
}

// isScanTarget は、rel の印を落とすかを返す。丸ごと消すものは、dry-run でも本番と同じ結果になるように外す。
func isScanTarget(rel string) bool {
	return !slices.ContainsFunc(slices.Concat(excludedPaths, markerLiteralFiles, registeredPaths()), func(excluded string) bool {
		return rel == excluded || strings.HasPrefix(rel, excluded+"/")
	})
}

// writeSnapshot は、消したパスを書き残す。撤去の宣言はこの道具と一緒に消えるので、後の検証はこれだけを読む。
func writeSnapshot(root string, paths []string) error {
	var content bytes.Buffer

	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(map[string][]string{"registeredPaths": paths}); err != nil {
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
