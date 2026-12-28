package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const ruleDefault = "default"

// literalRows は、f の中で := で複合リテラルを入れ、代入し直していない変数と、そのリテラルを返します。渡した先での書き換えは追いません。
func (c *checker) literalRows(f *ast.File) map[types.Object]*ast.CompositeLit {
	rows := map[types.Object]*ast.CompositeLit{}
	var changed []types.Object
	ast.Inspect(f, func(n ast.Node) bool {
		if r, ok := n.(*ast.RangeStmt); ok {
			n = &ast.AssignStmt{Lhs: []ast.Expr{r.Key, r.Value}, Tok: r.Tok}
		}
		s, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, l := range s.Lhs {
			if star, ok := ast.Unparen(l).(*ast.StarExpr); ok {
				l = star.X
			}
			id, ok := ast.Unparen(l).(*ast.Ident)
			if !ok {
				continue
			}
			obj := c.info.Defs[id]
			if s.Tok != token.DEFINE || obj == nil || len(s.Lhs) != len(s.Rhs) {
				changed = append(changed, c.info.Uses[id])
				continue
			}
			if lit, ok := pointee(s.Rhs[i]).(*ast.CompositeLit); ok {
				rows[obj] = lit
			}
		}
		return true
	})
	for _, obj := range changed {
		delete(rows, obj)
	}
	return rows
}

// pointee は、&x の x を返します。アドレスでなければ、e そのものです。
func pointee(e ast.Expr) ast.Expr {
	e = ast.Unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		return ast.Unparen(u.X)
	}
	return e
}

// created は、t の Create が、DB に既定値のある列を書くか 1 つの Omit で外しているかを調べます。Select と、別の表の列の Omit も違反にします。
func (c *checker) created(call *ast.CallExpr, name *ast.Ident, t *table) {
	omits := 0
	for _, s := range c.op.steps {
		switch s {
		case "Select":
			c.report(name.Pos(), ruleDefault, "Create と Select を一緒に使っている")
		case "Omit":
			omits++
		}
	}
	if omits > 1 {
		c.report(name.Pos(), ruleDefault, "Create の前の Omit を、1 つにまとめていない")
	}
	if t == nil {
		return
	}
	for _, col := range c.op.omitted {
		if col.table != t {
			c.report(name.Pos(), ruleTable, t.name+" の Create で、"+col.table.name+" の列を外している")
		}
	}
	for _, row := range call.Args {
		if missing := c.unset(row, t); len(missing) > 0 {
			c.report(row.Pos(), ruleDefault, "DB に既定値のある列を、書いても外してもいない: "+strings.Join(missing, ", "))
		}
	}
}

// unset は、既定値のある t の列のうち、row に書かれておらず、Omit でも外していない列の名前を返します。
// row の元のリテラルを決められなければ、何も書かれていないとみなします。
func (c *checker) unset(row ast.Expr, t *table) []string {
	lit, _ := pointee(row).(*ast.CompositeLit)
	if id, ok := pointee(row).(*ast.Ident); ok {
		lit = c.rows[c.info.Uses[id]]
	}
	var written []string
	if lit != nil && types.Identical(deref(c.typeOf(lit)).Underlying(), t.model) {
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				written = append(written, types.ExprString(kv.Key))
			}
		}
	}
	var missing []string
	for name, col := range t.columns {
		if col.hasDefault && !slices.Contains(written, col.field) && !slices.Contains(c.op.omitted, col) {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing
}
