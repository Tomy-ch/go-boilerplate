package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	columnwise = "Clauses(daoexpr.InsertByColumn())."
	sendable   = "Omit(q.Outbox.AggregateType, q.Outbox.AggregateID, q.Outbox.EventType, q.Outbox.Payload, q.Outbox.Headers, " +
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
		t.Run("全部の列を外す", produces(outbox(
			columnwise+strings.TrimSuffix(sendable, ").")+", q.Outbox.ID, q.Outbox.MessageID, q.Outbox.CreatedAt, "+
				"q.Outbox.PublishedAt, q.Outbox.OrderingSequence, q.Outbox.NextAttemptAt)."+createOne,
		), "by-column"))
	})
}

func Test_table_sent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外した列と DB が値を決める列を除いて数え、送れない型の列の名前を順に返す", func(t *testing.T) {
			t.Parallel()

			omitted := &column{db: "jsonb"}
			sent, unknown := (&table{columns: map[string]*column{
				"id": {db: "bigint"}, "note": {db: "text"}, "count": {db: "integer"}, "payload": omitted, "search": {db: "text", readOnly: true},
			}}).sent([]*column{omitted})

			assert.Equal(t, 3, sent)
			assert.Equal(t, []string{"count", "note"}, unknown)
		})
	})
}
