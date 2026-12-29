package sqlaudit

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSleeper struct{ err error }

type safeError struct{}

func (safeError) Error() string { return "conn closed" }

func (safeError) SafeToRetry() bool { return true }

func (s stubSleeper) Sleep(context.Context, time.Duration) error { return s.err }

func newSection() *Section {
	return &Section{caseID: "T1", subCaseID: "main", attempt: 1, rootSpanID: "root", conns: map[*pgconn.PgConn]int{}}
}

func newBatch(sec *Section, wires ...string) *operation {
	op := sec.start(nil, "", "", 0)
	statements := make([]batchStatement, 0, len(wires))
	for _, wire := range wires {
		statements = append(statements, batchStatement{wire: wire, base: Event{SQLShape: wire, BindCount: 1}})
	}
	sec.queue(op, statements)
	return op
}

func batchOutcomes(r Record) map[int]string {
	outcomes := map[int]string{}
	for _, e := range r.Events {
		if e.Kind == KindResult {
			outcomes[e.BatchSeq] = e.Outcome
		}
	}
	return outcomes
}

func kindsOf(r Record) []string {
	kinds := make([]string, 0, len(r.Events))
	for _, e := range r.Events {
		kinds = append(kinds, eventItem(e).key.kind)
	}
	return kinds
}

func TestOperationOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作を載せた ctx なら区間と番号を返す", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.start(nil, "a", "a", 0)
			sub, seq, ok := OperationOf(context.WithValue(context.Background(), operationKey{}, sec.start(nil, "b", "b", 0)))
			assert.True(t, ok)
			assert.Equal(t, "main", sub)
			assert.Equal(t, 2, seq)
		})

		t.Run("操作が無い ctx と、区間に結べなかった呼び出しの ctx では偽を返す", func(t *testing.T) {
			t.Parallel()
			_, _, ok := OperationOf(context.Background())
			assert.False(t, ok)
			_, _, ok = OperationOf(context.WithValue(context.Background(), operationKey{}, (*operation)(nil)))
			assert.False(t, ok)
		})
	})
}

func TestAttemptSleeper_Sleep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機が終われば、次の操作は次の試行になる", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			ctx := context.WithValue(context.Background(), sectionKey{}, sec)
			require.NoError(t, AttemptSleeper{Inner: stubSleeper{}}.Sleep(ctx, 0))
			assert.Equal(t, 2, sec.start(nil, "x", "x", 0).base.Attempt)
		})

		t.Run("区間の無い ctx でも待機できる", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, AttemptSleeper{Inner: stubSleeper{}}.Sleep(context.Background(), 0))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待機が打ち切られれば、試行を進めない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			ctx := context.WithValue(context.Background(), sectionKey{}, sec)
			require.ErrorIs(t, AttemptSleeper{Inner: stubSleeper{err: context.Canceled}}.Sleep(ctx, 0), context.Canceled)
			assert.Equal(t, 1, sec.attempt)
		})
	})
}

func TestSection_ConfirmActivity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後に始まった操作の証拠にする", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.start(nil, "a", "a", 0)
			sec.start(nil, "b", "b", 0)
			sec.ConfirmActivity()
			got := sec.Record("", nil, nil).Events[2]
			assert.Equal(t, 2, got.OpSeq)
			assert.Equal(t, EvidenceActivity, got.Evidence)
		})

		t.Run("操作が無ければ何も記録しない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.ConfirmActivity()
			assert.Empty(t, sec.events)
		})
	})
}

func TestSection_ProveNotSent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不明の操作だけを変え、成功と失敗は変えない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			for _, err := range []error{xerrors.New("encode"), nil, &pgconn.PgError{Severity: "ERROR", Code: "22P02"}} {
				sec.finish(sec.start(nil, "a", "a", 0), pgconn.CommandTag{}, err)
			}
			got := make([]string, 0, 3)
			for seq := range 3 {
				sec.ProveNotSent(seq + 1)
				got = append(got, sec.ops[seq].result.Outcome)
			}
			assert.Equal(t, []string{OutcomeNotSent, OutcomeOK, OutcomeError}, got)
		})

		t.Run("ほかの不明の操作は変えない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			for range 2 {
				sec.finish(sec.start(nil, "a", "a", 0), pgconn.CommandTag{}, xerrors.New("encode"))
			}
			sec.ProveNotSent(2)
			assert.Equal(t, OutcomeUnknown, sec.ops[0].result.Outcome)
			assert.Equal(t, OutcomeNotSent, sec.ops[1].result.Outcome)
		})
	})
}

