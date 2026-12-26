// Package markerbaseline は、撤去の印の分布を数え、固定した基準値を読み書きする。
//
// 照合する側（scripts/lint/marker-baseline）は先に消えることがあるので、後から走る撤去の道具も
// 使うこの処理は、照合する側に置かない。
package markerbaseline

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/space"
)

// File は、基準値のファイルの、リポジトリのルートからの相対パス。
const File = "scripts/lint/marker-baseline/baseline.json"

const filePerm = 0o600

// ErrShape は、基準値が「パス → 1 以上の行数」の形をしていないことを表す。
var ErrShape = xerrors.New("基準値が「パス → 1 以上の行数」の形をしていません")

var markerLine = regexp.MustCompile(`(?://|#|%%|<!--)` + space.Class +
	`*(?:boilerplate-only|sample-api|doc-pair|lang-choice):(?:begin|end|line|replace-begin|replace-with|replace-end)\b`)

var excludedDirectories = []string{".git", "node_modules", "vendor"}

var excludedPrefixes = []string{
	"docs/portal/guides/",
	"docs/coverage/",
	"docs/db-schema/",
	"docs/godoc/",
	"graphify-out/",
	"tmp/",
}

// Baseline は、ファイルごとの印の行数。印の無いファイルは項目を持たない。
type Baseline map[string]int

// CountLines は、content のうち撤去の印を持つ行の数を返す。
func CountLines(content string) int {
	count := 0

	for line := range strings.SplitSeq(content, "\n") {
		if markerLine.MatchString(line) {
			count++
		}
	}

	return count
}

// IsTarget は、ルートからの相対パス rel が数える対象かを返す。生成物は対象にしない。
func IsTarget(rel string) bool {
	normalized := strings.ReplaceAll(rel, `\`, "/")

	return !slices.ContainsFunc(excludedPrefixes, func(prefix string) bool {
		return strings.HasPrefix(normalized, prefix)
	})
}

// Scan は、root 配下の印の分布を返す。読めないファイルがあれば、数え漏らさずに失敗する。
func Scan(root string) (Baseline, error) {
	skipDir := func(rel string) bool {
		return slices.Contains(excludedDirectories, path.Base(rel)) || !IsTarget(rel+"/")
	}

	targets, err := files.List(root, skipDir, IsTarget)
	if err != nil {
		return nil, err
	}

	found := Baseline{}

	for _, rel := range targets {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // 走査で見つけたリポジトリ内のファイル
		if err != nil {
			return nil, xerrors.Wrap(err, rel+" を読めません")
		}

		if count := CountLines(string(content)); count > 0 {
			found[rel] = count
		}
	}

	return found, nil
}

// Read は、name の基準値を読む。ファイルが無いときの誤りは fs.ErrNotExist で見分けられる。
func Read(name string) (Baseline, error) {
	content, err := os.ReadFile(name) //nolint:gosec // 呼び出し元が渡す基準値のパス
	if err != nil {
		return nil, xerrors.Wrap(err, "基準値を読めません")
	}

	var raw any
	if err := json.Unmarshal(content, &raw); err != nil {
		return nil, xerrors.Wrap(err, name+" を JSON として読めません")
	}

	var baseline Baseline
	if err := json.Unmarshal(content, &baseline); err != nil || baseline == nil {
		return nil, xerrors.Wrap(ErrShape, name)
	}

	for _, count := range baseline {
		if count < 1 {
			return nil, xerrors.Wrap(ErrShape, name)
		}
	}

	return baseline, nil
}

// Write は、baseline をパスのバイト順で name に書き出す。
func Write(name string, baseline Baseline) error {
	var content bytes.Buffer

	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(baseline); err != nil {
		return xerrors.Wrap(err, "基準値を JSON にできません")
	}

	if err := os.WriteFile(name, content.Bytes(), filePerm); err != nil {
		return xerrors.Wrap(err, "基準値を書き込めません")
	}

	return nil
}
