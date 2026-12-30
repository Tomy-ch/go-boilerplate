// Dao-gen は、migration を流した DB から、アプリが使う GORM Gen の model と DAO を逆生成します。
package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/generator"
	"go-boilerplate/pkg/xerrors"
)

const (
	outDir = "internal/infrastructure/rdb/dao/gen"

	dirPerm  = 0o750
	filePerm = 0o600
)

// 原因には設定の値が入り得るため、含めません。
var errConfig = xerrors.New("failed to load database config")

func main() {
	os.Exit(run(os.Stderr, outDir, config.SetUpConfig, generator.Run))
}

func run(
	stderr io.Writer, outDir string,
	load func() (config.Config, error), generate func(config.DatabaseConfig, string) error,
) int {
	cfg, err := load()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, errConfig)
		return 1
	}
	err = rebuild(outDir, func(dir string) error { return generate(config.NewDatabaseConfig(cfg), dir) })
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// rebuild は、generate がすべて書き終えてから、outDir を丸ごと入れ替えます。GORM Gen は書けないと panic し、
// 並行して書いているファイルを待たないため、outDir に直接書かせると、途中の失敗から元に戻せません。
func rebuild(outDir string, generate func(dir string) error) error {
	parent := filepath.Dir(outDir)
	if err := os.MkdirAll(parent, dirPerm); err != nil {
		return xerrors.Wrap(err, "failed to create the output parent")
	}
	work, err := os.MkdirTemp(parent, "tmp-")
	if err != nil {
		return xerrors.Wrap(err, "failed to create a work directory")
	}
	defer func() { _ = os.RemoveAll(work) }()

	next := filepath.Join(work, filepath.Base(outDir))
	if err := generate(next); err != nil {
		return err
	}
	if err := moveImports(next, filepath.Base(work)); err != nil {
		return err
	}
	return swap(outDir, next, work+"-old")
}

// moveImports は、dir の生成物の import から、work のディレクトリを除きます。
// work の名前は乱数を含み、生成物の import のほかには現れません。
func moveImports(dir, work string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return xerrors.Wrap(err, "failed to open the generated files")
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return xerrors.Wrap(err, "failed to list the generated files")
		}
		if entry.IsDir() {
			return nil
		}
		content, err := root.ReadFile(path)
		if err != nil {
			return xerrors.Wrap(err, "failed to read a generated file")
		}
		if err := root.WriteFile(path, bytes.ReplaceAll(content, []byte("/"+work+"/"), []byte("/")), filePerm); err != nil {
			return xerrors.Wrap(err, "failed to write a generated file")
		}
		return nil
	})
}

// swap は、next を outDir に置きます。置けなければ、old へ退避した前の outDir を戻そうとします。
func swap(outDir, next, old string) error {
	err := os.Rename(outDir, old)
	existed := err == nil
	if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(err, "failed to move the previous output")
	}
	if err := os.Rename(next, outDir); err != nil {
		err = xerrors.Wrap(err, "failed to put the new output")
		if existed {
			err = xerrors.Join(err, os.Rename(old, outDir))
		}
		return err
	}
	if err := os.RemoveAll(old); err != nil {
		return xerrors.Wrap(err, "the new output is in place, but the previous one remains in "+old)
	}
	return nil
}