func TestSection_SetRowsReturned(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった最後の操作にだけ付ける", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			sec.SetRowsReturned(2)
			sec.finish(op, pgconn.NewCommandTag("SELECT 2"), nil)
			assert.Nil(t, op.result.RowsReturned)
			sec.SetRowsReturned(2)
			assert.Equal(t, new(int64(2)), op.result.RowsReturned)
		})

		t.Run("サーバーの札と違う行数は書かない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			sec.finish(op, pgconn.NewCommandTag("SELECT 2"), nil)
			sec.SetRowsReturned(1)
			assert.Nil(t, op.result.RowsReturned)
		})
	})
}

func TestSection_Record(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わっていない操作は、結果が無く、通知 0 回として残る", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.start(nil, "a", "a", 0)
			r := sec.Record("unknown", map[string]int{"t": 1}, map[string]any{"f": true})
			assert.Equal(t, []string{KindCall}, kindsOf(r))
			assert.Equal(t, []EndNotice{{OpSeq: 1}}, r.EndNotices)
			assert.Empty(t, r.Spans)
			assert.Equal(t, "unknown", r.Decision)
			assert.Equal(t, map[string]int{"t": 1}, r.Rows)
			assert.Equal(t, map[string]any{"f": true}, r.Facts)
		})

		t.Run("操作の span は要求を、準備の span は操作を親とする", func(t *testing.T) {
			t.Parallel()
			ended := func() bool { return false }
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			op.span = &tracedSpan{id: "op", parent: "root", recording: ended}
			op.prepares = []*tracedSpan{{id: "p", parent: "op", recording: ended}}
			assert.Equal(t, []Span{
				{OpSeq: 1, Kind: SpanOp, Parent: ParentRequest, Ended: true},
				{OpSeq: 1, Kind: SpanPrepare, Parent: ParentOp, Ended: true},
			}, sec.Record("", nil, nil).Spans)
		})
	})
}

func TestSection_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の番号は BEGIN で始まり、COMMIT と ROLLBACK まで続く", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			wires := []string{"a", "begin", "a", "rollback", "begin", "commit", "a"}
			got := make([]int, 0, len(wires))
			for _, wire := range wires {
				got = append(got, sec.start(nil, wire, wire, 0).base.TxSeq)
			}
			assert.Equal(t, []int{0, 1, 1, 1, 2, 2, 0}, got)
		})

		t.Run("接続の番号は、最初に現れた順に付く", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			first, second := &pgconn.PgConn{}, &pgconn.PgConn{}
			conns := []*pgconn.PgConn{second, first, second}
			got := make([]int, 0, len(conns))
			for _, conn := range conns {
				got = append(got, sec.start(conn, "a", "a", 0).base.ConnSeq)
			}
			assert.Equal(t, []int{1, 2, 1}, got)
		})
	})
}

func TestSection_finishPrepare(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備の失敗は、操作の結果にも届いた証拠にもしない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			sec.finishPrepare(op, "a", &pgconn.PgError{Severity: "ERROR", Code: "42601"})
			r := sec.Record("", nil, nil)
			assert.Equal(t, []string{KindCall, KindPrepare}, kindsOf(r))
			assert.Equal(t, "42601", r.Events[1].SQLState)
			assert.Nil(t, op.result)
		})
	})
}

