package main

import (
	"strings"
	"testing"
)

const (
	unionType = "type union struct{ rows *gorm.DB }\n"
	unionRows = "q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.Eq(name))"
)

// unites は、Outbox の集約の ID と rows の行を合わせて読む文の、from を to に替えたものです。from が空なら、替えません。
func unites(rows, from, to string) string {
	body := "var got []struct{ AggregateID string `gorm:\"column:aggregate_id\"` }\n" +
		outbox("Select(q.Outbox.AggregateID).Where(q.Outbox.ID.Eq(1)).Clauses(daoexpr.Union("+rows+")).Scan(&got)")
	if from == "" {
		return body
	}
	return strings.Replace(body, from, to, 1)
}

func Test_checker_exprPart(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"daoexpr でない、同じ名前の関数を使う",
			produces("own := struct{ Union func(any) clause.Expression }{}\n"+unites(unionRows, "daoexpr.Union", "own.Union"), "position,clause"),
		)
	})
}

func Test_operation_plain(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Select を 2 回書く", produces(unites(unionRows, "Select(", "Select(q.Outbox.ID).Select("), "union"))
		t.Run("渡す問い合わせで、Select を 2 回書く", produces(unites(unionRows+".Select(q.RealtimeStreamSequence.StreamID)", "", ""), "union"))
		t.Run("渡す問い合わせに、空の Clauses を書く", produces(unites(unionRows+".Clauses()", "", ""), "union"))
		t.Run("渡す問い合わせの Exists の中で、行をロックする", produces("o := q.Outbox.As(\"o\")\n"+unites(
			unionRows+".Where(gen.Exists(o.WithContext(ctx).Where(o.AggregateID.EqCol(q.RealtimeStreamSequence.StreamID)).Clauses(clause.Locking{Strength: \"UPDATE\"})))",
			"",
			"",
		), "union"))
		t.Run("手前の問い合わせの Exists の中で、行をロックする", produces("o := q.Outbox.As(\"o\")\n"+unites(
			unionRows, "Where(q.Outbox.ID.Eq(1))",
			"Where(gen.Exists(o.WithContext(ctx).Where(o.ID.EqCol(q.Outbox.ID)).Clauses(clause.Locking{Strength: \"UPDATE\"})))",
		), "union"))
	})
}

func Test_checker_union(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表の、同じ型の列を合わせる", produces(unites(unionRows, "", ""), ""))
		t.Run("同じ表の、別の行を合わせる", produces(unites("q.Outbox.WithContext(ctx).Select(q.Outbox.AggregateID).Where(q.Outbox.ID.Eq(2))", "", ""), ""))
		t.Run("渡す問い合わせの中で、独立した Exists を使う", produces("o := q.Outbox.As(\"o\")\n"+unites(
			unionRows+".Where(gen.Exists(o.WithContext(ctx).Where(o.AggregateID.EqCol(q.RealtimeStreamSequence.StreamID))))", "", "",
		), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検索のあるファイルに書く", produces(unites(unionRows, "", "")+"\n_, "+outbox("Count()"), "union"))
		t.Run("渡す問い合わせの Exists の中で、外側の表を使う", produces("o := q.Outbox.As(\"o\")\n"+unites(
			unionRows+".Where(gen.Exists(o.WithContext(ctx).Where(o.ID.EqCol(q.Outbox.ID))))", "", "",
		), "union"))
		t.Run(
			"Where より前に書く",
			produces(strings.Replace(unites(unionRows, "Where(q.Outbox.ID.Eq(1)).", ""), ".Scan(", ".Where(q.Outbox.ID.Eq(1)).Scan(", 1), "union"),
		)
		t.Run("Where が無い", produces(unites(unionRows, "Where(q.Outbox.ID.Eq(1)).", ""), "union"))
		t.Run("DAO の操作でないものを渡す", produces(unites("nil", "", ""), "position"))
		t.Run(
			"渡す問い合わせで、外側の表を使う",
			produces(unites(unionRows+".Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))", "", ""), "union"),
		)
		t.Run("副問い合わせの中に書く", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			"Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.Eq(name)).Clauses(daoexpr.Union("+
			"q.Outbox.WithContext(ctx).Select(q.Outbox.AggregateID).Where(q.Outbox.ID.Eq(1)))))).Find()"), "union"))
	})
}

