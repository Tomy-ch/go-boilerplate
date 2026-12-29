package main

import (
	"go/ast"
	"slices"
	"strings"
)

const ruleByColumn = "by-column"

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
	sent, unknown := t.sent(c.op.omitted)
	if len(unknown) > 0 {
		c.report(name.Pos(), ruleByColumn, "InsertByColumn で送れない型の列を、外していない: "+strings.Join(unknown, ", "))
	}
	if sent == 0 {
		c.report(name.Pos(), ruleByColumn, "InsertByColumn で送る列が 1 つも無い")
	}
}

// sent は、omitted のほかに GORM が登録する列の数と、そのうち配列にして送れない型の列の名前を返します。
func (t *table) sent(omitted []*column) (int, []string) {
	var sent int
	var unknown []string
	for name, col := range t.columns {
		if col.readOnly || slices.Contains(omitted, col) {
			continue
		}
		sent++
		if !slices.Contains(columnTypes, col.db) {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(unknown)
	return sent, unknown
}
