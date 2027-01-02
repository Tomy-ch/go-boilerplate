package main

import (
	"go/types"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	countRow  = "var rows []struct{ N int64 `gorm:\"column:n\"` }\n"
	statusRow = "var rows []struct{ Status string `gorm:\"column:status\"`; N int64 `gorm:\"column:n\"` }\n"
)

const selectStream = "Select(q.RealtimeStreamSequence.StreamID)"

func counted(row, rest string) string {
	return row + outbox(rest+".Scan(&rows)")
}

func leftJoined(streamID, rest string) string {
	return "var rows []struct{ StreamID " + streamID + " `gorm:\"column:stream_id\"` }\n" + outbox(
		"LeftJoin(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey))."+rest+".Scan(&rows)",
	)
}

func Test_checker_aggregate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の件数", produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n"))`), ""))
		t.Run("重複を除いた件数", produces(counted(countRow, `Select(q.Outbox.EventType.Distinct().Count().As("n"))`), ""))
		t.Run("Group と整数の列の合計", produces(counted(
			statusRow,
			`Select(q.Outbox.Status, q.Outbox.Attempts.Sum().As("n")).Group(q.Outbox.Status).Order(q.Outbox.Attempts.Sum().Desc(), q.Outbox.Status)`,
		), ""))
		t.Run("別名と Not と一緒に使う件数", produces(countRow+`o, earlier := q.Outbox.As("o"), q.Outbox.As("earlier")
_ = o.WithContext(driver.WithQueryName(ctx, "f")).Select(o.ID.Count().As("n")).Where(o.OrderingKey.IsNotNull()).
	Not(gen.Exists(earlier.WithContext(ctx).Select(earlier.ID).Where(earlier.OrderingKey.EqCol(o.OrderingKey)))).Scan(&rows)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の無い件数", produces(counted(countRow, `Select(q.Outbox.ID.Count())`), "position,scan"))
		t.Run("加工した列の件数", produces(counted(countRow, `Select(q.Outbox.Status.Lower().Count().As("n"))`), "position,scan"))
		t.Run("すべての列の件数", produces(counted(countRow, `Select(q.Outbox.ALL.Count().As("n"))`), "position,scan"))
		t.Run("条件に書いた件数", produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Where(q.Outbox.ID.Count().Gt(1))`), "position"))
		t.Run("bigint の合計", produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Sum().As("n")).Group(q.Outbox.Status)`), "aggregate"))
		t.Run("NULL になり得る列の合計", produces("var rows []struct{ Scope string `gorm:\"column:scope\"`; N int64 `gorm:\"column:n\"` }\n"+
			`_ = q.IdempotencyKey.WithContext(driver.WithQueryName(ctx, "f")).Select(q.IdempotencyKey.Scope, q.IdempotencyKey.ResponseStatus.Sum().As("n")).
Group(q.IdempotencyKey.Scope).Scan(&rows)`, "aggregate"))
		t.Run("重複を除いた合計", produces(counted(statusRow,
			`Select(q.Outbox.Status, q.Outbox.Attempts.Distinct().Sum().As("n")).Group(q.Outbox.Status)`), "position,scan"))
		t.Run("Group の無い合計", produces(counted(countRow, `Select(q.Outbox.Attempts.Sum().As("n"))`), "aggregate"))
		t.Run("副問い合わせの中の件数", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			`Select(q.RealtimeStreamSequence.StreamID.Count().As("n")).Where(q.RealtimeStreamSequence.StreamID.Eq(name)))).Find()`), "aggregate"))
	})
}

func Test_checker_sumPart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Group の無い合計", produces(counted(countRow, `Select(daoexpr.SumBigint(q.Outbox.ID).As("n"))`), ""))
		t.Run("Group の無い合計を、構造体 1 つで受け取る", produces("var row struct{ N int64 `gorm:\"column:n\"` }\n"+
			outbox(`Select(daoexpr.SumBigint(q.Outbox.ID).As("n")).Scan(&row)`), ""))
		t.Run("合計での並び", produces(counted(statusRow, `Select(q.Outbox.Status, daoexpr.SumBigint(q.Outbox.ID).As("n")).
Group(q.Outbox.Status).Order(daoexpr.SumBigint(q.Outbox.ID).Desc(), q.Outbox.Status)`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件の部品", produces("_, "+outbox(`Select(daoexpr.EqAny(q.Outbox.ID, []int64{1}).As("n")).Find()`), "position"))
		t.Run("形が同じ、ほかのパッケージの関数", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, productRules(t, "func sum(c field.Int64) field.Field { return field.Field{} }\n"+
				"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n"+counted(countRow, `Select(sum(q.Outbox.ID).As("n"))`)+"\n}\n"), "scan")
		})
		t.Run("操作の外", produces("_ = daoexpr.SumBigint(q.Outbox.ID)", "position"))
	})
}