func TestSection_finish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わりが 2 回通知されても、結果は 1 件で、回数だけを残す", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			for range 2 {
				sec.finish(op, pgconn.CommandTag{}, &pgconn.PgError{Severity: "ERROR", Code: "42601"})
			}
			r := sec.Record("", nil, nil)
			assert.Equal(t, []string{KindCall, KindReached + ":" + EvidenceServerError, KindResult}, kindsOf(r))
			assert.Equal(t, []EndNotice{{OpSeq: 1, Count: 2}}, r.EndNotices)
		})

		t.Run("同じ文を 2 回実行すれば、結果は 2 件になる", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			for range 2 {
				sec.finish(sec.start(nil, "a", "a", 0), pgconn.CommandTag{}, nil)
			}
			assert.Equal(t, []string{KindCall, KindResult, KindCall, KindResult}, kindsOf(sec.Record("", nil, nil)))
		})

		t.Run("影響行数は書込みの札からだけ取る", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			for _, tag := range []string{"UPDATE 3", "SELECT 2"} {
				sec.finish(sec.start(nil, "a", "a", 0), pgconn.NewCommandTag(tag), nil)
			}
			assert.Equal(t, new(int64(3)), sec.ops[0].result.RowsAffected)
			assert.Nil(t, sec.ops[1].result.RowsAffected)
		})

		t.Run("COMMIT にサーバーが ROLLBACK の札を返せば、tx の終わりは取り消し", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.finish(sec.start(nil, "commit", "commit", 0), pgconn.NewCommandTag("ROLLBACK"), nil)
			assert.Equal(t, []string{KindCall, KindResult, KindTxRollback}, kindsOf(sec.Record("", nil, nil)))
		})

		t.Run("接続を切ったエラーは、文の結果に入れずに分けて残す", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			sec.finish(sec.start(nil, "commit", "commit", 0), pgconn.CommandTag{}, &pgconn.PgError{Severity: "FATAL", Code: "57P01"})
			r := sec.Record("", nil, nil)
			assert.Equal(t, []string{KindCall, KindResult}, kindsOf(r))
			assert.Equal(t, OutcomeUnknown, r.Events[1].Outcome)
			assert.Empty(t, r.Events[1].SQLState)
			assert.Equal(t, []ConnectionError{{OpSeq: 1, SQLState: "57P01", Severity: "FATAL"}}, r.ConnectionErrors)
		})
	})
}

func TestSection_reach(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ証拠が 2 回届けば、まとめずに 2 件残す", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			sec.reach(op.base, EvidenceStatementLog)
			sec.reach(op.base, EvidenceStatementLog)
			assert.Len(t, sec.events, 3)
		})
	})
}

func TestSection_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録した順に番号を付ける", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			assert.Equal(t, 1, sec.add(Event{}).EventSeq)
			assert.Equal(t, 2, sec.add(Event{}).EventSeq)
		})
	})
}

func Test_tracedSpan_toSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親が違えばほかの要求とし、記録中なら終了していないとする", func(t *testing.T) {
			t.Parallel()
			s := &tracedSpan{id: "a", parent: "x", recording: func() bool { return true }}
			assert.Equal(t, Span{OpSeq: 1, Kind: SpanOp, Parent: ParentOther}, s.toSpan(1, SpanOp, "root", ParentRequest))
			assert.Equal(t, ParentRequest, s.toSpan(1, SpanOp, "x", ParentRequest).Parent)
		})

		t.Run("親が要求の中の層なら、要求の子孫とし、親の名前を添える", func(t *testing.T) {
			t.Parallel()
			s := &tracedSpan{id: "a", parent: "x", parentName: "layer", inRequest: true, recording: func() bool { return false }}
			assert.Equal(t, Span{OpSeq: 1, Kind: SpanOp, Parent: ParentInRequest, ParentName: "layer", Ended: true},
				s.toSpan(1, SpanOp, "root", ParentRequest))
		})
	})
}

func Test_sectionOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間を載せていない ctx なら nil", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, sectionOf(context.Background()))
		})
	})
}

func Test_outcomeOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name              string
			err               error
			outcome, sqlState string
			lost              bool
		}{
			{"エラーが無ければ成功", nil, OutcomeOK, "", false},
			{"行が無いことは成功", pgx.ErrNoRows, OutcomeOK, "", false},
			{"重さ ERROR は失敗", &pgconn.PgError{Severity: "ERROR", Code: "23505"}, OutcomeError, "23505", false},
			{"重さ FATAL は不明で、接続のエラー", &pgconn.PgError{Severity: "FATAL", Code: "57P01"}, OutcomeUnknown, "", true},
			{"重さ PANIC は不明で、接続のエラー", &pgconn.PgError{Severity: "PANIC", Code: "XX000"}, OutcomeUnknown, "", true},
			{"SQLSTATE が無ければ不明", context.Canceled, OutcomeUnknown, "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				outcome, sqlState, lost := outcomeOf(tc.err)
				assert.Equal(t, tc.outcome, outcome)
				assert.Equal(t, tc.sqlState, sqlState)
				assert.Equal(t, tc.lost, lost != nil)
			})
		}

		t.Run("送る前に止まったとドライバーが示せば、送っていない", func(t *testing.T) {
			t.Parallel()
			outcome, _, _ := outcomeOf(safeError{})
			assert.Equal(t, OutcomeNotSent, outcome)
		})
	})
}

