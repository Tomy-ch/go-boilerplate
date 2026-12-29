package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	oneOutbox  = "o.WithContext(ctx).Select(o.ALL).Where(o.AggregateID.EqCol(q.RealtimeStreamSequence.StreamID)).Order(o.ID).Limit(1)"
	partOfID   = "func p(q *query.Query, id *int64) []gen.Condition {\nvar out []gen.Condition\nif id != nil {\nout = append(out, q.Outbox.ID.Eq(*id))\n}\nreturn out\n}\n"
	partCaller = "func f(ctx context.Context, db *gorm.DB, id *int64) {\nq := query.Use(db)\n"

	lateralType = "type lateral struct{ rows *gorm.DB; name string }\n"

	chosenRows = "o.Columns(o.ID).In(q.Outbox.WithContext(ctx).Select(q.Outbox.ID).Where(p(q, id)...))"
	foundRows  = "gen.Exists(q.Outbox.WithContext(ctx).Where(q.Outbox.EventType.EqCol(o.EventType)).Where(p(q, id)...))"
	readRows   = `o.WithContext(driver.WithQueryName(ctx, "f")).Where(`
)

func lateralJoined(sub, rest string) string {
	return "o, first := q.Outbox.As(\"o\"), q.Outbox.As(\"first\")\nvar rows []struct{ EventType string `gorm:\"column:event_type\"` }\n_ = rows\n" +
		`_ = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Clauses(daoexpr.JoinLateral(` + sub + ", first))." + rest
}

func outerRow(sub string) string {
	return "o, outer, first := q.Outbox.As(\"o\"), q.Outbox.As(\"outer\"), q.Outbox.As(\"first\")\nvar rows []struct{ EventType string `gorm:\"column:event_type\"` }\n" +
		`_ = outer.WithContext(driver.WithQueryName(ctx, "f")).Clauses(daoexpr.JoinLateral(o.WithContext(ctx).` + sub +
		".Where(o.EventType.EqCol(outer.EventType)).Limit(1), first)).Select(first.EventType).Scan(&rows)"
}

func selects(body, want string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, want, productRules(t, partOfID+partCaller+"o := q.Outbox.As(\"o\")\n_, _ = "+body+"\n}\n"))
	}
}

