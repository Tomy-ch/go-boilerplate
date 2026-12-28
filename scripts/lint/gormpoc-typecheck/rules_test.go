package main

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	// row は、既定値のある列をすべて書いた行です。
	row = `model.Outbox{MessageID: uuid.UUID{}, Headers: "", Status: "", Attempts: 0, CreatedAt: t, NextAttemptAt: t}`
	// findNotIn は、ids を除いて読む操作です。
	findNotIn = `_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "f")).Where(q.Outbox.ID.NotIn(ids...)).Find()`
)

func Test_checker_literalRow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた値がそのまま残る変数", produces("x := &"+row+"\n"+outbox("Create(x)"), ""))
		t.Run("var で宣言した変数", produces("var x = "+row+"\n"+outbox("Create(&x)"), ""))
		t.Run("アドレスを渡す変数", produces("x := "+row+"\n"+outbox("Create(&x)"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後から別の行に替えた変数", produces("x := &"+row+"\nx = &model.Outbox{}\n"+outbox("Create(x)"), ruleDefault))
		t.Run("繰り返しで別の行に替えた変数", produces("x := &"+row+"\nfor _, x = range []*model.Outbox{nil} {}\n"+outbox("Create(x)"), ruleDefault))
		t.Run("ほかの変数にも入れた変数", produces("x := &"+row+"\ny := x\n*y = model.Outbox{}\n"+outbox("Create(x)"), ruleDefault))
		t.Run("並びにも入れた変数", produces("x := &"+row+"\nbox := []*model.Outbox{x}\n*box[0] = model.Outbox{}\n"+outbox("Create(x)"), ruleDefault))
		t.Run("鍵にも入れた変数", produces("x := &"+row+"\nm := map[*model.Outbox]bool{x: true}\n_ = m\n"+outbox("Create(x)"), ruleDefault))
		t.Run("アドレスを通して替えた変数", produces("x := &"+row+"\n*(&x) = &model.Outbox{}\n"+outbox("Create(x)"), ruleDefault))
		t.Run("後から中身を替えた変数", produces("x := &"+row+"\n*x = model.Outbox{}\n"+outbox("Create(x)"), ruleDefault))
	})
}

func Test_pointee(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アドレスなら中を、ほかはそのまま返す", func(t *testing.T) {
			t.Parallel()
			_, es := newChecker(t, "(&name)", "name", "-count")
			assert.IsType(t, &ast.Ident{}, pointee(es[0]))
			assert.Equal(t, []ast.Expr{es[1], es[2]}, []ast.Expr{pointee(es[1]), pointee(es[2])})
		})
	})
}

func Test_checker_created(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Select と一緒に使う", produces(outbox("Select(q.Outbox.ID).Create(&"+row+")"), ruleDefault))
		t.Run("Omit を分ける", produces(outbox("Omit(q.Outbox.ID).Omit(q.Outbox.LastError).Create(&"+row+")"), ruleDefault))
		t.Run("副問い合わせの Omit", produces("i := q.Outbox.As(\"i\")\n"+outbox("Where(gen.Exists(i.WithContext(ctx).Omit(i.MessageID))).Create(&"+
			strings.Replace(row, "MessageID: uuid.UUID{}, ", "", 1)+")"), ruleDefault))
		t.Run("列でないものを外す", produces(outbox("Omit(nil).Create(&"+row+")"), rulePosition))
		t.Run("別の表の列を外す", produces(outbox("Omit(q.RealtimeStreamSequence.StreamID).Create(&"+row+")"), ruleTable))
	})
}

func Test_checker_unset(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた列と外した列を除き、名前の順に返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, `&model.Outbox{Status: ""}`, "row")
			o := outboxOf(t, c)
			for _, name := range []string{"status", "headers", "attempts", "created_at"} {
				o.columns[name].hasDefault = true
			}
			c.op.omitted = []*column{o.columns["headers"]}
			assert.Equal(t, []string{"attempts", "created_at"}, c.unset(es[0], o))
			assert.Equal(t, []string{"attempts", "created_at", "status"}, c.unset(es[1], o))
		})
	})
}

func Test_checker_selects(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定でない名前と、列でないもの", produces("var r []struct{}\n"+outbox("Select(q.Outbox.ID.As(name), nil).Scan(&r)"), "scan,position"))
	})
}

func Test_isPlainName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英数字と _ だけの 63 文字まで", func(t *testing.T) {
			t.Parallel()
			got := make([]bool, 0, 6)
			for _, name := range []string{"aZ_09", strings.Repeat("a", 63), strings.Repeat("a", 64), "", `"x"`, "a.b"} {
				got = append(got, isPlainName(name))
			}
			assert.Equal(t, []bool{true, true, false, false, false, false}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run(
			"SQL での形が変わる表の別名",
			produces("o := q.Outbox.As(\"a.b\")\n_, _ = o.WithContext(driver.WithQueryName(ctx, \"f\")).Find()", "position,method,position"),
		)
	})
}