func Test_txKindOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の制御の札だけを tx の境界にする", func(t *testing.T) {
			t.Parallel()
			got := map[string]string{}
			for _, tag := range []string{"BEGIN", "COMMIT", "ROLLBACK", "INSERT 0 1", ""} {
				got[tag] = txKindOf(pgconn.NewCommandTag(tag))
			}
			assert.Equal(t, map[string]string{
				"BEGIN": KindTxBegin, "COMMIT": KindTxCommit, "ROLLBACK": KindTxRollback, "INSERT 0 1": "", "": "",
			}, got)
		})
	})
}

func TestSection_SetBusinessCount(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった最後の操作にだけ付ける", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 0)
			sec.SetBusinessCount(1)
			sec.finish(op, pgconn.CommandTag{}, nil)
			assert.Nil(t, op.result.BusinessCount)
			sec.SetBusinessCount(1)
			assert.Equal(t, new(int64(1)), op.result.BusinessCount)
		})
	})
}

func TestSection_StatementsWhileClosing(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読まれなかった文の実行の記録は、文に結ばずに数える", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "a")
			assert.True(t, sec.executed(op, "a"))
			sec.finishBatchQuery(op, pgconn.CommandTag{}, xerrors.New("scan"), nil)
			assert.True(t, sec.executed(op, "a"))
			sec.start(nil, "b", "b", 0)
			assert.Equal(t, 1, sec.StatementsWhileClosing())
		})

		t.Run("読み切った後に届いた実行の記録も、文に結ばずに数える", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a")
			sec.finishBatchQuery(op, pgconn.CommandTag{}, nil, nil)
			assert.True(t, sec.executed(op, "a"))
			assert.Equal(t, 1, sec.StatementsWhileClosing())
		})
	})
}

func TestSection_queue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Batch の本体には文を書かず、中の文に 1 から番号を付ける", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			newBatch(sec, "a", "b")
			events := sec.Record("", nil, nil).Events
			assert.Equal(t, []string{KindCall, KindCall, KindCall}, kindsOf(sec.Record("", nil, nil)))
			assert.Empty(t, events[0].SQLShape)
			assert.Equal(t, "b", events[2].SQLShape)
			assert.Equal(t, 2, events[2].BatchSeq)
			assert.Equal(t, 1, events[2].BindCount)
		})
	})
}

func TestSection_executed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Batch では、次に結果を読む文に結ぶ", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "a")
			assert.True(t, sec.executed(op, "a"))
			sec.finishBatchQuery(op, pgconn.CommandTag{}, nil, nil)
			assert.True(t, sec.executed(op, "a"))
			var at []int
			for _, e := range sec.Record("", nil, nil).Events {
				if e.Kind == KindReached {
					at = append(at, e.BatchSeq)
				}
			}
			assert.Equal(t, []int{1, 2}, at)
		})

		t.Run("違う文の記録は、どちらの形でも結ばない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			assert.False(t, sec.executed(sec.start(nil, "a", "a", 0), "b"))
			assert.False(t, sec.executed(newBatch(sec, "a"), "b"))
		})
	})
}

func TestSection_expectsNext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次に結果を読む文だけを真とし、読み切った後と Batch でない操作は偽とする", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "b")
			assert.True(t, sec.expectsNext(op, "a"))
			assert.False(t, sec.expectsNext(op, "b"))
			for range 2 {
				sec.finishBatchQuery(op, pgconn.CommandTag{}, nil, nil)
			}
			assert.False(t, sec.expectsNext(op, "b"))
			assert.False(t, sec.expectsNext(sec.start(nil, "a", "a", 0), "a"))
		})
	})
}

func TestSection_finishBatchQuery(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文の拒否は文に、結果は Batch にも付け、証拠は文にだけ残す", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "b", "c")
			sec.finishBatchQuery(op, pgconn.NewCommandTag("SELECT 1"), nil, []bool{true})
			sec.finishBatchQuery(op, pgconn.CommandTag{}, &pgconn.PgError{Severity: "ERROR", Code: "22012"}, []bool{true})
			sec.finish(op, pgconn.CommandTag{}, &pgconn.PgError{Severity: "ERROR", Code: "22012"})
			r := sec.Record("", nil, nil)
			assert.Equal(t, map[int]string{0: OutcomeError, 1: OutcomeOK, 2: OutcomeError, 3: OutcomeNotExecuted}, batchOutcomes(r))
			assert.Equal(t, 1, CountOf(r.Events).Rejected)
			assert.Len(t, r.Spans, 2)
		})

		t.Run("文の数を超えた通知は記録しない", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a")
			for range 2 {
				sec.finishBatchQuery(op, pgconn.CommandTag{}, nil, nil)
			}
			assert.Equal(t, map[int]string{1: OutcomeOK}, batchOutcomes(sec.Record("", nil, nil)))
		})
	})
}

