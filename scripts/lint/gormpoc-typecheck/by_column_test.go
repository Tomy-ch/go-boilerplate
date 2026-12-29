package main

import (
	"strings"
	"testing"
)

const (
	columnwise = "Clauses(daoexpr.InsertByColumn())."
	// sendable は、InsertByColumn で送れない型の列を外します。
	sendable = "Omit(q.Outbox.AggregateType, q.Outbox.AggregateID, q.Outbox.EventType, q.Outbox.Payload, q.Outbox.Headers, " +
		"q.Outbox.Status, q.Outbox.Attempts, q.Outbox.LastError, q.Outbox.DeliveryChannel, q.Outbox.OrderingKey)."
)

func Test_checker_byColumn(t *testing.T) {
	t.Parallel()

	const rows = "rows := make([]*model.Outbox, 2)\nfor i := range 2 { rows[i] = &" + row + " }\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の並びを、列ごとに送る", produces(rows+outbox(columnwise+sendable+"Create(rows...)"), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("副問い合わせに書く", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))."+
				"Clauses(daoexpr.InsertByColumn()))).Find()",
		), "by-column"))
		t.Run("既定値のある列を書かない行を送る", produces(outbox(columnwise+sendable+"Create(&model.Outbox{})"), "default"))
	})
}

func Test_checker_finishByColumn(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Create のほかで終える", produces("_, "+outbox("Where(q.Outbox.ID.Eq(1))."+columnwise+"Delete()"), "by-column"))
		t.Run("Returning と一緒に使う", produces("var got model.Outbox\n"+outbox(columnwise+"Returning(&got, \"id\")."+sendable+createOne), "by-column"))
		t.Run("2 回使う", produces(outbox(columnwise+columnwise+sendable+createOne), "by-column"))
		t.Run("ほかの句と一緒に使う", produces(outbox(columnwise+"Clauses(clause.Returning{})."+sendable+createOne), "by-column"))
		t.Run("ValueFrom と一緒に使う", produces(inserting("Create(", columnwise+"Create("), "by-column,value-from,by-column"))
	})
}

func Test_checker_sentByColumn(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送れない型の列を外さない", produces(outbox(columnwise+createOne), "by-column"))
		t.Run("送れない型の列を 1 つだけ外し忘れる", produces(
			outbox(columnwise+strings.Replace(sendable, "q.Outbox.Attempts, ", "", 1)+createOne), "by-column",
		))
	})
}
