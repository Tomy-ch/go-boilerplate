package main

import (
	"os"
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	defaultWord   = " DEFAULT "
	generatedWord = " GENERATED "
)

var (
	errNoSchema   = xerrors.New("the schema has no such table")
	errSchemaLine = xerrors.New("a line of the schema cannot be read")

	schemaTable   = regexp.MustCompile(`^CREATE TABLE (?:\w+\.)?(\w+) \($`)
	schemaColumn  = regexp.MustCompile(`^(\w+) [a-z]`)
	schemaDefault = regexp.MustCompile(`^ALTER TABLE (?:ONLY )?(?:\w+\.)?(\w+) ALTER COLUMN (\w+) SET DEFAULT `)
)

// schema は、表の名前から、列の名前と、DB に既定値があるかを引く表です。
type schema map[string]map[string]bool

func readSchema(path string) (schema, error) {
	b, err := os.ReadFile(path) //nolint:gosec // 引数で渡された schema
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read schema")
	}
	return parseSchema(string(b))
}

// parseSchema は、pg_dump が書いた定義を読みます。読めない行か、読んでいない列に既定値を付ける行があれば失敗します。
func parseSchema(text string) (schema, error) {
	out := schema{}
	var columns map[string]bool
	for line := range strings.SplitSeq(text, "\n") {
		if m := schemaDefault.FindStringSubmatch(line); m != nil {
			if _, ok := out[m[1]][m[2]]; !ok {
				return nil, xerrors.Wrap(errSchemaLine, line)
			}
			out[m[1]][m[2]] = true
			continue
		}
		if columns == nil {
			if m := schemaTable.FindStringSubmatch(line); m != nil {
				columns = map[string]bool{}
				out[m[1]] = columns
			}
			continue
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ")") {
			columns = nil
			continue
		}
		if strings.HasPrefix(line, "CONSTRAINT ") {
			continue
		}
		m := schemaColumn.FindStringSubmatch(line)
		if m == nil {
			return nil, xerrors.Wrap(errSchemaLine, line)
		}
		definition, _, _ := strings.Cut(line, generatedWord)
		columns[m[1]] = strings.Contains(definition, defaultWord)
	}
	return out, nil
}

// apply は、cat の列に、既定値の有無を書き込みます。表が無いか列の集合が違えば、schema か生成物が古いとして失敗します。
func (s schema) apply(cat *catalog) error {
	for _, t := range cat.tables {
		columns, ok := s[t.db]
		if !ok {
			return xerrors.Wrap(errNoSchema, t.db)
		}
		if len(columns) != len(t.columns) {
			return xerrors.Wrap(errUnmatched, t.db)
		}
		for name, col := range t.columns {
			hasDefault, ok := columns[name]
			if !ok {
				return xerrors.Wrap(errUnmatched, t.db+"."+name)
			}
			col.hasDefault = hasDefault
		}
	}
	return nil
}
