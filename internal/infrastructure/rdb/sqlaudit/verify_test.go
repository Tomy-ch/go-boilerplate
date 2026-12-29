package sqlaudit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type negativeCase struct {
	name   string
	record int
	edit   func(*testing.T, *Record)
	want   []Violation
}

func TestVerify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手で書いた記録がすべて通る", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, Verify(loadFixture(t), allRecords()))
		})

		t.Run("取り消した文の記録と、有無が決まらない準備は、あっても通る", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			r := &records[3]
			r.Events[eventAt(t, *r, 1, 0, KindResult)].EventSeq = 6
			r.Events = append(r.Events,
				Event{
					CaseID: "T3", SubCaseID: "main", Attempt: 1, ConnSeq: 7, OpSeq: 1, EventSeq: 4,
					Kind: KindReached, Evidence: EvidenceStatementLog,
				},
				Event{
					CaseID: "T3", SubCaseID: "main", Attempt: 1, ConnSeq: 7, OpSeq: 1, EventSeq: 5,
					Kind: KindPrepare, SQLShape: "SELECT $1::text", Outcome: OutcomeOK,
				})
			r.Spans = append(r.Spans, Span{OpSeq: 1, Kind: SpanPrepare, Parent: ParentOp, Ended: true})
			assert.Empty(t, Verify(loadFixture(t), records))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("N04 記録が空なら失敗する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Violation{{Reason: ReasonEmpty}}, Verify(loadFixture(t), nil))
		})

		t.Run("N05 区間が 1 つ欠ければ、その区間を示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				[]Violation{{Reason: ReasonCaseMissing, CaseID: "T1", SubCaseID: "main"}},
				Verify(loadFixture(t), allRecords()[1:]))
		})

		t.Run("同じ区間の記録が 2 つあれば失敗する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				[]Violation{{Reason: ReasonCaseDuplicated, CaseID: "T1", SubCaseID: "main"}},
				Verify(loadFixture(t), append(allRecords(), txRecord())))
		})

		t.Run("期待値に無い区間は、ID を出さずに失敗する", func(t *testing.T) {
			t.Parallel()
			extra := txRecord()
			extra.CaseID = "other"
			assert.Equal(t, []Violation{{Reason: ReasonCaseUnexpected}}, Verify(loadFixture(t), append(allRecords(), extra)))
		})

		for _, tc := range negativeCases() {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				records := allRecords()
				require.Empty(t, Verify(loadFixture(t), records))
				tc.edit(t, &records[tc.record])
				want := tc.want
				for i := range want {
					want[i].CaseID, want[i].SubCaseID = records[tc.record].CaseID, records[tc.record].SubCaseID
				}
				assert.Equal(t, want, Verify(loadFixture(t), records))
			})
		}
	})
}

