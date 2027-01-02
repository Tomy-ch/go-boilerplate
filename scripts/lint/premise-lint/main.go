// Package main は、テンプレートから作成した後も残る文書に、作成した時点で偽になる前提が書かれていないかを検査するツール。
//
// 規則の出所は docs/rules.md の Documentation Rules「No premise the document will outlive」。
package main

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const excerptLength = 140

var (
	excludedDirectories = []string{".git", "node_modules", "vendor"}
	excludedPaths       = []string{"docs/portal/guides", "docs/coverage", "docs/db-schema", "docs/godoc"}

	errNoDocuments = xerrors.New("no documents to check")
)

type findingsError []finding

func (e findingsError) Error() string {
	var out strings.Builder

	fmt.Fprintf(&out, "✗ premise-lint: %d 件\n\n", len(e))

	for _, f := range e {
		fmt.Fprintf(&out, "  %s:%d\n    %s\n", f.file, f.line, excerpt(f.text))
	}

	out.WriteString("\n前提を書いてよいのは README / docs/get-started/** と、マーカーで囲った領域だけです。" +
		"\n別語義であれば scripts/lint/premise-lint/allowances.go へ理由付きで宣言してください。")

	return out.String()
}

func excerpt(text string) string {
	runes := []rune(strings.TrimSpace(text))

	return string(runes[:min(excerptLength, len(runes))])
}

func main() {
	log.SetFlags(0)

	if err := run(os.DirFS("."), allowances, os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(repo fs.FS, allowed []allowance, stdout io.Writer) error {
	documents, err := listDocuments(repo)
	if err != nil {
		return err
	}

	var findings []finding

	for _, document := range documents {
		content, err := fs.ReadFile(repo, document)
		if err != nil {
			return xerrors.Wrap(err, "failed to read document")
		}

		findings = append(findings, inspect(document, survivingText(string(content)), allowed)...)
	}

	if len(findings) > 0 {
		return findingsError(findings)
	}

	_, err = fmt.Fprintln(stdout, "✓ premise-lint: テンプレート作成後も残る文書に失効予定の前提はありません")

	return xerrors.Wrap(err, "failed to write result")
}

func listDocuments(repo fs.FS) ([]string, error) {
	var documents []string

	err := fs.WalkDir(repo, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if slices.Contains(excludedDirectories, entry.Name()) || slices.Contains(excludedPaths, path) {
				return fs.SkipDir
			}

			return nil
		}

		if entry.Type().IsRegular() && isChecked(path) {
			documents = append(documents, path)
		}

		return nil
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to list documents")
	}

	if len(documents) == 0 {
		return nil, errNoDocuments
	}

	return documents, nil
}