func Test_checker_aggregatePart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL になり得る列は、値の型で受け取る", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.ID")
			_, col := c.columnOf(es[0])
			require.NotNil(t, col)
			col.model = types.NewPointer(types.Typ[types.Int64])
			got, result := c.aggregatePart(es[0], es)
			assert.Same(t, col, got)
			assert.Equal(t, types.Typ[types.Int64], result)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の無い合計", produces(counted(countRow, `Select(daoexpr.SumBigint(q.Outbox.ID))`), "position,scan"))
		t.Run("合計の型と違う項目", produces(counted("var rows []struct{ N int32 `gorm:\"column:n\"` }\n",
			`Select(daoexpr.SumBigint(q.Outbox.ID).As("n"))`), "scan"))
		t.Run("加工した列", produces(counted(countRow, `Select(daoexpr.SumBigint(q.Outbox.ID.Add(1)).As("n"))`), "position,scan"))
		t.Run(
			"文で使っていない表の列",
			produces(
				counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Order(daoexpr.SumBigint(q.RealtimeStreamSequence.LastSequence))`),
				"unjoined",
			),
		)
		t.Run("条件に書いた合計", produces("_, "+outbox(`Where(daoexpr.SumBigint(q.Outbox.ID).IsNull()).Find()`), "position"))
		t.Run("Group の無い操作の、合計でない列", produces(counted(statusRow, `Select(q.Outbox.Status, daoexpr.SumBigint(q.Outbox.ID).As("n"))`), "aggregate"))
		t.Run("副問い合わせの中の合計", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			`Select(daoexpr.SumBigint(q.RealtimeStreamSequence.LastSequence).As("n")).Where(q.RealtimeStreamSequence.StreamID.Eq(name)))).Find()`), "aggregate"))
	})
}

func Test_isSum(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("合計の部品の戻り値だけを、合計とみなす", func(t *testing.T) {
			t.Parallel()
			for result, want := range map[string]bool{"field.Field": true, "field.Expr": false, "field.Int64": false} {
				_, sig := exprFunc(t, daoexprChecker(t, "rdb"+exprDir, "func F() (e "+result+") { return e }"))
				assert.Equal(t, want, isSum(resultOf(sig)), result)
			}
		})
	})
}

func multiplied(amount, quantity, args string) string {
	return "func F(c " + amount + ", n " + quantity + ") field.Field {\n" +
		`return field.NewUnsafeFieldRaw("COALESCE(SUM(? * ?), 0)::NUMERIC", ` + args + ") }"
}

func Test_checker_sumDecl(t *testing.T) {
	t.Parallel()

	const amount, both = "field.ValuerNumber[decimal.Decimal]", "c.RawExpr(), n.RawExpr()"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("掛けた列の合計", declared(multiplied(amount, "field.Int32", both), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("合計できない型の列", declared(multiplied("field.ValuerNumber[uuid.UUID]", "field.Int32", both), "expr"))
		t.Run("掛けられない型の列", declared(multiplied(amount, "field.String", both), "expr"))
		t.Run("同じ列を 2 回使う", declared(multiplied(amount, "field.Int32", "c.RawExpr(), c.RawExpr()"), "expr"))
		t.Run(
			"使わない列がある",
			declared(`func F(c, n field.Int64) field.Field { return field.NewUnsafeFieldRaw("COALESCE(SUM(?), 0)::BIGINT", c.RawExpr()) }`, "expr"),
		)
		t.Run(
			"引数の足りない合計",
			declared(`func F(c field.Int64) field.Field { return field.NewUnsafeFieldRaw("COALESCE(SUM(?), 0)::BIGINT") }`, "expr,expr"),
		)
		t.Run("列でない引数", declared(`func F(v int64) field.Field { return field.NewUnsafeFieldRaw("COALESCE(SUM(?), 0)::BIGINT", v) }`, "expr"))
		t.Run(
			"列の型と違う結果の型",
			declared(`func F(c field.Int64) field.Field { return field.NewUnsafeFieldRaw("COALESCE(SUM(?), 0)::NUMERIC", c.RawExpr()) }`, "expr"),
		)
	})
}

func Test_checker_finishAggregate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Group の列と件数の並び順", produces(counted(statusRow,
			`Select(q.Outbox.Status, q.Outbox.ID.Count().As("n")).Group(q.Outbox.Status).Order(q.Outbox.Status, q.Outbox.ID.Count())`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Group の結果を、1 行だけ受け取る", produces("var rows struct{ Status string `gorm:\"column:status\"` }\n"+
			outbox(`Select(q.Outbox.Status).Group(q.Outbox.Status).Scan(&rows)`), "scan"))
		t.Run("Group だけの操作の、行のロック", produces(counted("var rows []struct{ Status string `gorm:\"column:status\"` }\n",
			`Select(q.Outbox.Status).Group(q.Outbox.Status).Clauses(clause.Locking{Strength: "UPDATE"})`), "aggregate"))
		t.Run("行のロック", produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Clauses(clause.Locking{Strength: "UPDATE"})`), "aggregate"))
		t.Run("Group の無い操作の、集計でない列", produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Count().As("n"))`), "aggregate"))
		t.Run("Find で終える", produces("_, "+outbox(`Select(q.Outbox.Status).Group(q.Outbox.Status).Find()`), "aggregate"))
		t.Run("部品の関数の並び順", func(t *testing.T) {
			t.Parallel()
			assert.Equal(
				t,
				"aggregate",
				productRules(t, "func p(q *query.Query) []field.Expr {\nvar out []field.Expr\nout = append(out, q.Outbox.EventType)\nreturn out\n}\n"+
					"func f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n"+
					counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Group(q.Outbox.Status).Order(q.Outbox.Status).Order(p(q)...)`)+"\n}\n"),
			)
		})
	})
}

func Test_checker_leftJoin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("右の表の列で、さらに LeftJoin する", produces(leftJoined("*string", selectStream+
			".LeftJoin(q.IdempotencyKey, q.IdempotencyKey.Scope.EqCol(q.RealtimeStreamSequence.StreamID))"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("右の表の ALL", produces("var rows []struct{ model.RealtimeStreamSequence }\n"+outbox(
			"LeftJoin(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey)).Select(q.RealtimeStreamSequence.ALL).Scan(&rows)",
		), "scan"))
		t.Run("後の Join に右の表の列", produces(leftJoined("*string", selectStream+
			".Join(q.IdempotencyKey, q.IdempotencyKey.Scope.EqCol(q.RealtimeStreamSequence.StreamID))"), "left-join"))
		t.Run("条件の無い LeftJoin", produces(leftJoined("*string", "LeftJoin(q.IdempotencyKey)."+selectStream), "empty"))
		t.Run(
			"Find で終える",
			produces(
				"_, "+outbox("LeftJoin(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey)).Find()"),
				"left-join",
			),
		)
		t.Run("副問い合わせの LeftJoin", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			"LeftJoin(q.IdempotencyKey, q.IdempotencyKey.Scope.EqCol(q.RealtimeStreamSequence.StreamID)).Where(q.RealtimeStreamSequence.StreamID.Eq(name)))).Find()"), "left-join"))
	})
}

func Test_isNullable(t *testing.T) {
	t.Parallel()

	assert.True(t, isNullable(&column{model: types.NewPointer(types.Typ[types.String])}))
	assert.False(t, isNullable(&column{model: types.Typ[types.String]}))
}

func Test_table_identifiedBy(t *testing.T) {
	t.Parallel()

	both := &table{columns: map[string]*column{"a": {isKey: true}, "b": {isKey: true}, "c": {}}}
	assert.True(t, both.identifiedBy(2))
	assert.False(t, both.identifiedBy(1))
	assert.False(t, (&table{columns: map[string]*column{"c": {}}}).identifiedBy(0))
}

func Test_isKeyTag(t *testing.T) {
	t.Parallel()

	assert.True(t, isKeyTag(`gorm:"column:id;type:uuid;primaryKey"`))
	assert.False(t, isKeyTag(`gorm:"column:name;type:text;not null"`))
}

func Test_checker_group(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"集計の無い Group",
			produces(counted("var rows []struct{ Status string `gorm:\"column:status\"` }\n", `Select(q.Outbox.Status).Group(q.Outbox.Status)`), ""),
		)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の Group", produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Group()`), "empty"))
		t.Run("加工した列の Group", produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Group(q.Outbox.Status.Lower())`), "position"))
		t.Run("副問い合わせの Group", produces("_, "+outbox("Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx)."+
			"Where(q.RealtimeStreamSequence.StreamID.Eq(name)).Group(q.RealtimeStreamSequence.StreamID))).Find()"), "aggregate"))
		t.Run(
			"すべての列の Group",
			produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Count().As("n")).Group(q.Outbox.ALL)`), "position,aggregate"),
		)
	})
}