func Test_checker_omits(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読む操作で別の表の列を外す", produces("_, "+outbox("Omit(q.RealtimeStreamSequence.StreamID).Find()"), ruleTable))
	})
}

func Test_checker_productStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Select を重ねたら、後のものだけを見る", produces(scans("N int64 `gorm:\"column:id\"`", "q.Outbox.Status).Select(q.Outbox.ID"), ""))
	})
}

func scans(fields, columns string) string {
	return "var r []*struct{\n" + fields + "\n}\n" + outbox("Select("+columns+").Scan(&r)")
}

// readID は、id だけを受け取る変数の宣言です。
const readID = "var r []struct{\nN int64 `gorm:\"column:id\"`\n}\n"

func Test_checker_distinct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("選んだ列を受け取る", produces(readID+outbox("Distinct(q.Outbox.ID).Where(q.Outbox.ID.Eq(1)).Scan(&r)"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列が無い", produces("var r []struct{}\n"+outbox("Distinct().Scan(&r)"), ruleEmpty))
		t.Run("前の Select", produces(readID+outbox("Select(q.Outbox.ID).Distinct().Scan(&r)"), "empty,distinct"))
		t.Run("2 回目の Distinct", produces(readID+outbox("Distinct(q.Outbox.ID).Distinct().Scan(&r)"), "empty,distinct"))
		t.Run("受け取る項目と違う列", produces(readID+outbox("Distinct(q.Outbox.Status).Scan(&r)"), ruleScan))
		t.Run("別の名前を付けた列", produces(readID+outbox(`Distinct(q.Outbox.ID.As("id")).Scan(&r)`), "position,scan"))
		t.Run("結合していない表の列", produces("var r []struct{\nN string `gorm:\"column:stream_id\"`\n}\n"+
			outbox("Distinct(q.RealtimeStreamSequence.StreamID).Scan(&r)"), ruleUnjoined))
		t.Run("副問い合わせの中", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Distinct(q.RealtimeStreamSequence.StreamID))).Find()",
		), ruleDistinct))
	})
}

func Test_checker_finishDistinct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合して絞り、Scan で終える", produces(readID+outbox(
			"Distinct(q.Outbox.ID).Join(q.RealtimeStreamSequence, q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.OrderingKey))."+
				"Where(q.Outbox.ID.Eq(1)).Scan(&r)",
		), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後の Select", produces(readID+outbox("Distinct(q.Outbox.Status).Select(q.Outbox.ID).Scan(&r)"), ruleDistinct))
		t.Run("選んでいない列の並べ替え", produces(readID+outbox("Distinct(q.Outbox.ID).Order(q.Outbox.Status).Scan(&r)"), ruleDistinct))
		t.Run("行のロック", produces(readID+outbox(`Distinct(q.Outbox.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Scan(&r)`), ruleDistinct))
		t.Run("Scan のほかで終える", produces("_, "+outbox("Distinct(q.Outbox.ID).Find()"), ruleDistinct))
	})
}

func Test_checker_scan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英大文字の名前", produces(scans("N int64 `gorm:\"column:ID\"`", `q.Outbox.ID.As("ID")`), ""))
		t.Run("名前を付けない列", produces(scans("N int64 `gorm:\"column:id\"`", "q.Outbox.ID"), ""))
		t.Run("表の全部の列", produces(scans("model.Outbox", "q.Outbox.ALL"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型が違う", produces(scans("N string `gorm:\"column:id\"`", "q.Outbox.ID"), ruleScan))
		t.Run("名前が違う", produces(scans("N int64 `gorm:\"column:n\"`", "q.Outbox.ID"), ruleScan))
		t.Run("読み込まない指定のある項目", produces(scans("N int64 `gorm:\"column:id;-\"`", "q.Outbox.ID"), ruleScan))
		t.Run("モデルと同じ形の別の型", produces("type Copy model.Outbox\nvar r []struct{ Copy }\n"+outbox("Select(q.Outbox.ALL).Scan(&r)"), ruleScan))
		t.Run("タグを区切る文字のある名前", produces(scans("N int64 `gorm:\"column:id;-\"`", `q.Outbox.ID.As("id;-")`), "scan,scan"))
		t.Run("外から見えない埋め込み", produces("type outbox = model.Outbox\nvar r []struct{ outbox }\n"+outbox("Select(q.Outbox.ALL).Scan(&r)"), ruleScan))
		t.Run("何も選ばない", produces(scans("", ""), ruleEmpty))
		t.Run("アドレスでない受け取る先", produces("var r []struct{\nN int64 `gorm:\"column:id\"`\n}\n"+outbox("Select(q.Outbox.ID).Scan(r)"), ruleScan))
		t.Run("Select が無い", produces("var r []struct{}\n"+outbox("Scan(&r)"), ruleScan))
		t.Run("外から見えない項目", produces(scans("n int64 `gorm:\"column:id\"`", "q.Outbox.ID"), ruleScan))
		t.Run("Find で受け取る", produces("_, "+outbox("Select(q.Outbox.ALL).Find()"), ruleScan))
		t.Run("受け取る項目が足りない", produces(scans("", "q.Outbox.ID"), ruleScan))
	})
}

