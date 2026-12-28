package main

import "testing"

// setting は、Outbox の操作で e を代入する文です。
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
		t.Run("条件の位置", produces("_, "+outbox("Where(q.Outbox.ID.Eq(1)).Select(daoexpr.ValueOrNull(q.Outbox.LastError, &name)).Find()"), "position"))
		t.Run("操作の外", produces(`_ = daoexpr.ValueOrNull(q.Outbox.LastError, &name)`, "position"))
	})
}

func Test_checker_setSubquery(t *testing.T) {
	t.Parallel()

	const sub = "q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID)"
	const matched = sub + ".Where(q.RealtimeStreamSequence.StreamID.Eq(name))"
	set := func(columns, query string) string {
		return setting("q.Outbox.Columns(" + columns + ").Set(" + query + ")")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 列に、同じ型の 1 列を選ぶ副問い合わせ", produces(set("q.Outbox.Status", matched), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 列", produces(set("q.Outbox.Status, q.Outbox.LastError", matched), "position"))
		t.Run("Where の無い副問い合わせ", produces(set("q.Outbox.Status", sub), "empty"))
		t.Run("型の違う列", produces(set("q.Outbox.CreatedAt", matched), "col-type"))
		t.Run("別の表の列", produces(set("q.RealtimeStreamSequence.StreamID", matched), "table"))
		t.Run("Select の無い副問い合わせ", produces(set("q.Outbox.Status",
			"q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.Eq(name))"), "scan"))
		t.Run("DAO の操作でない副問い合わせ", produces(set("q.Outbox.Status", "nil"), "position"))
	})
}
