package sqlaudit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_expectedItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作ごとに span と終わりの通知を 1 つずつ期待し、Batch の中の文には通知を期待しない", func(t *testing.T) {
			t.Parallel()
			spec := loadFixture(t)
			kinds := map[string]int{}
			for _, it := range expectedItems(spec.Shapes, spec.Cases[1].SubCases[0]) {
				kinds[it.key.kind]++
			}
			assert.Equal(t, map[string]int{
				KindCall: 3, KindResult: 3, KindReached + ":" + EvidenceStatementLog: 2,
				SpanOp: 1, SpanBatchQuery: 2, "endNotice": 1,
			}, kinds)
		})

		t.Run("終わりの通知の回数と、終了しない span を期待値から取る", func(t *testing.T) {
			t.Parallel()
			zero := 0
			items := expectedItems(nil, SubCaseSpec{Ops: []OpSpec{{OpSeq: 1, EndNotices: &zero, SpanUnfinished: true}}})
			assert.Contains(t, items, item{
				key: itemKey{group: groupNotice, op: 1, kind: "endNotice"}, fields: map[string]any{"count": 0},
			})
			assert.Contains(t, items, expectedSpan(OpSpec{OpSeq: 1, SpanUnfinished: true}))
		})
	})
}

func Test_expectedStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("証拠を、必須のものと、あってもよいものに分ける", func(t *testing.T) {
			t.Parallel()
			optional := map[string]bool{}
			for _, it := range expectedStatement(map[string]string{"s": "SELECT 1"}, Event{OpSeq: 1}, StatementSpec{
				Shape: "s", Evidence: []string{EvidenceActivity}, OptionalEvidence: []string{EvidenceStatementLog}, Outcome: OutcomeUnknown,
			}) {
				optional[it.key.kind] = it.optional
			}
			assert.Equal(t, map[string]bool{
				KindCall: false, KindResult: false,
				KindReached + ":" + EvidenceActivity: false, KindReached + ":" + EvidenceStatementLog: true,
			}, optional)
		})
	})
}

func Test_expectedSpan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		fields := func(parentName string) map[string]any { return expectedSpan(OpSpec{ParentName: parentName}).fields }

		t.Run("親の名前が無ければ、要求の直下とし、名前は照合しない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]any{"parent": ParentRequest, "parentName": anyValue, "ended": true}, fields(""))
		})

		t.Run("親が要求なら、要求の直下とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]any{"parent": ParentRequest, "parentName": ParentRequest, "ended": true}, fields(ParentRequest))
		})

		t.Run("親が要求の中の層なら、要求の子孫とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[string]any{"parent": ParentInRequest, "parentName": "layer", "ended": true}, fields("layer"))
		})

		t.Run("終わらない span は、終わっていないことを期待する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, false, expectedSpan(OpSpec{SpanUnfinished: true}).fields["ended"])
		})
	})
}

func Test_expectedPrepare(t *testing.T) {
	t.Parallel()
	shapes := map[string]string{"s": "SELECT $1", "d": "select a"}
	op := func(prepare, prepareShape string) OpSpec {
		return OpSpec{
			Shape: "s", SQLState: "42601", OpSeq: 1, Prepare: prepare, PrepareShape: prepareShape,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定が無ければ何も期待しない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, expectedPrepare(shapes, Event{OpSeq: 1}, op("", "")))
		})

		for _, tc := range []struct {
			name, prepare, prepareShape string
			shape, outcome, sqlState    string
			optional                    bool
		}{
			{"成功した準備は、操作の SQLSTATE を持たない", OutcomeOK, "", "SELECT $1", OutcomeOK, "", false},
			{"失敗した準備は、操作の SQLSTATE を持つ", OutcomeError, "", "SELECT $1", OutcomeError, "42601", false},
			{"準備の文が操作と違えば、その文を期待する", OutcomeOK, "d", "select a", OutcomeOK, "", false},
			{"有無が決まらない準備は、あってもよい", prepareAny, "", "SELECT $1", OutcomeOK, "", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				items := expectedPrepare(shapes, Event{OpSeq: 1}, op(tc.prepare, tc.prepareShape))
				if assert.Len(t, items, 2) {
					assert.Equal(t, tc.shape, items[0].fields["sqlShape"])
					assert.Equal(t, tc.outcome, items[0].fields["outcome"])
					assert.Equal(t, tc.sqlState, items[0].fields["sqlState"])
					assert.Equal(t, tc.optional, items[0].optional)
					assert.Equal(t, tc.optional, items[1].optional)
				}
			})
		}
	})
}

func Test_expectedEvent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続の番号を省いたときだけ照合から外す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, anyValue, expectedEvent(Event{Kind: KindCall}).fields["connSeq"])
			assert.Equal(t, 2, expectedEvent(Event{Kind: KindCall, ConnSeq: 2}).fields["connSeq"])
		})

		t.Run("query_name を省いたときだけ照合から外す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, anyValue, expectedEvent(Event{Kind: KindCall}).fields["queryName"])
			assert.Equal(t, "q", expectedEvent(Event{Kind: KindCall, QueryName: "q"}).fields["queryName"])
		})
	})
}