func negativeCases() []negativeCase {
	const reachedByLog = KindReached + ":" + EvidenceStatementLog
	return []negativeCase{
		{"N01 親 span が無ければ、span の欠落になる", 3, func(_ *testing.T, r *Record) {
			r.Spans = nil
		}, []Violation{{Reason: ReasonSpanMissing, OpSeq: 1, Detail: SpanOp}}},
		{"N02 必須の 1 件を落とせば、その操作を示す", 0, func(t *testing.T, r *Record) {
			t.Helper()
			dropEvent(t, r, 3, 0, KindReached)
		}, []Violation{{Reason: ReasonEventMissing, OpSeq: 3, Detail: reachedByLog}}},
		{"N03 1 件を重ねれば、その操作を示す", 0, func(t *testing.T, r *Record) {
			t.Helper()
			repeatEvent(t, r, 2, 0)
		}, []Violation{{Reason: ReasonEventDuplicated, OpSeq: 2, Detail: reachedByLog}}},
		{"N07 不明を成功に書き換えれば失敗する", 0, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 4, 0, KindResult)].Outcome = OutcomeOK
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 4, Detail: KindResult + ".outcome"}}},
		{"N07 不明の文に届いた証拠を足せば失敗する", 0, func(_ *testing.T, r *Record) {
			r.Events = append(r.Events, Event{
				CaseID: "T1", SubCaseID: "main", Attempt: 1, TxSeq: 1, ConnSeq: 1, OpSeq: 4, EventSeq: 99,
				Kind: KindReached, Evidence: EvidenceStatementLog,
			})
		}, []Violation{{Reason: ReasonEventUnexpected, OpSeq: 4, Detail: reachedByLog}}},
		{"N08 span の親がほかの要求なら失敗する", 0, func(_ *testing.T, r *Record) {
			r.Spans[3].Parent = ParentOther
		}, []Violation{{Reason: ReasonSpanMismatch, OpSeq: 3, Detail: SpanOp + ".parent"}}},
		{"N08 イベントの持ち主がほかの区間なら失敗する", 0, func(_ *testing.T, r *Record) {
			r.Events[0].SubCaseID = "ok"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 1, Detail: KindCall + ".owner"}}},
		{"N09 同じ形の文で欠落と重複が同時に起き、総数が同じでも両方を示す", 0, func(t *testing.T, r *Record) {
			t.Helper()
			dropEvent(t, r, 3, 0, KindReached)
			repeatEvent(t, r, 2, 0)
		}, []Violation{
			{Reason: ReasonEventDuplicated, OpSeq: 2, Detail: reachedByLog},
			{Reason: ReasonEventMissing, OpSeq: 3, Detail: reachedByLog},
		}},
		{"N09 Batch の同じ形の文でも、欠落と重複を文ごとに示す", 1, func(t *testing.T, r *Record) {
			t.Helper()
			dropEvent(t, r, 1, 1, KindReached)
			repeatEvent(t, r, 1, 2)
		}, []Violation{
			{Reason: ReasonEventMissing, OpSeq: 1, BatchSeq: 1, Detail: reachedByLog},
			{Reason: ReasonEventDuplicated, OpSeq: 1, BatchSeq: 2, Detail: reachedByLog},
		}},
		{"N10 必須の観測器が付いていなければ失敗する", 0, func(_ *testing.T, r *Record) {
			r.Observers = r.Observers[:2]
		}, []Violation{{Reason: ReasonObserverMissing, Detail: "spanRecorder"}}},
		{"決めていない観測器の名前があれば、名前を出さずに失敗する", 0, func(_ *testing.T, r *Record) {
			r.Observers = append(r.Observers, "leaked-value")
		}, []Violation{{Reason: ReasonObserverUnexpected}}},
		{"証拠の無い「届いた」を、種類の名前で装えば失敗する", 0, func(t *testing.T, r *Record) {
			t.Helper()
			e := &r.Events[eventAt(t, *r, 2, 0, KindReached)]
			e.Kind, e.Evidence = reachedByLog, ""
		}, []Violation{
			{Reason: ReasonEventMismatch, OpSeq: 2, Detail: reachedByLog + ".evidence"},
			{Reason: ReasonEventMismatch, OpSeq: 2, Detail: reachedByLog + ".kind"},
		}},
		{"結果に証拠の文字列を紛れ込ませれば失敗する", 0, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 2, 0, KindResult)].Evidence = "leaked-value"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 2, Detail: KindResult + ".evidence"}}},
		{"有無が決まらない準備の span だけが欠ければ失敗する", 3, func(_ *testing.T, r *Record) {
			r.Events[2].EventSeq = 4
			r.Events = append(r.Events, Event{
				CaseID: "T3", SubCaseID: "main", Attempt: 1, ConnSeq: 7, OpSeq: 1, EventSeq: 3,
				Kind: KindPrepare, SQLShape: "SELECT $1::text", Outcome: OutcomeOK,
			})
		}, []Violation{{Reason: ReasonSpanMissing, OpSeq: 1, Detail: SpanPrepare}}},
		{"有無が決まらない準備のイベントだけが欠ければ失敗する", 3, func(_ *testing.T, r *Record) {
			r.Spans = append(r.Spans, Span{OpSeq: 1, Kind: SpanPrepare, Parent: ParentOp, Ended: true})
		}, []Violation{{Reason: ReasonEventMissing, OpSeq: 1, Detail: KindPrepare}}},
		{"届いた証拠が結果より後なら失敗する", 0, func(t *testing.T, r *Record) {
			t.Helper()
			reached, result := eventAt(t, *r, 2, 0, KindReached), eventAt(t, *r, 2, 0, KindResult)
			r.Events[reached].EventSeq, r.Events[result].EventSeq = r.Events[result].EventSeq, r.Events[reached].EventSeq
		}, []Violation{{Reason: ReasonEventOrder, OpSeq: 2, Detail: reachedByLog}}},
		{"接続を切った理由を捨てれば失敗する", 0, func(_ *testing.T, r *Record) {
			r.ConnectionErrors = nil
		}, []Violation{{Reason: ReasonConnectionErrorMissing, OpSeq: 4, Detail: "connectionError"}}},
		{"接続を切ったエラーの SQLSTATE が違えば失敗する", 0, func(_ *testing.T, r *Record) {
			r.ConnectionErrors[0].SQLState = "57P02"
		}, []Violation{{Reason: ReasonConnectionErrorMismatch, OpSeq: 4, Detail: "connectionError.sqlState"}}},
		{"接続を切ったエラーを文の結果に入れれば失敗する", 0, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 4, 0, KindResult)].SQLState = "57P01"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 4, Detail: KindResult + ".sqlState"}}},
		{"終わりの通知が 1 回になれば、版の事実が変わったと分かる", 2, func(_ *testing.T, r *Record) {
			r.EndNotices[0].Count = 1
		}, []Violation{{Reason: ReasonNoticeMismatch, OpSeq: 1, Detail: "endNotice.count"}}},
		{"終わりの通知が 2 回でも、2 回目の実行の記録は 1 件に吸収しない", 2, func(_ *testing.T, r *Record) {
			for seq := range 2 {
				r.Events = append(r.Events, Event{
					CaseID: "T2", SubCaseID: "prepareFailed", Attempt: 1, ConnSeq: 1, OpSeq: 1, BatchSeq: 1, EventSeq: 90 + seq,
					Kind: KindReached, Evidence: EvidenceStatementLog,
				})
			}
		}, []Violation{{Reason: ReasonEventUnexpected, OpSeq: 1, BatchSeq: 1, Detail: reachedByLog}}},
		{"2 回実行した同じ文を 1 件にまとめれば、2 件目の欠落になる", 0, func(t *testing.T, r *Record) {
			t.Helper()
			for _, kind := range []string{KindCall, KindReached, KindResult} {
				dropEvent(t, r, 3, 0, kind)
			}
			r.Spans = append(r.Spans[:3:3], r.Spans[4])
			r.EndNotices = append(r.EndNotices[:2:2], r.EndNotices[3])
		}, []Violation{
			{Reason: ReasonEventMissing, OpSeq: 3, Detail: KindCall},
			{Reason: ReasonEventMissing, OpSeq: 3, Detail: reachedByLog},
			{Reason: ReasonEventMissing, OpSeq: 3, Detail: KindResult},
			{Reason: ReasonNoticeMissing, OpSeq: 3, Detail: "endNotice"},
			{Reason: ReasonSpanMissing, OpSeq: 3, Detail: SpanOp},
		}},
		{"呼び出しの SQL が違えば、その操作を示す", 4, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 2, 0, KindCall)].SQLShape = "SELECT $1::int4"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 2, Detail: KindCall + ".sqlShape"}}},
		{"準備の SQL が違えば、その操作を示す", 0, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 2, 0, KindPrepare)].SQLShape = "SELECT $1::int4"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 2, Detail: KindPrepare + ".sqlShape"}}},
		{"種類の名前に証拠をつなげた値を、届いた証拠と見なさない", 4, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 2, 0, KindReached)].Kind = reachedByLog
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 2, Detail: reachedByLog + ".kind"}}},
		{"製品の tx の制御に文の名前が付けば、その操作を示す", 4, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 1, 0, KindCall)].QueryName = "thing.read"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 1, Detail: KindCall + ".queryName"}}},
		{"製品の文の名前が違えば、その操作を示す", 4, func(t *testing.T, r *Record) {
			t.Helper()
			r.Events[eventAt(t, *r, 2, 0, KindCall)].QueryName = "thing.write"
		}, []Violation{{Reason: ReasonEventMismatch, OpSeq: 2, Detail: KindCall + ".queryName"}}},
		{"製品の文の親の span の名前が違えば、その操作を示す", 4, func(_ *testing.T, r *Record) {
			r.Spans[1].ParentName = "infrastructure.thing.Write"
		}, []Violation{{Reason: ReasonSpanMismatch, OpSeq: 2, Detail: SpanOp + ".parentName"}}},
		{"製品の文の span が要求の外にあれば、その操作を示す", 4, func(_ *testing.T, r *Record) {
			r.Spans[1].Parent = ParentOther
		}, []Violation{{Reason: ReasonSpanMismatch, OpSeq: 2, Detail: SpanOp + ".parent"}}},
	}
}

