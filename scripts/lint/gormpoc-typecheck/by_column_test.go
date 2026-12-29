package main

import "testing"

const columnwise = "Clauses(daoexpr.InsertByColumn())."

func Test_checker_byColumn(t *testing.T) {
	t.Parallel()

	const rows = "rows := make([]*model.Outbox, 2)\nfor i := range 2 { rows[i] = &" + row + " }\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の並びを、列ごとに送る", produces(rows+outbox(columnwise+"Create(rows...)"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副問い合わせに書く", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))."+
				"Clauses(daoexpr.InsertByColumn()))).Find()",
		), "by-column"))
		t.Run("既定値のある列を書かない行を送る", produces(outbox(columnwise+"Create(&model.Outbox{})"), "default"))
	})
}

func Test_checker_finishByColumn(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Create のほかで終える", produces("_, "+outbox("Where(q.Outbox.ID.Eq(1))."+columnwise+"Delete()"), "by-column"))
		t.Run("Returning と一緒に使う", produces("var got model.Outbox\n"+outbox(columnwise+"Returning(&got, \"id\")."+createOne), "by-column"))
		t.Run("2 回使う", produces(outbox(columnwise+columnwise+createOne), "by-column"))
		t.Run("ほかの句と一緒に使う", produces(outbox(columnwise+"Clauses(clause.Returning{})."+createOne), "by-column"))
		t.Run("ValueFrom と一緒に使う", produces(inserting("Create(", columnwise+"Create("), "value-from,by-column"))
	})
}
