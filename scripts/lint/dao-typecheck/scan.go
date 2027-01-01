package main

import (
	"go/ast"
	"go/types"
	"maps"
	"slices"
	"strings"
)

const (
	scanMethod = "Scan"
	ruleScan   = "scan"

	distinctMethod = "Distinct"
	ruleDistinct   = "distinct"
	// maxName は、PostgreSQL が切り詰めずに使う名前の長さです。
	maxName = 63
)

// selected は、Select か Distinct に書いた 1 つの項目です。表の全部の列なら、col は nil です。
type selected struct {
	at    ast.Expr
	table *table
	col   *column
	name  string
	named bool
	// result は、件数か合計を受け取る型です。列のままなら nil です。
	result types.Type
}

// selects は、Select の項目を読みます。別の名前を付けた列と、表の全部の列も許します。
func (c *checker) selects(e ast.Expr) {
	if s, ok := ast.Unparen(e).(*ast.SelectorExpr); ok && s.Sel.Name == allColumns {
		if t := c.tableRef(s.X); t != nil {
			c.op.use(c.usageOf(s.X, t))
			c.op.selected = append(c.op.selected, selected{at: e, table: t, named: true})
			return
		}
	}
	call, s := c.columnCall(e)
	if call == nil || s.Sel.Name != "As" {
		if col := c.wantColumn(e); col != nil {
			c.op.selected = append(c.op.selected, selected{at: e, table: col.table, col: col, name: col.name})
		}
		return
	}
	col, result := c.aggregate(s.X)
	if result == nil {
		col = c.wantColumn(s.X)
	}
	name, _ := c.text(call.Args[0])
	if !isPlainName(name) {
		c.report(call.Args[0].Pos(), ruleScan, "列の別の名前が、英字・数字・_ の 63 文字までの固定の文字列でない")
		return
	}
	if col != nil {
		c.op.selected = append(c.op.selected, selected{at: e, table: col.table, col: col, name: name, named: true, result: result})
	}
}

// isPlainName は、name が、引用や切り詰めで SQL での形が変わらない名前かを返します。
func isPlainName(name string) bool {
	return name != "" && len(name) <= maxName &&
		strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

// scan は、受け取る型の項目が、選んだ列と過不足なく一致し、型も同じかを調べます。
func (c *checker) scan(dest ast.Expr) {
	row := rowOf(c.typeOf(dest))
	if row == nil || pointee(dest) == ast.Unparen(dest) {
		c.report(dest.Pos(), ruleScan, "受け取る先が、構造体かその並びのアドレスでない")
		return
	}
	if !slices.Contains(c.op.steps, "Select") && !slices.Contains(c.op.steps, distinctMethod) {
		c.report(dest.Pos(), ruleScan, "Scan の前に Select も Distinct も無い")
	}
	if _, many := deref(c.typeOf(dest)).Underlying().(*types.Slice); !many && (len(c.op.groups) > 0 || c.op.union != nil) {
		c.report(dest.Pos(), ruleScan, "Group か Union の結果を、並びでない変数に受けて、2 行目から先を捨てている")
	}
	c.walk(dest)
	if name := repeated(c.op.selected); name != "" {
		c.report(dest.Pos(), ruleScan, "同じ名前の列を 2 つ選んでいる: "+name)
	}
	rest := slices.Clone(c.op.selected)
	for i := range row.NumFields() {
		field := row.Field(i)
		at := slices.IndexFunc(rest, func(s selected) bool { return c.fits(field, row.Tag(i), s) })
		if at < 0 {
			c.report(dest.Pos(), ruleScan, "選んだ列に、名前と型の合うものが無い: "+field.Name())
			return
		}
		rest = slices.Delete(rest, at, at+1)
	}
	if len(rest) > 0 {
		c.report(rest[0].at.Pos(), ruleScan, "受け取る項目が無い: "+types.ExprString(rest[0].at))
	}
}

func (c *checker) scanUUIDs(dest ast.Expr) bool {
	list, _ := deref(c.typeOf(dest)).Underlying().(*types.Slice)
	if list == nil || !isNamed(list.Elem(), "go-boilerplate/pkg/uuid", "UUID") {
		return false
	}
	c.walk(dest)
	if pointee(dest) != ast.Unparen(dest) && len(c.op.selected) == 1 {
		s := c.op.selected[0]
		if s.col != nil && s.result == nil && s.col.db == "uuid" && types.Identical(list.Elem(), c.received(s)) {
			return true
		}
	}
	c.report(dest.Pos(), ruleScan, "選んだ列が NULL にならない UUID 1 件でないか、受け取る先が並びのアドレスでない")
	return true
}

func (c *checker) fits(field *types.Var, tag string, s selected) bool {
	if s.col == nil {
		return field.Embedded() && field.Exported() && tag == "" && !c.fromLeft(s.at) && types.Identical(field.Type(), s.table.row)
	}
	return !field.Embedded() && field.Exported() && tag == `gorm:"column:`+s.name+`"` && types.Identical(field.Type(), c.received(s))
}

// repeated は、2 回以上現れる列の名前を返します。無ければ空です。
func repeated(items []selected) string {
	var seen []string
	for _, s := range items {
		names := []string{s.name}
		if s.col == nil {
			names = slices.Sorted(maps.Keys(s.table.columns))
		}
		for _, name := range names {
			if slices.Contains(seen, name) {
				return name
			}
		}
		seen = append(seen, names...)
	}
	return ""
}

// rowOf は、t が *S・*[]S・*[]*S のどれかなら、構造体 S を返します。
func rowOf(t types.Type) *types.Struct {
	t = deref(t)
	if s, ok := t.Underlying().(*types.Slice); ok {
		t = deref(s.Elem())
	}
	row, _ := t.Underlying().(*types.Struct)
	return row
}
