// Package moduletarget は、モジュール名の置換の対象になるファイルを決める。
//
// 置換する道具と、置換の残りを確かめる道具が同じ判定を使う。
package moduletarget

import (
	"path"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/files"
)

const (
	setupDir = "scripts/setup/"
)

var (
	extensions = []string{
		".go", ".yaml", ".yml", ".mod", ".md", ".js", ".json", ".cjs", ".mjs", ".html", ".mk", ".sh", ".ts",
	}
	// 作り直しに DB が要り、置換の直後には作り直せないもの。
	gormDAODirs = []string{"internal/infrastructure/rdb/gormpoc/gen/", "internal/infrastructure/rdb/dao/gen/"}

	excludedDirectories = []string{"vendor", "tmp", "node_modules", ".git"}
	generatedSuffixes   = []string{".gen.go", ".sql.go", "_mock.go", "/openapi.gen.yaml"}

	// 模擬の認証サーバの `aud` と対になる `AUTH_AUDIENCE` を持つもの。デプロイ先の env は利用者が書く。
	pairedEnvs = []string{"env/.env", "env/.env.dast"}
	// `origin` がこのリポジトリであることを確かめてからマージする。名前だけ変えると確かめる相手が変わる。
	mergeGuard = ".codex/scripts/gh-pr-merge.sh"
)

// List は、root 配下の置換の対象を、root からの相対パスで返す。
func List(root string) ([]string, error) {
	return files.List(root, func(rel string) bool {
		return slices.Contains(excludedDirectories, path.Base(rel))
	}, Is)
}

// Is は、ルートからの相対パス rel が置換の対象かを返す。
//
// 生成物は置換の後に作り直すので、GORM の DAO を除いて外す。`scripts/setup/` は旧名を説明する文と引数の例を持つので外すが、
// Go だけは、import が古いままだと残った道具がコンパイルできなくなるので対象にする。
func Is(rel string) bool {
	base := path.Base(rel)

	switch {
	case strings.HasPrefix(rel, "docs/"), rel == mergeGuard, isGenerated(rel):
		return false
	case strings.HasPrefix(rel, setupDir):
		return path.Ext(base) == ".go"
	case slices.Contains(pairedEnvs, rel), base == "Dockerfile":
		return true
	default:
		return slices.Contains(extensions, path.Ext(base)) && path.Ext(base) != base
	}
}

func isGenerated(rel string) bool {
	if slices.ContainsFunc(gormDAODirs, func(dir string) bool { return strings.HasPrefix(rel, dir) }) {
		return false
	}
	base := path.Base(rel)

	return strings.HasPrefix(base, "mock_") && strings.HasSuffix(base, ".go") ||
		slices.ContainsFunc(generatedSuffixes, func(suffix string) bool { return strings.HasSuffix(rel, suffix) })
}
