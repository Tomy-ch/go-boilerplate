package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func setting(e string) string {
	return "_, " + outbox("Where(q.Outbox.ID.Eq(1)).UpdateSimple("+e+")")
}

func Test_checker_assigned(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作の表の列", produces(setting(`q.Outbox.Status.Value(name)`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表の列", produces(setting(`q.RealtimeStreamSequence.StreamID.Value(name)`), "table"))
		t.Run("DB が値を決める列", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.Status")
			o := outboxOf(t, c)
			o.columns["status"].readOnly = true
			assert.Nil(t, c.assigned(es[0], o, false))
			assert.Equal(t, []string{ruleMethod}, c.rules())
		})
	})
}

func Test_checker_wantNullable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を入れられる列", produces(setting(`q.Outbox.LastError.Null()`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を入れられない列", produces(setting(`q.Outbox.Status.Null()`), "nil"))
	})
}

func Test_checker_valueOrNull(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を入れられる列と、そのモデルの型の値", produces(setting(`daoexpr.ValueOrNull(q.Outbox.LastError, &name)`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL を入れられない列", produces(setting(`daoexpr.ValueOrNull(q.Outbox.Status, &name)`), "nil,value-type"))
		t.Run("別の表の列", produces(setting(`daoexpr.ValueOrNull(q.RealtimeStreamSequence.StreamID, &name)`), "table"))
		t.Run("自作の列", produces(setting(`daoexpr.ValueOrNull(field.NewString("outbox", "last_error"), &name)`), "position"))
		t.Run("型引数を書いた呼び出し", produces(setting(`daoexpr.ValueOrNull[string](q.Outbox.LastError, &name)`), "position"))
		t.Run("条件の位置", produces("_, "+outbox("Where(daoexpr.ValueOrNull(q.Outbox.LastError, &name)).Find()"), "position"))
		t.Run("選ぶ列の位置", produces("_, "+outbox("Where(q.Outbox.ID.Eq(1)).Select(daoexpr.ValueOrNull(q.Outbox.LastError, &name)).Find()"), "position"))
		t.Run("操作の外", produces(`_ = daoexpr.ValueOrNull(q.Outbox.LastError, &name)`, "position"))
	})
}

func Test_checker_setSubquery(t *testing.T) {
	t.Parallel()

	const sub = "q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID)"
	const matched = sub + ".Where(q.RealtimeStreamSequence.StreamID.Eq(name))"
	selecting := func(columns string) string {
		return strings.Replace(matched, "Select(q.RealtimeStreamSequence.StreamID)", "Select("+columns+")", 1)
	}
	set := func(columns, query string) string {
		return setting("q.Outbox.Columns(" + columns + ").Set(" + query + ")")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 列に、同じ型の 1 列を選ぶ副問い合わせ", produces(set("q.Outbox.Status", matched), ""))
		t.Run("Order に部品の関数を展開する副問い合わせ", func(t *testing.T) {
			t.Parallel()
			ordered := set("q.Outbox.Status", matched+".Order(p(q)...).Limit(1)")
			assert.Empty(t, productRules(t, "func p(q *query.Query) []field.Expr {\nvar out []field.Expr\n"+
				"out = append(out, q.RealtimeStreamSequence.StreamID)\nreturn out\n}\n"+
				"func f(ctx context.Context, db *gorm.DB, name string) {\nq := query.Use(db)\n"+ordered+"\n}\n"))
		})
		t.Run("更新する表の列を選ぶ副問い合わせ", produces(set("q.Outbox.LastError", selecting("q.Outbox.Status")), ""))
		t.Run("更新する表の列で絞る副問い合わせ", produces(set("q.Outbox.Status",
			sub+".Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey))"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 列", produces(set("q.Outbox.Status, q.Outbox.LastError", matched), "position"))
		t.Run("別の表の Columns", produces(setting("q.RealtimeStreamSequence.Columns(q.Outbox.Status).Set("+matched+")"), "position"))
		t.Run("Where の無い副問い合わせ", produces(set("q.Outbox.Status", sub), "empty"))
		t.Run("Where が空の副問い合わせ", produces(set("q.Outbox.Status", sub+".Where()"), "empty"))
		t.Run("Where に部品の関数を展開する副問い合わせ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "empty", productRules(t, "func p(q *query.Query) []gen.Condition {\nvar out []gen.Condition\nreturn out\n}\n"+
				"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n"+set("q.Outbox.Status", sub+".Where(p(q)...)")+"\n}\n"))
		})
		t.Run("どの問い合わせにも無い表の列で絞る副問い合わせ", produces(set("q.Outbox.Status",
			sub+".Where(q.RealtimeStreamSequence.StreamID.EqCol(q.IdempotencyKey.Scope))"), "unjoined"))
		t.Run(
			"2 列を選ぶ副問い合わせ",
			produces(set("q.Outbox.Status", selecting("q.RealtimeStreamSequence.StreamID, q.RealtimeStreamSequence.LastSequence")), "scan"),
		)
		t.Run("ALL を選ぶ副問い合わせ", produces(set("q.Outbox.Status", selecting("q.RealtimeStreamSequence.ALL")), "scan"))
		t.Run("Go の型は同じで、DB の型が違う列", produces(set("q.Outbox.Payload", matched), "col-type"))
		t.Run("型の違う列", produces(set("q.Outbox.CreatedAt", matched), "col-type"))
		t.Run("別の表の列", produces(set("q.RealtimeStreamSequence.StreamID", matched), "table"))
		t.Run("Select の無い副問い合わせ", produces(set("q.Outbox.Status",
			"q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.Eq(name))"), "scan"))
		t.Run("DAO の操作でない副問い合わせ", produces(set("q.Outbox.Status", "nil"), "position"))
	})
}

