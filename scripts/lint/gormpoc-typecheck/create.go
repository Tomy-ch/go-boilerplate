package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const ruleDefault = "default"

// literalRow は、ローカル変数 x の宣言で入れた複合リテラルを返します。x か x の指す先に代入し直すか、
// x をほかの変数か複合リテラルにも入れていれば nil です。append を含め、関数に渡した先は追いません。
func (c *checker) literalRow(x types.Object) *ast.CompositeLit {
	var lit *ast.CompositeLit
	shared := x.Parent() == c.pkg.Scope() || c.changes(c.file, x)
	ast.Inspect(c.file, func(n ast.Node) bool {
		var names, values []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			names, values = n.Lhs, n.Rhs
		case *ast.ValueSpec:
			for _, name := range n.Names {
				names = append(names, name)
			}
			values = n.Values
		case *ast.CompositeLit:
			values = n.Elts
		case *ast.KeyValueExpr:
			values = []ast.Expr{n.Key, n.Value}
		}
		for i, e := range values {
			shared = shared || c.isVariable(pointee(e), x)
			if len(names) == len(values) && names[i].Pos() == x.Pos() {
				lit, _ = pointee(e).(*ast.CompositeLit)
			}
		}
		return true
	})
	if shared {
		return nil
	}
	return lit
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
	if id, ok := pointee(row).(*ast.Ident); ok && c.info.Uses[id].Pos().IsValid() {
		lit = c.literalRow(c.info.Uses[id])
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
