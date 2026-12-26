package window

import (
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// errGitCommonDir は、git の共通ディレクトリを絶対パスで得られなかったことを表します。
var errGitCommonDir = xerrors.New("git の共通ディレクトリを確認できません")

// Records は、打刻と送出の状態の置き場です。
type Records struct {
	// Base は、信頼する起点です。
	Base string
	// Dir は、下の置き場をすべて含むディレクトリです。
	Dir      string
	Marks    string
	Attempts string
	Lock     string
	Index    string
}

// GitCommonDir は、git の共通ディレクトリの絶対パスを返します。
func GitCommonDir(git func(args ...string) (string, error)) (string, error) {
	out, err := git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", xerrors.Wrap(err, "git の共通ディレクトリを確認できません")
	}

	// --path-format を知らない古い git は、引数をそのまま出力して成功する。
	dir := strings.TrimSpace(out)
	if !filepath.IsAbs(dir) {
		return "", errGitCommonDir
	}

	return dir, nil
}

// RecordsIn は、共通ディレクトリ commonDir の下の置き場を返します。
func RecordsIn(commonDir string) Records {
	dir := filepath.Join(commonDir, "gbp-closed-loop")

	return Records{
		Base:     commonDir,
		Dir:      dir,
		Marks:    filepath.Join(dir, "marks"),
		Attempts: filepath.Join(dir, "send-attempts"),
		Lock:     filepath.Join(dir, "send.flock"),
		Index:    filepath.Join(dir, "index.json"),
	}
}
