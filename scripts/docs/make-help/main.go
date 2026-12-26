// Package main は、.makefiles/ 配下の宣言から `make help` の一覧を組み立てて出力するツール。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const makefilesDir = ".makefiles"

var errNoMakefiles = xerrors.New("no .mk files found")

func main() {
	log.SetFlags(0)

	if err := run(os.DirFS("."), os.Stdout, os.Stderr); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(repo fs.FS, stdout, stderr io.Writer) error {
	sources, err := collectMakefiles(repo)
	if err != nil {
		return err
	}

	out := renderHelp(sources)

	if _, err := fmt.Fprintln(stdout, strings.Join(out.lines, "\n")); err != nil {
		return xerrors.Wrap(err, "failed to write help")
	}

	for _, entry := range out.undocumented {
		if _, err := fmt.Fprintf(stderr, "⚠️  %s — 説明コメント(## ...)が無いため一覧から除外しました\n", entry); err != nil {
			return xerrors.Wrap(err, "failed to write warning")
		}
	}

	return nil
}

func collectMakefiles(repo fs.FS) ([]makefileSource, error) {
	var sources []makefileSource

	err := fs.WalkDir(repo, makefilesDir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !entry.Type().IsRegular() || !isMakefileSource(path.Base(name)) {
			return nil
		}

		content, err := fs.ReadFile(repo, name)
		if err != nil {
			return err
		}

		sources = append(sources, makefileSource{path: name, content: string(content)})

		return nil
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read "+makefilesDir)
	}

	if len(sources) == 0 {
		return nil, xerrors.Wrap(errNoMakefiles, makefilesDir)
	}

	slices.SortFunc(sources, func(a, b makefileSource) int { return strings.Compare(a.path, b.path) })

	return sources, nil
}
