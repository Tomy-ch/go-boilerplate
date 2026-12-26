package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// discoveredDirectory は、docs/ の下で見つけたディレクトリ 1 つ。
type discoveredDirectory struct {
	name         string
	hasIndexHTML bool
	files        []string
}

// discoveredDocs は docs/ を走査して得た内容。
type discoveredDocs struct {
	directories []discoveredDirectory
	rootFiles   []string
}

func (t tool) discover() (discoveredDocs, error) {
	entries, err := t.list(t.docsDir())
	if err != nil {
		return discoveredDocs{}, err
	}

	var names []string
	for _, entry := range entries {
		if entry.IsDir() && isSectionDirectory(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	for _, name := range []string{specSection + "/domain", specSection + "/usecase"} {
		found, err := t.exists(filepath.Join(t.docsDir(), name))
		if err != nil {
			return discoveredDocs{}, err
		}
		if found {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	directories := make([]discoveredDirectory, 0, len(names))
	for _, name := range names {
		directory, err := t.discoverDirectory(name)
		if err != nil {
			return discoveredDocs{}, err
		}
		directories = append(directories, directory)
	}

	return discoveredDocs{directories: directories, rootFiles: markdownNames(entries)}, nil
}

// discoverDirectory は docs/ の下の name を調べる。spec の下だけは、入れ子の文書まで拾う。
func (t tool) discoverDirectory(name string) (discoveredDirectory, error) {
	directory := filepath.Join(t.docsDir(), name)

	hasIndexHTML, err := t.exists(filepath.Join(directory, indexFile))
	if err != nil {
		return discoveredDirectory{}, err
	}

	files, err := t.markdownIn(directory, strings.HasPrefix(name, specSection+"/"))
	if err != nil {
		return discoveredDirectory{}, err
	}

	return discoveredDirectory{name: name, hasIndexHTML: hasIndexHTML, files: files}, nil
}

// markdownIn は、directory から見た Markdown の相対パスを整列して返す。
func (t tool) markdownIn(directory string, recursive bool) ([]string, error) {
	entries, err := t.list(directory)
	if err != nil {
		return nil, err
	}

	files := markdownNames(entries)
	for _, entry := range entries {
		if !recursive || !entry.IsDir() {
			continue
		}

		nested, err := t.markdownIn(filepath.Join(directory, entry.Name()), true)
		if err != nil {
			return nil, err
		}
		for _, file := range nested {
			files = append(files, path.Join(entry.Name(), file))
		}
	}
	slices.Sort(files)

	return files, nil
}

func (t tool) list(directory string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(t.path(directory))
	if err != nil {
		return nil, xerrors.Wrap(err, "read "+directory)
	}

	return entries, nil
}

func markdownNames(entries []fs.DirEntry) []string {
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), markdownSuffix) {
			names = append(names, entry.Name())
		}
	}

	return names
}

// isSectionDirectory は、docs/ 直下のディレクトリを section にするかを返す。
// portal は生成先、ja は翻訳を置く場所なので除く。
func isSectionDirectory(name string) bool {
	return name != portalDir && name != languageJapanese
}
