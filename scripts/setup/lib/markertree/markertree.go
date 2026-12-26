// Package markertree は、リポジトリの木から撤去の印を落とす。
package markertree

import (
	"path"
	"slices"

	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markers"
)

var excludedDirectories = []string{".git", "node_modules", "vendor"}

// File は、印を落としたファイル。Path は root からの相対パス、Removed は取り除いた行数。
type File struct {
	Path    string
	Removed int
}

// Strip は、root の下で include が真を返すファイルから marker の印を落とし、変わったファイルを返す。
// 依存パッケージと git の置き場には降りない。dryRun では、書かずに同じ一覧を返す。
func Strip(root, marker string, include func(rel string) bool, dryRun bool) ([]File, error) {
	targets, err := files.List(root, func(rel string) bool {
		return slices.Contains(excludedDirectories, path.Base(rel))
	}, include)
	if err != nil {
		return nil, err
	}

	var stripped []File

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
			stripped = append(stripped, File{Path: rel, Removed: removed})
		}
	}

	return stripped, nil
}
