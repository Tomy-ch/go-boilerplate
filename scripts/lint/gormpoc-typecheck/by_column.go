package main

import "go/ast"

const ruleByColumn = "by-column"

func (c *checker) byColumn(e ast.Expr) bool {
	if c.exprPart(e, "InsertByColumn") == nil {
		return false
	}
	c.op.byColumn = true
	return true
}

func (c *checker) finishByColumn(name *ast.Ident) {
	if c.op.byColumn && (name.Name != "Create" || c.op.clauses != 1) {
		c.report(name.Pos(), ruleByColumn, "InsertByColumn を、Create のほかか、ほかの句と一緒に使っている")
	}
}