func Test_checker_inSubquery(t *testing.T) {
	t.Parallel()

	const from = "o.WithContext(ctx).Select(o.ID)"
	const old = from + ".Where(o.CreatedAt.Lt(t))"
	in := func(columns, query string) string {
		return "o := q.Outbox.As(\"o\")\n_, " + outbox("Where("+columns+".In("+query+")).Delete()")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ表の別名から、件数を限って選ぶ副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)", old+".Order(o.CreatedAt).Limit(3)"), ""))
		t.Run("Count を使うファイルの、別の表の副問い合わせ", produces("_, "+outbox("Count()\n_, ")+outbox("Where(q.Outbox.Columns(q.Outbox.AggregateID).In("+
			"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.Eq(name)))).Delete()"), ""))
		t.Run("条件で外側の列を使う副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)", from+".Where(o.EventType.EqCol(q.Outbox.EventType))"), ""))
		t.Run("選んだ行をロックする副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)",
			old+`.Order(o.ID).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}})`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 列", produces(in("q.Outbox.Columns(q.Outbox.ID, q.Outbox.Status)", old), "position"))
		t.Run("別の表の Columns", produces(in("q.RealtimeStreamSequence.Columns(q.Outbox.ID)", old), "table"))
		t.Run("Where の無い副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)", from), "empty"))
		t.Run("外側の列を選ぶ副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)", "o.WithContext(ctx).Select(q.Outbox.ID).Where(o.ID.Eq(1))"), "table"))
		t.Run("外側の列を別の名前で選ぶ副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)",
			`o.WithContext(ctx).Select(q.Outbox.ID.As("id")).Where(o.ID.Eq(1))`), "table"))
		t.Run("外側の列で並べる副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.ID)", old+".Order(q.Outbox.CreatedAt.Desc()).Limit(3)"), "table"))
		t.Run("部品の関数で並べる副問い合わせ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "limit", productRules(t, "func p(q *query.Query) []field.Expr {\nvar out []field.Expr\nreturn out\n}\n"+
				"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n_, "+outbox("Where(q.Outbox.Columns(q.Outbox.AggregateID).In("+
				"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.IsNotNull())."+
				"Order(q.RealtimeStreamSequence.StreamID).Order(p(q)...))).Delete()")+"\n}\n"))
		})
		t.Run("部品の関数の中の In", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, productRules(t, "func p(q *query.Query, ctx context.Context) []gen.Condition {\nvar out []gen.Condition\n"+
				"out = append(out, q.Outbox.Columns(q.Outbox.AggregateID).In("+
				"q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.IsNotNull())))\nreturn out\n}\n"), rulePosition)
		})
		t.Run("Order の無い Limit", produces(in("q.Outbox.Columns(q.Outbox.ID)", old+".Limit(3)"), "limit"))
		t.Run("型の違う列", produces(in("q.Outbox.Columns(q.Outbox.Status)", old), "col-type"))
		t.Run("NULL になり得る列を選ぶ副問い合わせ", produces(in("q.Outbox.Columns(q.Outbox.Status)",
			"o.WithContext(ctx).Select(o.LastError).Where(o.ID.Eq(1))"), "nil"))
		t.Run("外側と同じ名前の表", produces("_, "+outbox("Where(q.Outbox.Columns(q.Outbox.ID).In("+
			"q.Outbox.WithContext(ctx).Select(q.Outbox.ID).Where(q.Outbox.ID.Eq(1)))).Delete()"), "alias"))
		t.Run("DAO の操作でない副問い合わせ", produces("_, "+outbox("Where(q.Outbox.Columns(q.Outbox.ID).In(nil)).Delete()"), "position"))
	})
}
