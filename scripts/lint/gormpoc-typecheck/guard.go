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

// guards は、f の if len(x) > 0 の中にある x の位置を返します。中で x を書き換えるものは含めません。
func (c *checker) guards(f *ast.File) []token.Pos {
	var out []token.Pos
	ast.Inspect(f, func(n ast.Node) bool {
		s, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		for _, x := range c.filled(s.Cond) {
			if c.changes(s.Body, x) {
				continue
			}
			ast.Inspect(s.Body, func(n ast.Node) bool {
				if e, ok := n.(ast.Expr); ok && c.isVariable(e, x) {
					out = append(out, e.Pos())
				}
				return true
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
	zero := c.info.Types[b.Y].Value
	if !ok || b.Op != token.GTR || zero == nil || constant.Sign(zero) != 0 {
		return nil
	}
	if length, ok := c.object(call.Fun).(*types.Builtin); !ok || length.Name() != "len" {
		return nil
	}
	if x := c.object(call.Args[0]); x != nil {
		return []types.Object{x}
	}
	return nil
}

func (c *checker) changes(body ast.Node, x types.Object) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		var written []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			written = n.Lhs
		case *ast.RangeStmt:
			written = []ast.Expr{n.Key, n.Value}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				written = []ast.Expr{n.X}
			}
		}
		found = found || slices.ContainsFunc(written, func(e ast.Expr) bool { return e != nil && c.isVariable(e, x) })
		return !found
	})
	return found
}

// filledList は、NotIn に展開した一覧が、空でないと確かめた変数かを調べます。
// GORM Gen は、空の一覧の NotIn を IS NOT NULL にするため、値のある全行に当たります。
func (c *checker) filledList(call *ast.CallExpr) {
	if call.Ellipsis.IsValid() && !slices.Contains(c.guarded, ast.Unparen(call.Args[0]).Pos()) {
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
