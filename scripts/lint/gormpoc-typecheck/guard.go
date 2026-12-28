package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
)

const (
	nameArgs = 2

	ruleNotIn = "not-in"
	ruleName  = "query-name"
)

// guards は、f の if len(x) > 0 の中にある変数 x の位置を返します。中か、いつ動くか分からない所で x を書き換えるものと、
// 後で動くかもしれない関数リテラルの中の x は含めません。
func (c *checker) guards(f *ast.File) []token.Pos {
	var out []token.Pos
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		for _, x := range c.filled(s.Cond) {
			if c.changes(s.Body, x) || c.shared(f, x) {
				continue
			}
			ast.Inspect(s.Body, func(n ast.Node) bool {
				if e, ok := n.(ast.Expr); ok && c.isVariable(e, x) {
					out = append(out, e.Pos())
				}
				_, later := n.(*ast.FuncLit)
				return !later
			})
		}
		return true
	})
	return out
}

// filled は、cond が真なら空でないと分かる変数を返します。
func (c *checker) filled(cond ast.Expr) []types.Object {
	b, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok {
		return nil
	}
	if b.Op == token.LAND {
		return append(c.filled(b.X), c.filled(b.Y)...)
	}
	call, ok := ast.Unparen(b.X).(*ast.CallExpr)
	if !ok || b.Op != token.GTR {
		return nil
	}
	if length, ok := c.object(call.Fun).(*types.Builtin); !ok || length.Name() != "len" {
		return nil
	}
	if zero := c.info.Types[b.Y].Value; zero == nil || constant.Sign(zero) != 0 {
		return nil
	}
	if x := c.object(call.Args[0]); x != nil {
		return []types.Object{x}
	}
	return nil
}

// shared は、x がパッケージの変数か、x のアドレスを取るか、x を外から使う関数リテラルがあって x に代入し直しているなら真を返します。
func (c *checker) shared(f *ast.File, x types.Object) bool {
	found := x.Parent() == c.pkg.Scope()
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.UnaryExpr:
			found = found || n.Op == token.AND && c.isVariable(n.X, x)
		case *ast.FuncLit:
			found = found || (x.Pos() < n.Pos() || n.End() < x.Pos()) && c.mentions(n, x) && c.changes(f, x)
		}
		return !found
	})
	return found
}

func (c *checker) mentions(n ast.Node, x types.Object) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		found = found || ok && c.isVariable(e, x)
		return !found
	})
	return found
}

// changes は、n の中で、x か x の指す先に代入しているなら真を返します。
func (c *checker) changes(n ast.Node, x types.Object) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		var written []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			written = n.Lhs
		case *ast.RangeStmt:
			written = []ast.Expr{n.Key, n.Value}
		}
		for _, e := range written {
			if star, ok := ast.Unparen(e).(*ast.StarExpr); ok {
				e = star.X
			}
			found = found || c.isVariable(e, x)
		}
		return !found
	})
	return found
}

// filledList は、NotIn に展開した一覧が、空でないと確かめた変数かを調べます。
// GORM Gen は、空の一覧の NotIn を IS NOT NULL にするため、値のある全行に当たります。
func (c *checker) filledList(call *ast.CallExpr) {
	if !call.Ellipsis.IsValid() {
		return
	}
	if id, ok := ast.Unparen(call.Args[0]).(*ast.Ident); !ok || !slices.Contains(c.guarded, id.Pos()) {
		c.report(call.Args[0].Pos(), ruleNotIn, "NotIn に渡す一覧が空でないことを、if len(...) > 0 で確かめていない")
	}
}

// queryName は、操作の ctx に、計装で使う固定の名前を付けているかを調べます。
func (c *checker) queryName(args []ast.Expr) {
	call, ok := ast.Unparen(args[0]).(*ast.CallExpr)
	if ok && len(call.Args) == nameArgs && isIn(c.function(call), c.driver) && c.function(call).Name() == "WithQueryName" {
		if name, _ := c.text(call.Args[1]); name != "" {
			return
		}
	}
	c.report(args[0].Pos(), ruleName, "WithContext に、driver.WithQueryName で固定の名前を付けた ctx を渡していない")
}