func Test_repeated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の列とも比べ、2 回目の名前を返す", func(t *testing.T) {
			t.Parallel()
			all := selected{table: &table{columns: map[string]*column{"a": {}, "b": {}}}}
			assert.Equal(t, "b", repeated([]selected{all, {col: &column{}, name: "b"}}))
			assert.Empty(t, repeated([]selected{all, {col: &column{}, name: "c"}}))
		})
	})
}

func Test_rowOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("構造体か、その並びのアドレスから構造体を返す", func(t *testing.T) {
			t.Parallel()
			c, es := newChecker(t, "row", "&[]model.Outbox{}", "&[]*model.Outbox{}", "&name")
			model := outboxOf(t, c).model
			assert.Equal(t, []bool{true, true, true, false}, verdicts(es, func(e ast.Expr) bool { return rowOf(c.typeOf(e)) == model }))
		})
	})
}

func excluding(cond, body string) string {
	return "if " + cond + " {\n" + body + "\n" + findNotIn + "\n}"
}

func Test_checker_guards(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空でないと確かめた一覧", produces(excluding("len(ids) > 0", ""), ""))
		t.Run("関数リテラルが読むだけの一覧", produces("ids = append(ids, 1)\n_ = func() { _ = ids }\nif len(ids) > 0 {\n"+findNotIn+"\n}", ""))
		t.Run("関数リテラルが引数で受け取る一覧", produces("go func(ids []int64) {\nif len(ids) > 0 {\n"+findNotIn+"\n}\n}(ids)\nids = nil", ""))
	})
}

func Test_checker_filled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの条件も満たすとき", produces(excluding(`name != "" && len(ids) > 0`, ""), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片方だけ満たせばよいとき", produces(excluding(`name != "" || len(ids) > 0`, ""), ruleNotIn))
		t.Run("0 より大きいかを見ていない", produces(excluding("len(ids) > -1", ""), ruleNotIn))
		t.Run("長さでないもの", produces(excluding("cap(ids) > 0", ""), ruleNotIn))
		t.Run("引数の無い呼び出し", produces(excluding("time.Now().Day() > 0", ""), ruleNotIn))
		t.Run("文字列と比べる", produces(excluding(`string(name) > ""`, ""), ruleNotIn))
		t.Run("比べていない", produces(excluding("true", ""), ruleNotIn))
	})
}

func Test_checker_changes(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("代入", produces(excluding("len(ids) > 0", "ids = nil"), ruleNotIn))
		t.Run("繰り返しの変数", produces(excluding("len(ids) > 0", "for _, ids = range [][]int64{nil} {}"), ruleNotIn))
	})
}

func Test_checker_shared(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("アドレスを取った一覧", produces(excluding("len(ids) > 0", "_ = &ids"), ruleNotIn))
		t.Run("関数リテラルが外から使い、外で替える一覧", produces("go func() {\nif len(ids) > 0 {\n"+findNotIn+"\n}\n}()\nids = nil", ruleNotIn))
		t.Run("関数リテラルの中で替える一覧", produces("reset := func() { ids = nil }\nif len(ids) > 0 {\nreset()\n"+findNotIn+"\n}", ruleNotIn))
	})
}

func Test_checker_filledList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が無い", produces("_, "+outbox("Where(q.Outbox.ID.NotIn()).Find()"), ruleEmpty))
		t.Run("後で動く関数リテラルの中", produces("if len(ids) > 0 {\ndefer func() {\n"+findNotIn+"\n}()\n}\nids = nil", ruleNotIn))
		t.Run("パッケージの変数", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ruleNotIn, productRules(t, "var ids []int64\nfunc f(ctx context.Context, db *gorm.DB) {\nq := query.Use(db)\n"+
				"if len(ids) > 0 {\n"+findNotIn+"\n}\n}"))
		})
		t.Run("一覧の一部", produces("if len(ids) > 0 {\n_, "+outbox("Where(q.Outbox.ID.NotIn(ids[:0]...)).Find()")+"\n}", ruleNotIn))
		t.Run("その場に並べた値", produces("_, "+outbox("Where(q.Outbox.ID.NotIn(1, 2)).Find()"), ""))
	})
}

func Test_checker_queryName(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が無い", produces(`_, _ = q.Outbox.WithContext(ctx).Find()`, ruleName))
		t.Run("空の名前", produces(`_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, "")).Find()`, ruleName))
		t.Run("副問い合わせの中で動かす別の操作", produces("i := q.Outbox.As(\"i\")\n_, "+outbox("Where(gen.Exists(i.WithContext(ctx).Limit(func() int {\n"+
			"_, _ = q.Outbox.WithContext(ctx).Find()\nreturn 1\n}()))).Find()"), ruleName))
		t.Run("実行時の値", produces(`_, _ = q.Outbox.WithContext(driver.WithQueryName(ctx, name)).Find()`, ruleName))
		t.Run("別の関数", produces(`_, _ = q.Outbox.WithContext(context.WithValue(ctx, name, "f")).Find()`, ruleName))
	})
}