func Test_checker_lateral(t *testing.T) {
	t.Parallel()

	const read = "Select(first.EventType).Scan(&rows)"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の 1 行を、別名で受けて読む", produces(lateralJoined(oneOutbox, read), ""))
		t.Run("Limit が無ければ、Order も要らない", produces(lateralJoined("o.WithContext(ctx).Select(o.ALL)", "Where(gen.Exists("+oneOutbox+"))."+read), ""))
		t.Run("受けた列を、そのまま Group に入れる", produces(lateralJoined(oneOutbox, "Select(first.EventType).Group(first.EventType).Scan(&rows)"), ""))
		t.Run("中で使わない表の LeftJoin", produces("s := q.RealtimeStreamSequence.As(\"s\")\n"+lateralJoined(
			oneOutbox, "LeftJoin(s, s.StreamID.EqCol(q.RealtimeStreamSequence.StreamID))."+read,
		), ""))
		t.Run("前に結合した表と、1 つめの行を、2 つめの中で使う", produces("s, u, next := q.RealtimeStreamSequence.As(\"s\"), q.Outbox.As(\"u\"), q.Outbox.As(\"next\")\n"+
			strings.Replace(lateralJoined(oneOutbox, "Clauses(daoexpr.JoinLateral(u.WithContext(ctx).Select(u.ALL)."+
				"Where(u.AggregateID.EqCol(s.StreamID), u.EventType.EqCol(first.EventType)), next)).Select(next.EventType).Scan(&rows)"),
				".Clauses(", ".Join(s, s.StreamID.EqCol(q.RealtimeStreamSequence.StreamID)).Clauses(", 1), ""))
		t.Run("受けた列で、後の表を結合する", produces(lateralJoined(oneOutbox, "Join(q.Outbox, q.Outbox.ID.EqCol(first.ID))."+read), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Order の無い Limit", produces(lateralJoined("o.WithContext(ctx).Select(o.ALL).Limit(1)", read), "limit"))
		t.Run("同じ表の、外側の別名の ALL を選ぶ", produces(outerRow("Select(outer.ALL).Order(o.ID)"), "table"))
		t.Run("同じ表の、外側の別名の列で並べる", produces(outerRow("Select(o.ALL).Order(outer.ID)"), "table"))
		t.Run("中の Exists で行をロックする", produces("u := q.Outbox.As(\"u\")\n"+lateralJoined(oneOutbox+
			`.Where(gen.Exists(u.WithContext(ctx).Where(u.ID.EqCol(o.ID)).Clauses(clause.Locking{Strength: "UPDATE"})))`, read), "clause"))
		t.Run("中で行をロックする", produces(lateralJoined(oneOutbox+`.Clauses(clause.Locking{Strength: "UPDATE"})`, read), "clause"))
		t.Run("ALL でない列を選ぶ", produces(lateralJoined("o.WithContext(ctx).Select(o.EventType)", read), "scan"))
		t.Run("ALL のほかの列も選ぶ", produces(lateralJoined("o.WithContext(ctx).Select(o.ALL, o.EventType)", read), "scan"))
		t.Run("別の表の行を選ぶ", produces("s := q.RealtimeStreamSequence.As(\"s\")\n"+lateralJoined(
			"s.WithContext(ctx).Select(s.ALL)", "Where(gen.Exists("+oneOutbox+"))."+read,
		), "scan"))
		t.Run("DAO の操作でない副問い合わせ", produces(lateralJoined("nil", "Where(gen.Exists("+oneOutbox+"))."+read), "position"))
		t.Run("別名の無い表で受ける", produces("o := q.Outbox.As(\"o\")\n_, _ = "+
			`q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Clauses(daoexpr.JoinLateral(`+oneOutbox+", q.Outbox)).Find()", "position"))
		t.Run("前に結合していない表の列を、中で使う", produces("s := q.RealtimeStreamSequence.As(\"s\")\n"+lateralJoined(
			"o.WithContext(ctx).Select(o.ALL).Where(o.AggregateID.EqCol(s.StreamID))", "Join(s, s.StreamID.EqCol(first.AggregateID))."+read,
		), "unjoined"))
		t.Run("副問い合わせと同じ別名で受ける", produces(lateralJoined(
			"first.WithContext(ctx).Select(first.ALL).Order(first.ID).Limit(1)", "Where(gen.Exists("+oneOutbox+"))."+read,
		), "alias"))
		t.Run("LeftJoin した表の列を、中で使う", produces("s := q.RealtimeStreamSequence.As(\"s\")\no, first := q.Outbox.As(\"o\"), q.Outbox.As(\"first\")\n"+
			"var rows []struct{ EventType string `gorm:\"column:event_type\"` }\n"+
			`_ = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).LeftJoin(s, s.StreamID.EqCol(q.RealtimeStreamSequence.StreamID)).`+
			"Clauses(daoexpr.JoinLateral(o.WithContext(ctx).Select(o.ALL).Where(o.AggregateID.EqCol(s.StreamID)), first))."+read, "left-join"))
		t.Run("後に行のロックを足す", produces(lateralJoined(oneOutbox, `Clauses(clause.Locking{Strength: "UPDATE"}).`+read), "clause"))
		t.Run("行のロックの後に足す", produces("o, first := q.Outbox.As(\"o\"), q.Outbox.As(\"first\")\n"+
			"var rows []struct{ EventType string `gorm:\"column:event_type\"` }\n"+
			`_ = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Clauses(clause.Locking{Strength: "UPDATE"}, daoexpr.JoinLateral(`+oneOutbox+", first))."+read, "clause"))
		t.Run(
			"書き込みに使う",
			produces(
				"var err error\n_ = err\n"+strings.Replace(
					lateralJoined(oneOutbox, "Where(q.RealtimeStreamSequence.StreamID.Eq(name)).Delete()"),
					"_ = q.",
					"_, err = q.",
					1,
				),
				"method",
			),
		)
		t.Run(
			"主キーを Group に入れても、受けた表のほかの列は決まらない",
			produces(lateralJoined(oneOutbox, "Select(first.EventType).Group(first.ID).Scan(&rows)"), "aggregate"),
		)
		t.Run("部品の関数で絞る副問い合わせ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "clause", productRules(t, partOfID+partCaller+"first := q.Outbox.As(\"first\")\n_, _ = "+
				`q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Clauses(daoexpr.JoinLateral(`+
				"q.Outbox.WithContext(ctx).Select(q.Outbox.ALL).Where(p(q, id)...), first)).Find()\n}\n"))
		})
	})
}

func Test_operation_outputs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Select と条件の両方で外側の列を使う Exists で、書き込みの行を選ぶ", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			"Select(q.Outbox.ID).Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID)))).Delete()"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Select だけで外側の列を使う Exists で、書き込みの行を選ぶ", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Select(q.Outbox.ID))).Delete()",
		), "empty"))
		t.Run("Order だけで外側の列を使う Exists で、書き込みの行を選ぶ", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Order(q.Outbox.ID))).Delete()",
		), "empty"))
		t.Run("入れ子の Exists の Select だけで、書き込む表の列を使う", produces("s, u := q.RealtimeStreamSequence.As(\"s\"), q.Outbox.As(\"u\")\n_, "+outbox(
			"Where(gen.Exists(s.WithContext(ctx).Where(gen.Exists(u.WithContext(ctx).Select(q.Outbox.ID).Where(u.AggregateID.EqCol(s.StreamID)))))).Delete()",
		), "empty"))
		t.Run("Exists の並びの部品の関数だけで、書き込む表の列を使う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(
				t,
				"empty",
				productRules(t, "func by(q *query.Query) []field.Expr {\nvar out []field.Expr\nout = append(out, q.Outbox.ID)\nreturn out\n}\n"+
					"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+
					outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Order(by(q)...))).Delete()")+"\n}\n"),
			)
		})
	})
}

