package main

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const (
	ruleDefault = "default"

	// filledUses は、filledRows が求める、並びを使う回数です。
	filledUses = 2
)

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
		default:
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

// filledRows は、make で作り、at より前の、添字への代入 1 か所だけで埋めるローカル変数 x に入れる複合リテラルを返します。
// x を使う所が、その代入と at の Create の 1 回ずつでなければ nil です。
func (c *checker) filledRows(x types.Object, at token.Pos) *ast.CompositeLit {
	var lit *ast.CompositeLit
	made, uses := false, 0
	ast.Inspect(c.file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && c.info.Uses[id] == x {
			uses++
		}
		if s, ok := n.(*ast.AssignStmt); ok && len(s.Lhs) == 1 && len(s.Rhs) == 1 {
			made = made || s.Lhs[0].Pos() == x.Pos() && c.isMake(s.Rhs[0])
			if s.End() < at {
				lit = cmp.Or(lit, c.elementLiteral(s, x))
			}
		}
		return true
	})
	if !made || uses != filledUses {
		return nil
	}
	return lit
}

func (c *checker) isMake(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	return ok && c.object(call.Fun) == types.Universe.Lookup("make")
}

// elementLiteral は、s が x の添字への代入なら、入れる複合リテラルを返します。
func (c *checker) elementLiteral(s *ast.AssignStmt, x types.Object) *ast.CompositeLit {
	e, ok := s.Lhs[0].(*ast.IndexExpr)
	if !ok || !c.isVariable(e.X, x) {
		return nil
	}
	lit, _ := pointee(s.Rhs[0]).(*ast.CompositeLit)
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

// created は、t の Create が、DB に既定値のある列を書くか 1 つの Omit で外しているかを調べます。Select も違反にします。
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
	c.createdFrom(call, t)
	c.sentByColumn(name, t)
	for _, row := range call.Args {
		if missing := c.unset(row, t); len(missing) > 0 {
			c.report(row.Pos(), ruleDefault, "DB に既定値のある列を、書いても外してもいない: "+strings.Join(missing, ", "))
		}
	}
}

// unset は、既定値のある t の列のうち、row に書かれておらず、Omit でも外していない列の名前を返します。
// row の元のリテラルを決められなければ、何も書かれていないとみなします。
func (c *checker) unset(row ast.Expr, t *table) []string {
	written := c.writtenFields(c.rowLiteral(row), t)
	var missing []string
	for name, col := range t.columns {
		if col.hasDefault && !slices.Contains(written, col.field) && !slices.Contains(c.op.omitted, col) {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing
}

// rowLiteral は、Create に渡した row の元の複合リテラルを返します。変数なら、その中身をたどります。
func (c *checker) rowLiteral(row ast.Expr) *ast.CompositeLit {
	id, ok := pointee(row).(*ast.Ident)
	if !ok || !c.info.Uses[id].Pos().IsValid() {
		lit, _ := pointee(row).(*ast.CompositeLit)
		return lit
	}
	x := c.info.Uses[id]
	if _, many := x.Type().Underlying().(*types.Slice); many {
		return c.filledRows(x, row.Pos())
	}
	return c.literalRow(x)
}

// writtenFields は、t のモデルの lit に、名前を付けて書いた項目の名前を返します。
func (c *checker) writtenFields(lit *ast.CompositeLit, t *table) []string {
	if lit == nil || !types.Identical(deref(c.typeOf(lit)).Underlying(), t.model) {
		return nil
	}
	var written []string
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			written = append(written, types.ExprString(kv.Key))
		}
	}
	return written
}