func Test_checker_finishUnion(t *testing.T) {
	t.Parallel()

	const (
		filter = "Where(q.Outbox.ID.Eq(1))"
		scan   = "Scan(&got)"
	)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 回使う", produces(unites(unionRows, scan, "Clauses(daoexpr.Union("+unionRows+"))."+scan), "union"))
		t.Run("行のロックと一緒に使う", produces(unites(unionRows, scan, `Clauses(clause.Locking{Strength: "UPDATE"}).`+scan), "union"))
		t.Run("Order と一緒に使う", produces(unites(unionRows, scan, "Order(q.Outbox.AggregateID)."+scan), "union"))
		t.Run("Limit と一緒に使う", produces(unites(unionRows, scan, "Limit(1)."+scan), "union"))
		t.Run("Join と一緒に使う", produces(unites(
			unionRows, filter, "Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))."+filter,
		), "union"))
		t.Run("Distinct で列を選ぶ", produces(unites(unionRows, "Select(", "Distinct("), "distinct,union"))
		t.Run("Find で終える", produces("_, "+outbox("Select(q.Outbox.AggregateID)."+filter+".Clauses(daoexpr.Union("+unionRows+")).Find()"), "union"))
		t.Run(
			"件数で終える",
			produces("_, "+outbox("Select(q.Outbox.AggregateID)."+filter+".Clauses(daoexpr.Union("+unionRows+")).Count()"), "union,count,union"),
		)
		t.Run("書き込みで終える", produces("_, "+outbox("Select(q.Outbox.AggregateID)."+filter+".Clauses(daoexpr.Union("+unionRows+")).Delete()"), "union"))
		t.Run("1 行だけ受け取る", produces(unites(unionRows, "var got []struct", "var got struct"), "scan"))
		t.Run("渡す問い合わせに Limit がある", produces(unites(unionRows+".Order(q.RealtimeStreamSequence.StreamID).Limit(1)", "", ""), "union"))
		t.Run("渡す問い合わせに行のロックがある", produces(unites(unionRows+`.Clauses(clause.Locking{Strength: "UPDATE"})`, "", ""), "union"))
		t.Run("渡す問い合わせに Where が無い", produces(unites(
			"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID)", "", "",
		), "empty"))
		t.Run("渡す問い合わせで、すべての列を選ぶ", produces(unites(
			"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.ALL).Where(q.RealtimeStreamSequence.StreamID.Eq(name))",
			"",
			"",
		), "scan"))
		t.Run("渡す問い合わせで、型の違う列を選ぶ", produces(unites(
			"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.LastSequence).Where(q.RealtimeStreamSequence.StreamID.Eq(name))",
			"",
			"",
		), "col-type"))
		t.Run("件数と一緒に使う", produces("var got []struct{ N int64 `gorm:\"column:n\"` }\n"+outbox(
			"Select(q.Outbox.ID.Count().As(\"n\"))."+filter+".Clauses(daoexpr.Union("+unionRows+")).Scan(&got)",
		), "union"))
		t.Run("渡す問い合わせで、NULL になり得る列を選ぶ", produces("var got []struct{ PublishedAt time.Time `gorm:\"column:created_at\"` }\n"+outbox(
			"Select(q.Outbox.CreatedAt)."+filter+".Clauses(daoexpr.Union(q.Outbox.WithContext(ctx).Select(q.Outbox.PublishedAt)."+filter+")).Scan(&got)",
		), "nil"))
		t.Run("Where を、空になり得る部品の関数で作る", producesPart(
			readRows+"o.ID.Eq(1)).Select(o.AggregateID).Clauses(daoexpr.Union(q.Outbox.WithContext(ctx).Select(q.Outbox.AggregateID).Where(p(q, id)...))).Find()",
			"union,union,empty",
		))
	})
}

func Test_checker_isBuiltSQL(t *testing.T) {
	t.Parallel()

	const build = "type subquery struct{ rows *gorm.DB }\nfunc (u subquery) Build(b clause.Builder) { _, _ = b.WriteString("

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORM が組んだ SQL を書く", declared(build+"u.rows.Statement.SQL.String()) }", ""))
		t.Run("決めた文字列を書く", declared(unionType+"func (u union) Build(b clause.Builder) { _, _ = b.WriteString(\"UNION \") }", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めていない文字列を書く", declared(build+"\"UNION ALL \") }", "expr"))
		t.Run("GORM の文のほかの項目を書く", declared(build+"u.rows.Statement.Table) }", "expr"))
		t.Run("GORM の文でない型の SQL を書く", declared("type held struct{ SQL strings.Builder }\n"+build+"(&held{}).SQL.String()) }", "expr"))
		t.Run("ほかの部品にだけ許したメソッドを呼ぶ", declared(unionType+"func (u union) Build(b clause.Builder) { b.WriteQuoted(u.rows) }", "expr"))
	})
}

func Test_checker_isPart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ形の部品に型を変えて渡す", declared(
			"type subquery struct{ rows *gorm.DB }\n"+unionType+"func (u union) Build(b clause.Builder) { b.AddVar(b, subquery(u)) }", "",
		))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの型に変える", declared(unionType+"func (u union) Build(b clause.Builder) { b.AddVar(b, string([]byte{1})) }", "expr"))
	})
}

func Test_checker_isExprSQL(t *testing.T) {
	t.Parallel()

	const build = unionType + "func (u union) Build(b clause.Builder) { "

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("式の SQL を後から替える", declared(build+"e := clause.Expr{SQL: \"UNION\"}; e.SQL = u.rows.Statement.Table; b.AddVar(b, e) }", "expr"))
		t.Run("SQL のアドレスを取る", declared(build+"e := clause.Expr{SQL: \"UNION\"}; p := &e.SQL; *p = u.rows.Statement.Table; b.AddVar(b, e) }", "expr"))
		t.Run("埋め込んだ式の SQL を替える", declared(build+"var e struct{ clause.Expr }; e.SQL = u.rows.Statement.Table; b.AddVar(b, e.Expr) }", "expr"))
		t.Run("ポインタの先の SQL を替える", declared(build+"e := &clause.Expr{SQL: \"UNION\"}; e.SQL = u.rows.Statement.Table; b.AddVar(b, *e) }", "expr"))
	})
}

func Test_checker_isLooseExpr(t *testing.T) {
	t.Parallel()

	const add = unionType + "func (u union) Build(b clause.Builder) { b.AddVar(b, clause.Expr{"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた文字列の式", declared(add+"SQL: \"UNION\", Vars: []any{u.rows}}) }", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めていない SQL の式", declared(add+"SQL: u.rows.Statement.Table}) }", "expr"))
		t.Run("項目の名前を付けない式", declared(add+"\"UNION\", nil, false}) }", "expr"))
	})
}