func Test_verifyRecord(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			edit   func(*Record)
			reason string
		}{
			"確定の判断が違う":     {func(r *Record) { r.Decision = "unknown" }, ReasonDecision},
			"残った行の数が違う":    {func(r *Record) { r.Rows["t"] = 1 }, ReasonRows},
			"残った行を数えていない":  {func(r *Record) { r.Rows = nil }, ReasonRows},
			"期待していない事実がある": {func(r *Record) { r.Facts = map[string]any{"extra": true} }, ReasonFacts},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				spec, r := loadFixture(t), txRecord()
				tc.edit(&r)
				assert.Equal(t,
					[]Violation{{Reason: tc.reason, CaseID: "T1", SubCaseID: "main"}},
					verifyRecord(spec, spec.Cases[0].SubCases[0], r))
			})
		}
	})
}

func Test_sameFacts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			a, b map[string]any
			want bool
		}{
			{"無いことと空は同じ", nil, map[string]any{}, true},
			{"入れ子の値まで比べて同じなら真", map[string]any{"a": map[string]any{"b": "x"}}, map[string]any{"a": map[string]any{"b": "x"}}, true},
			{"入れ子の値が違えば偽", map[string]any{"a": map[string]any{"b": "x"}}, map[string]any{"a": map[string]any{"b": "y"}}, false},
			{"偽と、事実が無いことは違う", map[string]any{"a": false}, nil, false},
			{"JSON にできない値は、同じとしない", map[string]any{"a": func() {}}, map[string]any{"a": true}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, tc.want, sameFacts(tc.a, tc.b))
			})
		}
	})
}

