// Package main は、ADR への参照と、文書どうしの対応が実在するものを指しているかを検査するツール。
//
//	-write: 番号だけの ADR への参照に、題の綴りを補って書き戻す
package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var (
	skippedDirectories = []string{".git", "node_modules", "vendor", "tmp"}

	errNoTargets = xerrors.New("no files to check")
)

type findingsError []finding

type rewrite struct {
	path    string
	content string
}

func (e findingsError) Error() string {
	lines := make([]string, 0, len(e))
	for _, f := range e {
		lines = append(lines, "✘ doc-ref-lint: "+f.String())
	}

	return strings.Join(lines, "\n")
}

func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], ".", os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(args []string, root string, stdout io.Writer) error {
	flags := flag.NewFlagSet("doc-ref-lint", flag.ContinueOnError)
	write := flags.Bool("write", false, "番号だけの参照に題の綴りを補って書き戻す")

	if err := flags.Parse(args); err != nil {
		if xerrors.Is(err, flag.ErrHelp) {
			return nil
		}

		return xerrors.Wrap(err, "failed to parse flags")
	}

	files, err := listFiles(root)
	if err != nil {
		return err
	}

	findings, err := inspect(root, files, *write, stdout)
	if err != nil {
		return err
	}

	if len(findings) > 0 {
		return findingsError(findings)
	}

	return nil
}

func listFiles(root string) ([]string, error) {
	var files []string

	tree := os.DirFS(root)
	err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if slices.Contains(skippedDirectories, entry.Name()) || isNestedCheckout(tree, path) {
				return fs.SkipDir
			}

			return nil
		}

		files = append(files, path)

		return nil
	})

	return files, xerrors.Wrap(err, "failed to list files")
}

// isNestedCheckout は、調べる木の下に置かれた別の checkout（git worktree など）の根かを返します。
func isNestedCheckout(tree fs.FS, dir string) bool {
	if dir == "." {
		return false
	}

	_, err := fs.Stat(tree, dir+"/.git")

	return err == nil
}

func inspect(root string, files []string, write bool, stdout io.Writer) ([]finding, error) {
	adrs := newADRIndex(files)

	var (
		references []finding
		headings   []finding
		routes     []finding
		rewrites   []rewrite
		checked    int
	)

	for _, file := range files {
		isADR := adrFilePattern.MatchString(file)
		if !isADR && file != docRoutesFile && (!isEligible(file) || strings.HasPrefix(file, "docs/adr/")) {
			continue
		}

		content, err := os.ReadFile(filepath.Join(root, file)) //nolint:gosec // 走査で見つけたリポジトリ内のファイルだけを読む
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to read file")
		}

		checked++

		source := string(content)

		switch {
		case file == docRoutesFile:
			routes = checkDocRoutes(source, toSet(files))
		case isADR:
			headings = append(headings, checkHeading(file, source)...)
		default:
			normalized := normalizeReferences(source, adrs)
			if write && normalized != source {
				rewrites = append(rewrites, rewrite{filepath.Join(root, file), normalized})
			}

			references = append(references, slices.Concat(
				checkReferences(file, normalized, adrs),
				checkPathReferences(file, normalized, adrs),
				checkStructuredReferences(file, normalized, adrs),
			)...)
		}
	}

	if checked == 0 {
		return nil, errNoTargets
	}

	if err := applyRewrites(rewrites, stdout); err != nil {
		return nil, err
	}

	findings := slices.Concat(references, headings, routes)
	findings = append(findings, checkTranslations(files)...) // doc-pair:line

	return findings, nil
}

func applyRewrites(rewrites []rewrite, stdout io.Writer) error {
	var skipped []string

	for _, r := range rewrites {
		written, err := overwrite(r.path, r.content)
		if err != nil {
			return err
		}

		if !written {
			skipped = append(skipped, r.path)
		}
	}

	for _, path := range skipped {
		if _, err := fmt.Fprintf(stdout, "doc-ref-lint: %q は書き戻しません（リンクと AGENTS.md は対象外）\n", path); err != nil {
			return xerrors.Wrap(err, "failed to write result")
		}
	}

	return nil
}

func overwrite(path, content string) (bool, error) {
	// AGENTS.md は人だけが直す文書なので、どの階層にあっても書かない。
	if filepath.Base(path) == "AGENTS.md" {
		return false, nil
	}

	info, err := os.Lstat(path)
	if err != nil {
		return false, xerrors.Wrap(err, "failed to stat file")
	}

	// リンクをたどって書くと、検査から外した文書まで変えてしまう（CLAUDE.md の先は AGENTS.md）。
	if info.Mode()&fs.ModeSymlink != 0 {
		return false, nil
	}

	if err := os.WriteFile(path, []byte(content), info.Mode().Perm()); err != nil {
		return false, xerrors.Wrap(err, "failed to write file")
	}

	return true, nil
}

func toSet(files []string) map[string]bool {
	set := make(map[string]bool, len(files))
	for _, file := range files {
		set[file] = true
	}

	return set
}
