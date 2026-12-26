// Package reporoot は、checkout の根を探します。
package reporoot

import (
	"io/fs"
	"os"
	"path/filepath"

	"go-boilerplate/pkg/xerrors"
)

// marker は、根にだけ置かれるファイルです。
const marker = "go.mod"

var errNotFound = xerrors.New("リポジトリの根が見つかりません")

// From は、絶対パスの dir から親へたどり、go.mod のある最も近いディレクトリを返します。見つからなければ失敗します。
func From(dir string) (string, error) {
	for root := dir; ; root = filepath.Dir(root) {
		info, err := os.Stat(filepath.Join(root, marker))
		if err == nil && info.Mode().IsRegular() {
			return root, nil
		}

		if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
			return "", xerrors.Wrap(err, "リポジトリの根を探せません")
		}

		if root == filepath.Dir(root) {
			return "", xerrors.Wrap(errNotFound, dir)
		}
	}
}