func Test_compareItems(t *testing.T) {
	t.Parallel()
	key := itemKey{group: groupSpan, op: 1, kind: SpanOp}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("あってもよい項目は、無くても通る", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, compareItems([]item{{key: key, optional: true}}, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("あってもよい項目でも、2 つあれば重複になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				[]Violation{{Reason: ReasonSpanDuplicated, OpSeq: 1, Detail: SpanOp}},
				compareItems([]item{{key: key, optional: true}}, []item{{key: key}, {key: key}}))
		})
	})
}

func Test_itemKey_violation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作と Batch の中の位置を写す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				Violation{Reason: ReasonEventMissing, OpSeq: 2, BatchSeq: 3, Detail: KindCall},
				itemKey{op: 2, batch: 3}.violation(ReasonEventMissing, KindCall))
		})
	})
}

func Test_printable(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない種類の名前は、記録にある文字列のまま出さない", func(t *testing.T) {
			t.Parallel()
			secret := "leaked-value"
			unknown := []Violation{{Reason: ReasonEventUnexpected, OpSeq: 1, Detail: unrecognizedKind}}
			assert.Equal(t, KindCall, printable(KindCall))
			assert.Equal(t, unknown, compareItems(nil, []item{eventItem(Event{OpSeq: 1, Kind: secret})}))
			assert.Equal(t, unknown, compareItems(nil, []item{eventItem(Event{OpSeq: 1, Kind: KindReached, Evidence: secret})}))
			assert.Equal(t, []Violation{{Reason: ReasonEventOrder, OpSeq: 1, Detail: unrecognizedKind}},
				checkOrder([]Event{{OpSeq: 1, EventSeq: 2, Kind: KindCall}, {OpSeq: 1, EventSeq: 1, Kind: secret}}))
		})
	})
}