func TestSection_settle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COPY の準備の失敗は、終わりの通知が無くても操作の失敗になる", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "copy", "copy", 0)
			op.copying = true
			sec.finishPrepare(op, "select", &pgconn.PgError{Severity: "ERROR", Code: "42703"})
			r := sec.Record("", nil, nil)
			assert.Equal(t, []string{KindCall, KindPrepare, KindReached + ":" + EvidenceServerError, KindResult}, kindsOf(r))
			assert.Equal(t, []EndNotice{{OpSeq: 1}}, r.EndNotices)
			assert.Equal(t, 1, CountOf(r.Events).Rejected)
		})
	})
}

func TestSection_settleBatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元の失敗の後の文は、実行していないとは言わず不明にする", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "b")
			sec.finishBatchQuery(op, pgconn.CommandTag{}, xerrors.New("scan"), nil)
			sec.finish(op, pgconn.CommandTag{}, xerrors.New("scan"))
			assert.Equal(t, map[int]string{0: OutcomeUnknown, 1: OutcomeUnknown, 2: OutcomeUnknown}, batchOutcomes(sec.Record("", nil, nil)))
		})

		t.Run("途中で接続が切られれば、接続のエラーは 1 件だけ残し、残りの文を不明にする", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "b")
			killed := &pgconn.PgError{Severity: "FATAL", Code: "57P01"}
			sec.finishBatchQuery(op, pgconn.CommandTag{}, killed, nil)
			sec.finish(op, pgconn.CommandTag{}, killed)
			r := sec.Record("", nil, nil)
			assert.Equal(t, []ConnectionError{{OpSeq: 1, SQLState: "57P01", Severity: "FATAL"}}, r.ConnectionErrors)
			assert.Equal(t, map[int]string{0: OutcomeUnknown, 1: OutcomeUnknown, 2: OutcomeUnknown}, batchOutcomes(r))
		})

		t.Run("準備の拒否は Batch の証拠にし、終わりが 2 回来ても 1 件のまま", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := newBatch(sec, "a", "b")
			for range 2 {
				sec.finish(op, pgconn.CommandTag{}, &pgconn.PgError{Severity: "ERROR", Code: "22012"})
			}
			r := sec.Record("", nil, nil)
			assert.Equal(t, map[int]string{0: OutcomeError, 1: OutcomeNotExecuted, 2: OutcomeNotExecuted}, batchOutcomes(r))
			assert.Equal(t, 1, CountOf(r.Events).Rejected)
			assert.Equal(t, []EndNotice{{OpSeq: 1, Count: 2}}, r.EndNotices)
		})
	})
}

func TestSection_conclude(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COPY の札からも影響行数を取る", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			assert.Equal(t, new(int64(2)), sec.conclude(Event{OpSeq: 1}, pgconn.NewCommandTag("COPY 2"), nil).RowsAffected)
			assert.Nil(t, sec.conclude(Event{OpSeq: 1}, pgconn.NewCommandTag("COPY 2"), xerrors.New("lost")).RowsAffected)
		})
	})
}

func TestSection_preparation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("準備の回数は、準備の通知だけで数える", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			op := sec.start(nil, "a", "a", 2)
			sec.finishPrepare(op, "a", nil)
			binds, prepared := sec.preparation(op)
			assert.Equal(t, 2, binds)
			assert.Equal(t, 1, prepared)
		})
	})
}

func TestSection_lastFinished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後の操作が終わっていなければ nil", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			assert.Nil(t, sec.lastFinished())
			op := sec.start(nil, "a", "a", 0)
			assert.Nil(t, sec.lastFinished())
			sec.finish(op, pgconn.CommandTag{}, nil)
			assert.Same(t, op, sec.lastFinished())
		})
	})
}

func Test_writes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書込みと COPY の札だけを影響行数の元にする", func(t *testing.T) {
			t.Parallel()
			got := map[string]bool{}
			for _, tag := range []string{"INSERT 0 1", "UPDATE 1", "DELETE 1", "COPY 1", "SELECT 1", "BEGIN"} {
				got[tag] = writes(pgconn.NewCommandTag(tag))
			}
			assert.Equal(t, map[string]bool{
				"INSERT 0 1": true, "UPDATE 1": true, "DELETE 1": true, "COPY 1": true, "SELECT 1": false, "BEGIN": false,
			}, got)
		})
	})
}
