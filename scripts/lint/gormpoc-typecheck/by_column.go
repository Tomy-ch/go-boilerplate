package main

import "go/ast"

const ruleByColumn = "by-column"

func (c *checker) byColumn(e ast.Expr) bool {
	if c.exprPart(e, "InsertByColumn") == nil {
		return false
	}
	if c.op.outer != nil {
		c.report(e.Pos(), ruleByColumn, "InsertByColumn を、副問い合わせに書いている")
	}
	c.op.byColumn = true
	return true
}

func (c *checker) finishByColumn(name *ast.Ident) {
	if c.op.byColumn && !c.op.insertsWith(name) {
		c.report(name.Pos(), ruleByColumn, "InsertByColumn を、Create のほかか、Omit のほかのメソッドか句と一緒に使っている")
	}
}
