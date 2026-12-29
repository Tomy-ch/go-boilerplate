package main

import (
	"strings"
	"testing"
)

const (
	streamID  = "q.RealtimeStreamSequence.WithContext(ctx).Select(q.RealtimeStreamSequence.StreamID).Where(q.RealtimeStreamSequence.StreamID.Eq(name))"
	fromOne   = "Clauses(daoexpr.ValueFrom(q.Outbox.AggregateID, " + streamID + "))."
	createOne = "Create(&" + row + ")"
)

// inserting は、集約の ID を別の表から選んで Outbox に 1 行を登録する操作の、from を to に替えた文です。
func inserting(from, to string) string {
	return strings.Replace(outbox(fromOne+createOne), from, to, 1)
}

func Test_checker_valueFrom(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行の、書いていない列の値を、別の表から選ぶ", produces(inserting("", ""), ""))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の表の列に入れる", produces(inserting("ValueFrom(q.Outbox.AggregateID", "ValueFrom(q.RealtimeStreamSequence.StreamID"), "table"))
		t.Run(
			"型の違う列を選ぶ",
			produces(inserting("Select(q.RealtimeStreamSequence.StreamID)", "Select(q.RealtimeStreamSequence.LastSequence)"), "col-type"),
		)
		t.Run("すべての列を選ぶ", produces(inserting("Select(q.RealtimeStreamSequence.StreamID)", "Select(q.RealtimeStreamSequence.ALL)"), "scan"))
		t.Run("値を選ぶ問い合わせを、その列を使わない Exists で絞る", produces(
			inserting(
				streamID,
				strings.Replace(streamID, "Where(", "Where(gen.Exists(q.Outbox.WithContext(ctx).Select(q.Outbox.ID).Where(q.Outbox.ID.Eq(1))), ", 1),
			),
			"value-from",
		))
		t.Run("副問い合わせに書く", produces("_, "+outbox(
			"Where(gen.Exists(q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.EqCol(q.Outbox.AggregateID))."+
				"Clauses(daoexpr.ValueFrom(q.RealtimeStreamSequence.StreamID, "+streamID+")))).Find()",
		), "value-from"))
		t.Run("Where が無い", produces(inserting(".Where(q.RealtimeStreamSequence.StreamID.Eq(name))", ""), "empty"))
		t.Run("問い合わせを変数で渡す", produces("sub := "+streamID+"\n"+inserting(streamID, "sub"), "query-name,unfinished,position"))
	})
}

func Test_checker_detached(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録する表の列で絞る", produces(inserting("StreamID.Eq(name)", "StreamID.EqCol(q.Outbox.AggregateID)"), "value-from"))
	})
}

func Test_checker_finishValueFrom(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Create のほかで終える", produces("_, "+outbox("Where(q.Outbox.ID.Eq(1))."+fromOne+"Delete()"), "value-from"))
		t.Run("2 回使う", produces(inserting("Create(", fromOne+"Create("), "value-from"))
		t.Run("ほかの句と一緒に使う", produces(inserting("Create(", "Clauses(clause.Returning{}).Create("), "value-from"))
		t.Run("Returning と一緒に使う", produces("var got model.Outbox\n"+inserting("Create(", "Returning(&got, \"id\").Create("), "value-from"))
		t.Run("Where と一緒に使う", produces(inserting("Create(", "Where(q.Outbox.ID.Eq(1)).Create("), "value-from"))
		t.Run("値を選ぶ問い合わせに Limit がある", produces(
			inserting("StreamID.Eq(name))", "StreamID.Eq(name)).Order(q.RealtimeStreamSequence.StreamID).Limit(1)"), "value-from",
		))
	})
}

func Test_operation_insertsWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Omit と一緒に使う", produces(inserting("Create(", "Omit(q.Outbox.LastError).Create("), ""))
	})
}

func Test_checker_createdFrom(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行を変数で渡し、後から列に代入する", produces("x := &"+row+"\nx.AggregateID = name\n"+inserting(createOne, "Create(x)"), "value-from"))
		t.Run("行にその列を書く", produces(inserting("model.Outbox{", "model.Outbox{AggregateID: name, "), "value-from"))
		t.Run("その列を外す", produces(inserting("Create(", "Omit(q.Outbox.AggregateID).Create("), "value-from"))
		t.Run("2 行を登録する", produces(inserting(createOne, "Create(&"+row+", &"+row+")"), "value-from"))
		t.Run("行の並びを渡す", produces(
			"rows := make([]*model.Outbox, 1)\nfor i := range ids { rows[i] = &"+row+" }\n"+inserting(createOne, "Create(rows...)"), "value-from",
		))
		t.Run("空の並びを展開して渡す", produces(inserting(createOne, "Create([]*model.Outbox{}...)"), "value-from,default"))
		t.Run("中身の分からない行を渡す", produces("x := &"+row+"\n*x = model.Outbox{}\n"+inserting(createOne, "Create(x)"), "value-from,default"))
	})
}
