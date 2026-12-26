// Package reporoot は、checkout の根を探します。
package reporoot

import (
	"io/fs"
	"os"
	"path/filepath"

	"go-boilerplate/pkg/xerrors"
)

// marker は、checkout の根にだけあるものです。linked worktree ではファイル、それ以外ではディレクトリです。
const marker = ".git"

var errNotFound = xerrors.New("リポジトリの根が見つかりません")

// From は、絶対パスの dir から親へたどり、git の checkout の最も近い根を返します。見つからなければ失敗します。
func From(dir string) (string, error) {
	for root := dir; ; root = filepath.Dir(root) {
		_, err := os.Lstat(filepath.Join(root, marker))
		if err == nil {
			return root, nil
		}

		if !xerrors.Is(err, fs.ErrNotExist) {
			return "", xerrors.Wrap(err, "リポジトリの根を探せません")
		}

		if root == filepath.Dir(root) {
			return "", xerrors.Wrap(errNotFound, dir)
		}
	}
}
