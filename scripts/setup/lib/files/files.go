// Package files は、初期設定の道具がリポジトリのファイルを列挙し、その場で書き換える処理を持つ。
package files

import (
	"io/fs"
	"os"
	"path/filepath"

	"go-boilerplate/pkg/xerrors"
)

const filePerm = 0o600

// ErrOutsideRoot は、消す対象がルート自身かルートの外を指すことを表す。
var ErrOutsideRoot = xerrors.New("消す対象がリポジトリの中を指していません")

// List は、root 配下の通常のファイルを、root からの相対パス（区切りは `/`）で返す。並びは
// ディレクトリごとの名前のバイト順。skipDir が真を返すディレクトリには降りない。
// シンボリックリンクは返さず、たどらない。
func List(root string, skipDir, include func(rel string) bool) ([]string, error) {
	var found []string

	err := fs.WalkDir(os.DirFS(root), ".", func(rel string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			if rel != "." && skipDir(rel) {
				return fs.SkipDir
			}
		case entry.Type().IsRegular() && include(rel):
			found = append(found, rel)
		}

		return nil
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "ファイルを列挙できません")
	}

	return found, nil
}

// Update は、root からの相対パス rel の本文を transform の結果で上書きし、変わったかを返す。
// ファイルが無ければ何もしない。dryRun では、書き込めることだけを確かめて書かない。
func Update(root, rel string, transform func(content string) (string, error), dryRun bool) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))

	original, err := os.ReadFile(path) //nolint:gosec // 道具が宣言したリポジトリ内のパス
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, xerrors.Wrap(err, rel+" を読めません")
	}

	updated, err := transform(string(original))
	if err != nil {
		return false, xerrors.Wrap(err, rel+" を書き換えられません")
	}

	if updated == string(original) {
		return false, nil
	}

	if dryRun {
		return true, EnsureWritable(path)
	}

	if err := Overwrite(path, updated); err != nil {
		return false, err
	}

	return true, nil
}

// EnsureWritable は、既に在るファイルを、中身を変えずに書き込みで開けることを確かめる。
func EnsureWritable(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // 道具が宣言したリポジトリ内のパス
	if err != nil {
		return xerrors.Wrap(err, "ファイルを書き込みで開けません")
	}

	return xerrors.Wrap(file.Close(), "ファイルを閉じられません")
}

// Overwrite は、既に在るファイルの中身をその場で入れ替える。権限と inode は変わらない。
func Overwrite(path, content string) error {
	if err := os.WriteFile(path, []byte(content), filePerm); err != nil {
		return xerrors.Wrap(err, "ファイルを書き込めません")
	}

	return nil
}

// Remove は、root からの相対パス rels のうち在るものを、ディレクトリなら中身ごと消し、消したパスを返す。
// ルート自身かルートの外を指すものが 1 つでもあれば、何も消さずに失敗する。dryRun では消さずに、消すパスを返す。
func Remove(root string, rels []string, dryRun bool) ([]string, error) {
	for _, rel := range rels {
		inside, err := isInside(root, rel)
		if err != nil {
			return nil, xerrors.Wrap(err, rel+" の有無を確かめられません")
		}

		if !inside {
			return nil, xerrors.Wrap(ErrOutsideRoot, rel)
		}
	}

	tree, err := os.OpenRoot(root)
	if err != nil {
		return nil, xerrors.Wrap(err, "ルートを開けません")
	}

	defer func() { _ = tree.Close() }()

	var found []string

	for _, rel := range rels {
		if _, err := tree.Lstat(localPath(rel)); err == nil {
			found = append(found, rel)
		} else if !xerrors.Is(err, fs.ErrNotExist) {
			return nil, xerrors.Wrap(err, rel+" の有無を確かめられません")
		}
	}

	if dryRun {
		return found, nil
	}

	for i, rel := range found {
		if err := tree.RemoveAll(localPath(rel)); err != nil {
			return found[:i], xerrors.Wrap(err, rel+" を消せません")
		}
	}

	return found, nil
}

func localPath(rel string) string {
	return filepath.Clean(filepath.FromSlash(rel))
}

// isInside は、rel の指すものがルートの中に在るかを返す。親のシンボリックリンクは辿り、rel 自身のリンクは辿らない。
func isInside(root, rel string) (bool, error) {
	local := localPath(rel)
	if !filepath.IsLocal(local) || local == "." {
		return false, nil
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false, xerrors.Wrap(err, "ルートを辿れません")
	}

	parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Join(root, local)))
	if xerrors.Is(err, fs.ErrNotExist) {
		return true, nil
	}

	if err != nil {
		return false, xerrors.Wrap(err, "親のディレクトリを辿れません")
	}

	within, err := filepath.Rel(realRoot, parent)

	return err == nil && filepath.IsLocal(within), nil
}