func Test_differingFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う項目の名前だけを順に返し、照合しない項目は飛ばす", func(t *testing.T) {
			t.Parallel()
			expected := map[string]any{"c": 1, "a": "x", "b": 2, "d": anyValue}
			observed := map[string]any{"c": 2, "a": "y", "b": 2, "d": 9}
			assert.Equal(t, []string{"a", "c"}, differingFields(expected, observed))
		})
	})
}

func Test_checkOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しが先で、番号が重ならなければ通る", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, checkOrder(txRecord().Events))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の重なりを示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Violation{{Reason: ReasonEventOrder, OpSeq: 2, Detail: "eventSeq"}}, checkOrder([]Event{
				{OpSeq: 1, EventSeq: 1, Kind: KindCall}, {OpSeq: 2, EventSeq: 1, Kind: KindCall},
			}))
		})

		t.Run("呼び出しより前の結果を示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Violation{{Reason: ReasonEventOrder, OpSeq: 1, Detail: KindResult}}, checkOrder([]Event{
				{OpSeq: 1, EventSeq: 1, Kind: KindResult}, {OpSeq: 1, EventSeq: 2, Kind: KindCall},
			}))
		})
	})
}

func Test_observedItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("イベント、span、終わりの通知、接続のエラーを 1 件ずつ項目にする", func(t *testing.T) {
			t.Parallel()
			r := txRecord()
			assert.Len(t, observedItems(r), len(r.Events)+len(r.Spans)+len(r.EndNotices)+len(r.ConnectionErrors))
		})
	})
}

func Test_kindOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("届いた証拠にだけ、証拠の種類を添える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, KindReached+":"+EvidenceActivity, kindOf(Event{Kind: KindReached, Evidence: EvidenceActivity}))
			assert.Equal(t, KindResult, kindOf(Event{Kind: KindResult, Evidence: EvidenceActivity}))
		})
	})
}

func Test_eventItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("届いた証拠は、種類ごとに別の項目になる", func(t *testing.T) {
			t.Parallel()
			assert.NotEqual(t,
				eventItem(Event{Kind: KindReached, Evidence: EvidenceStatementLog}).key,
				eventItem(Event{Kind: KindReached, Evidence: EvidenceServerError}).key)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, edit := range map[string]func(*Event){
			"attempt":       func(e *Event) { e.Attempt++ },
			"txSeq":         func(e *Event) { e.TxSeq++ },
			"connSeq":       func(e *Event) { e.ConnSeq++ },
			"bindCount":     func(e *Event) { e.BindCount++ },
			"rowsAffected":  func(e *Event) { e.RowsAffected = new(int64(9)) },
			"rowsReturned":  func(e *Event) { e.RowsReturned = new(int64(9)) },
			"businessCount": func(e *Event) { e.BusinessCount = new(int64(9)) },
		} {
			t.Run(name+" だけが違えば、その項目を示して失敗する", func(t *testing.T) {
				t.Parallel()
				records := allRecords()
				edit(&records[0].Events[eventAt(t, records[0], 2, 0, KindResult)])
				assert.Equal(t, []Violation{{
					Reason: ReasonEventMismatch, CaseID: "T1", SubCaseID: "main", OpSeq: 2, Detail: KindResult + "." + name,
				}}, Verify(loadFixture(t), records))
			})
		}
	})
}

func Test_countText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取れなかった件数と 0 件を区別する", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, countText(nil))
			assert.Equal(t, "0", countText(new(int64(0))))
		})
	})
}

func Test_spanItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親と終了を照合の対象にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				map[string]any{"parent": ParentOp, "parentName": "", "ended": false},
				spanItem(Span{OpSeq: 1, Kind: SpanPrepare, Parent: ParentOp}).fields)
		})
	})
}

func Test_connectionItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQLSTATE と重さを、イベントとは別の項目として照合する", func(t *testing.T) {
			t.Parallel()
			it := connectionItem(ConnectionError{OpSeq: 3, SQLState: "57P01", Severity: "FATAL"})
			assert.Equal(t, groupConnection, it.key.group)
			assert.Equal(t, map[string]any{"sqlState": "57P01", "severity": "FATAL"}, it.fields)
		})
	})
}
