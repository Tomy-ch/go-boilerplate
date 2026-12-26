// Package atomicwrite は、ファイルを途中の状態を見せずに書き換えます。
package atomicwrite

import (
	"io/fs"
	"os"
	"path/filepath"

	"go-boilerplate/pkg/xerrors"
)

// File は、file の内容を content に置き換え、権限を perm にします。途中で落ちても、file には前の内容か新しい内容の
// どちらかが残りますが、同じディレクトリに一時ファイルが残ることがあります。file がシンボリックリンクなら、
// リンク先ではなくリンクそのものを置き換えます。
func File(file string, content []byte, perm fs.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*.tmp")
	if err != nil {
		return xerrors.Wrap(err, "一時ファイルを作れません")
	}

	_, err = temporary.Write(content)
	err = xerrors.Join(err, temporary.Chmod(perm), temporary.Sync(), temporary.Close())

	if err == nil {
		err = os.Rename(temporary.Name(), file)
	}

	if err != nil {
		return xerrors.Join(xerrors.Wrap(err, "ファイルを置き換えられません"), os.Remove(temporary.Name()))
	}

	return nil
}
