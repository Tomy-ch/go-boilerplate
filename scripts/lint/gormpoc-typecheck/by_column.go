package main

import (
	"go/ast"
	"slices"
	"strings"
)

const ruleByColumn = "by-column"

// columnTypes は、daoexpr.InsertByColumn が配列にして送れる列の型です。
var columnTypes = []string{"uuid", "smallint", "bigint", "numeric", "timestamp with time zone"}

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

func (c *checker) sentByColumn(name *ast.Ident, t *table) {
	if !c.op.byColumn {
		return
	}
	var unknown []string
	for column, col := range t.columns {
		if !slices.Contains(columnTypes, col.db) && !slices.Contains(c.op.omitted, col) {
			unknown = append(unknown, column)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		c.report(name.Pos(), ruleByColumn, "InsertByColumn で送れない型の列を、外していない: "+strings.Join(unknown, ", "))
	}
}
