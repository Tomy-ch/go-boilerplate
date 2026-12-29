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
	schemaAlter   = regexp.MustCompile(`^(?:ALTER TABLE (?:ONLY )?(?:"[^"]+"|[\w.])+)?\s*ALTER COLUMN (?:"[^"]+"|\w+)(?: SET)?(?: DEFAULT\b.*)?$`)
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

// parseSchema は、pg_dump が書いた定義を読みます。表の中か既定値を付ける行を読めないとき、
// 同じ名前の表か閉じていない表があるときは失敗します。ほかの行は読み飛ばします。
func parseSchema(text string) (schema, error) {
	out := schema{}
	var columns map[string]bool
	for line := range strings.SplitSeq(text, "\n") {
		ok := true
		if columns != nil {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, ")") {
				columns = nil
				continue
			}
			ok = readColumn(columns, line)
		} else if m := schemaTable.FindStringSubmatch(line); m != nil {
			ok = out[m[1]] == nil
			columns = map[string]bool{}
			out[m[1]] = columns
		} else if schemaAlter.MatchString(line) {
			m := append(schemaDefault.FindStringSubmatch(line), "", "", "")
			if _, ok = out[m[1]][m[2]]; ok {
				out[m[1]][m[2]] = true
			}
		}
		if !ok {
			return nil, xerrors.Wrap(errSchemaLine, line)
		}
	}
	if columns != nil {
		return nil, xerrors.Wrap(errSchemaLine, "EOF")
	}
	return out, nil
}

// readColumn は、表の中の 1 行を columns に足します。読めなければ偽を返します。
func readColumn(columns map[string]bool, line string) bool {
	if strings.HasPrefix(line, "CONSTRAINT ") {
		return true
	}
	m := schemaColumn.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	definition, _, _ := strings.Cut(line, generatedWord)
	columns[m[1]] = strings.Contains(definition, defaultWord)
	return true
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
