package audit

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

func kindsOf(r Record) []string {
	kinds := make([]string, 0, len(r.Events))
	for _, e := range r.Events {
		kinds = append(kinds, eventItem(e).key.kind)
	}
	return kinds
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
			var got []string
			for seq := range 3 {
				sec.ProveNotSent(seq + 1)
				got = append(got, sec.ops[seq].result.Outcome)
			}
			assert.Equal(t, []string{OutcomeNotSent, OutcomeOK, OutcomeError}, got)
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
			sec.SetRowsReturned(9)
			sec.finish(op, pgconn.CommandTag{}, nil)
			assert.Nil(t, op.result.RowsReturned)
			sec.SetRowsReturned(2)
			assert.Equal(t, new(int64(2)), op.result.RowsReturned)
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
			var got []int
			for _, wire := range []string{"a", "begin", "a", "rollback", "begin", "commit", "a"} {
				got = append(got, sec.start(nil, wire, wire, 0).base.TxSeq)
			}
			assert.Equal(t, []int{0, 1, 1, 1, 2, 2, 0}, got)
		})

		t.Run("接続の番号は、最初に現れた順に付く", func(t *testing.T) {
			t.Parallel()
			sec := newSection()
			first, second := &pgconn.PgConn{}, &pgconn.PgConn{}
			var got []int
			for _, conn := range []*pgconn.PgConn{second, first, second} {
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
			sec.reach(op, EvidenceStatementLog)
			sec.reach(op, EvidenceStatementLog)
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