func Test_checker_keepOpen(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取りの行を、部品の関数で選ぶ In", selects(readRows+chosenRows+").Find()", ""))
		t.Run("読み取りの行を、部品の関数で選ぶ Exists", selects(readRows+foundRows+").Find()", ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外側の列を使わない Exists で、書き込みの行を選ぶ", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.Eq(name)))).Delete()",
		), "empty"))
		t.Run("書き込みの行を、部品の関数で選ぶ In", selects(readRows+chosenRows+").Delete()", "empty"))
		t.Run("書き込みの行を、部品の関数で選ぶ Exists", selects(readRows+foundRows+").Delete()", "empty"))
		t.Run("書き込みの行を選ぶ副問い合わせの中の、部品の関数で選ぶ Exists", selects(
			`q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(o.WithContext(ctx).Where(o.AggregateID.EqCol(q.RealtimeStreamSequence.StreamID), `+foundRows+"))).Delete()",
			"empty",
		))
		t.Run("書き込みの行を選ぶ Exists の中の、部品の関数で選ぶ In", selects(
			`q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).Where(gen.Exists(o.WithContext(ctx).Where(o.AggregateID.EqCol(q.RealtimeStreamSequence.StreamID), `+chosenRows+"))).Delete()",
			"empty",
		))
	})
}

func Test_checker_clausePartOf(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表に無い名前の型を返す", declared("type unlisted struct{ clause.Expression }\n"+
			"func F(rows *gorm.DB) clause.Expression { return unlisted{} }", "position,expr"))
		t.Run("daoexpr のほかのパッケージで、同じ形を書く", func(t *testing.T) {
			t.Parallel()
			decl := lateralType + "func (l lateral) Build(b clause.Builder) { b.WriteQuoted(l.name) }"
			assert.Empty(t, daoexprChecker(t, "rdb"+exprDir, decl).rules())
			assert.NotEmpty(t, daoexprChecker(t, "rdb/other", decl).rules())
		})
		t.Run("部品の型のほかの句を返す", declared("func F() clause.Expression { return clause.Expr{SQL: \"x\"} }", "expr"))
	})
}

func Test_checker_clauseCall(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"slices の、決めていない関数を呼ぶ",
			declared(lateralType+"func (l lateral) ModifyStatement(*gorm.Statement) { slices.Sort([]string{l.name}) }", "expr"),
		)
		t.Run("メソッドでない関数を呼ぶ", declared(lateralType+"func AddVar() {}\nfunc (l lateral) Build(clause.Builder) { AddVar() }", "expr"))
	})
}

func Test_checker_clauseDecl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"FROM に結合を足す",
			declared(
				lateralType+"func (l lateral) ModifyStatement(s *gorm.Statement) { var from clause.From; from.Joins = append(slices.Clip(from.Joins), clause.Join{}); s.AddClause(from) }",
				"",
			),
		)
		t.Run(
			"決めた文字列だけを書く",
			declared(lateralType+"func (l lateral) Build(b clause.Builder) { _, _ = b.WriteString(\") AS \"); b.WriteQuoted(l.name) }", ""),
		)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めていない文字列を書く", declared(lateralType+"func (l lateral) Build(b clause.Builder) { _, _ = b.WriteString(\" ON FALSE\") }", "expr"))
		t.Run("定数でない文字列を書く", declared(lateralType+"func (l lateral) Build(b clause.Builder) { _, _ = b.WriteString(l.name) }", "expr"))
		t.Run("FROM でない句を足す", declared(lateralType+"func (l lateral) ModifyStatement(s *gorm.Statement) { s.AddClause(clause.Where{}) }", "expr"))
		t.Run(
			"同じ名前の、自分のメソッドを呼ぶ",
			declared(lateralType+"func (l lateral) WriteQuoted(string) {}\nfunc (l lateral) Build(clause.Builder) { l.WriteQuoted(l.name) }", "expr"),
		)
		t.Run("決めていないメソッドを呼ぶ", declared(lateralType+"func (l lateral) ModifyStatement(s *gorm.Statement) { _ = s.Parse(nil) }", "expr"))
		t.Run("変数に入れた関数を呼ぶ", declared(lateralType+"func (l lateral) Build(b clause.Builder) { w := b.WriteString; _, _ = w(\") AS \") }", "expr"))
	})
}