func Test_checker_isGrouped(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"主キーで決まる列",
			produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Count().As("n")).Group(q.Outbox.ID).Order(q.Outbox.CreatedAt)`), ""),
		)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 列の主キーの片方を 2 回", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "o.ID", "o.ID", "o.EventType", "o.CreatedAt")
			_, second := c.columnOf(es[2])
			require.NotNil(t, second)
			second.isKey = true
			c.op.groups = es[:2]
			assert.False(t, c.isGrouped(es[3]))
			c.op.groups = es[:3]
			assert.True(t, c.isGrouped(es[3]))
		})
		t.Run(
			"Group に無い列",
			produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Count().As("n")).Group(q.Outbox.EventType)`), "aggregate"),
		)
		t.Run("別の表の主キー", produces(counted(statusRow, `Select(q.Outbox.Status, q.Outbox.ID.Count().As("n")).
Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey)).Group(q.RealtimeStreamSequence.StreamID)`), "aggregate"))
	})
}

func Test_checker_columnOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主キーで決まる表のすべての列", produces("var rows []struct{ model.Outbox; N int64 `gorm:\"column:n\"` }\n"+
			outbox(`Select(q.Outbox.ALL, q.Outbox.ID.Count().As("n")).Group(q.Outbox.ID).Scan(&rows)`), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"Group に無い並び順",
			produces(counted(countRow, `Select(q.Outbox.ID.Count().As("n")).Group(q.Outbox.Status).Order(q.Outbox.EventType)`), "aggregate"),
		)
	})
}

