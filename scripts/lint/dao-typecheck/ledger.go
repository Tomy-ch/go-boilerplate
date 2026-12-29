package main

import (
	"bytes"
	"go/ast"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"

	"gopkg.in/yaml.v3"
)

const (
	ledgerFile = "fixed_sql.yaml"

	ruleLedger = "ledger"
)

var (
	testName = regexp.MustCompile(`^Test(\P{Ll}|$)`)

	errLedgerDocument = xerrors.New("a fixed SQL ledger must be one non-empty list")
	errLedgerBlank    = xerrors.New("a fixed SQL ledger entry has a blank item")
	errLedgerStray    = xerrors.New("a fixed SQL ledger is outside the checked packages")
)

type (
	// ledgerEntry は、台帳の 1 行です。1 つの固定の SQL を表します。
	ledgerEntry struct {
		Name     string `yaml:"name"`
		SQL      string `yaml:"sql"`
		Function string `yaml:"function"`
		Owner    string `yaml:"owner"`
		Purpose  string `yaml:"purpose"`
		Test     string `yaml:"test"`

		line int
	}

	// ledgers は、照らし合わせた台帳の場所と、台帳に載る SQL の名前ごとのパッケージです。
	ledgers struct {
		read  []string
		names map[string]string
	}
)

// readLedger は、file の台帳を読みます。文書が 1 つの空でない一覧でないこと、知らない項目、空の項目は誤りです。
func readLedger(file string) ([]ledgerEntry, error) {
	b, err := os.ReadFile(file) //nolint:gosec // 調べるパッケージの隣の、決まった名前のファイル
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read ledger")
	}
	var entries []ledgerEntry
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&entries); err != nil {
		return nil, xerrors.Wrap(xerrors.Join(errLedgerDocument, err), file)
	}
	if len(entries) == 0 || !xerrors.Is(dec.Decode(new(yaml.Node)), io.EOF) {
		return nil, xerrors.Wrap(errLedgerDocument, file)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, xerrors.Wrap(err, file)
	}
	for i, e := range entries {
		if slices.ContainsFunc(
			[]string{e.Name, e.SQL, e.Function, e.Owner, e.Purpose, e.Test},
			func(s string) bool { return strings.TrimSpace(s) == "" },
		) {
			return nil, xerrors.Wrap(errLedgerBlank, file+": "+e.Name)
		}
		entries[i].line = doc.Content[0].Content[i].Line
	}
	return entries, nil
}

// match は、target の台帳と、見つけた固定の SQL を照らし合わせます。tests は、target にある試験の名前です。
func (l *ledgers) match(target, dir string, uses []fixedUse, tests []string) ([]violation, error) {
	file := filepath.Join(dir, ledgerFile)
	entries, err := readLedger(file)
	if err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	l.read = append(l.read, file)
	var out []violation
	report := func(line int, message string) {
		out = append(out, violation{File: path.Join(target, ledgerFile), Line: line, Rule: ruleLedger, Message: message})
	}
	same := func(e ledgerEntry, u fixedUse) bool {
		return e.Name == u.name && e.SQL == u.sql && e.Function == u.function
	}
	for _, e := range entries {
		if other, ok := l.names[e.Name]; ok {
			report(e.line, "同じ名前の SQL が、ほかにもある: "+e.Name+"（"+other+"）")
		}
		l.names[e.Name] = target
		if !slices.ContainsFunc(uses, func(u fixedUse) bool { return same(e, u) }) {
			report(e.line, "名前・SQL の定数・関数が合う固定の SQL が、コードに無い: "+e.Name)
		}
		if !slices.Contains(tests, e.Test) {
			report(e.line, "試験が、同じパッケージに無い: "+e.Test)
		}
	}
	for _, u := range uses {
		if !slices.ContainsFunc(entries, func(e ledgerEntry) bool { return same(e, u) }) {
			u.Rule, u.Message = ruleLedger, "固定の SQL が、台帳（"+ledgerFile+"）に無い: "+u.name
			out = append(out, u.violation)
		}
	}
	return out, nil
}

// stray は、root の下に、照らし合わせていない台帳が無いことを確かめます。
func (l *ledgers) stray(root string) error {
	return filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return xerrors.Wrap(err, "failed to look for ledgers")
		}
		if d.Name() == ledgerFile && !slices.Contains(l.read, file) {
			return xerrors.Wrap(errLedgerStray, file)
		}
		return nil
	})
}

// tests は、u の試験のファイルにある試験の名前を返します。
func (u *unit) tests() []string {
	var out []string
	for _, f := range u.files {
		if !strings.HasSuffix(u.fset.Position(f.Pos()).Filename, testFile) {
			continue
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && testName.MatchString(fn.Name.Name) &&
				len(fn.Type.Params.List) == 1 && u.typeOf(fn.Type.Params.List[0].Type).String() == "*testing.T" {
				out = append(out, fn.Name.Name)
			}
		}
	}
	return out
}