func Test_checker_fromLeft(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"右の表の列の件数",
			produces(countRow+outbox("LeftJoin(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey), "+
				`q.RealtimeStreamSequence.LastSequence.Gt(1)).Select(q.RealtimeStreamSequence.StreamID.Count().As("n")).Scan(&rows)`), ""),
		)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("右の表の列の合計", produces("var rows []struct{ ID int64 `gorm:\"column:id\"`; N int64 `gorm:\"column:n\"` }\no := q.Outbox.As(\"o\")\n"+
			outbox(
				"LeftJoin(o, o.ID.EqCol(q.Outbox.ID))."+`Select(q.Outbox.ID, o.Attempts.Sum().As("n")).Group(q.Outbox.ID).Scan(&rows)`,
			), "aggregate"))
	})
}

func Test_checker_received(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("合計の部品の結果を、部品の決めた型で受け取る", func(t *testing.T) {
			t.Parallel()
			c, _ := newChecker(t, "o.ID")
			assert.Equal(t, types.Typ[types.String], c.received(selected{result: types.Typ[types.String]}))
		})
		t.Run("右の表の列を、NULL を受け取れる型で受け取る", produces(leftJoined("*string", selectStream+".Where(q.Outbox.ID.Eq(1))"), ""))
		t.Run("右の表の、もともと NULL になり得る列", produces("var rows []struct{ LastError *string `gorm:\"column:last_error\"` }\n"+
			`_ = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "f")).LeftJoin(q.Outbox, q.Outbox.OrderingKey.EqCol(q.RealtimeStreamSequence.StreamID)).
Select(q.Outbox.LastError).Scan(&rows)`, ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("右の表の列を、NULL を受け取れない型で受け取る", produces(leftJoined("string", selectStream), "scan"))
		t.Run("件数を違う型で受け取る", produces(counted("var rows []struct{ N int32 `gorm:\"column:n\"` }\n", `Select(q.Outbox.ID.Count().As("n"))`), "scan"))
	})
}

func Test_checker_finishLeftJoin(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行のロック", produces(leftJoined("*string", selectStream+`.Clauses(clause.Locking{Strength: "UPDATE"})`), "left-join"))
		t.Run("Where に右の表の列", produces(leftJoined("*string", selectStream+".Where(q.RealtimeStreamSequence.LastSequence.Gt(1))"), "left-join"))
		t.Run("Not に右の表の列", produces(leftJoined("*string", selectStream+".Not(q.RealtimeStreamSequence.LastSequence.Gt(1))"), "left-join"))
		t.Run("書き込みの前", produces("_, "+outbox("LeftJoin(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey))."+
			"Where(q.Outbox.ID.Eq(1)).Delete()"), "left-join"))
	})
}
