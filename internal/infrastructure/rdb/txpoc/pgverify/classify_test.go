package pgverify

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて合い、書き方に条件が無ければ成立", func(t *testing.T) {
			t.Parallel()
			rec := copyRecord("panic")
			got := Classify(miniSpec(t).Cases[1].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassSatisfied, got.Class)
			assert.Empty(t, got.Reasons)
			assert.Empty(t, got.Condition)
		})

		t.Run("すべて合い、書き方に条件があれば条件付き", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Observed["extraText"] = "写さない"
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, Result{
				SubCaseID: "get", Class: ClassConditional, Reasons: got.Reasons, PredictedForm: "gen", Form: "gen",
				Condition: "typecheck", Observed: getRecord().Observed, Events: getRecord().Events,
			}, got)
			assert.Empty(t, got.Reasons)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録が無ければ未検証", func(t *testing.T) {
			t.Parallel()
			got := Classify(miniSpec(t).Cases[0].SubCases[0], nil, passedLog())
			assert.Equal(t, ClassUnverified, got.Class)
			assert.Equal(t, []string{"no record"}, got.Reasons)
		})

		t.Run("注入点に届いていなければ、値が合わなくても未検証", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Reached = false
			rec.Observed["rows"] = json.Number("2")
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassUnverified, got.Class)
			assert.Equal(t, []string{"injection point not reached"}, got.Reasons)
		})

		t.Run("値が違えば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Observed["rows"] = json.Number("2")
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"mismatch: rows"}, got.Reasons)
		})

		t.Run("型が違えば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Observed["rows"] = "1"
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"mismatch: rows"}, got.Reasons)
		})

		t.Run("項目が欠けていれば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			delete(rec.Observed, "rows")
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"missing: rows"}, got.Reasons)
		})

		t.Run("NUMERIC の精度が落ちていれば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Observed["amount"] = "0.1"
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"mismatch: amount"}, got.Reasons)
		})

		t.Run("必須のイベントが無ければ不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Events = nil
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"missing event: sent"}, got.Reasons)
		})

		t.Run("値が合っても、禁じた Raw で書いていれば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Form = "raw"
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"form not allowed: raw"}, got.Reasons)
		})

		t.Run("一覧に無い書き方は不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			rec.Form = "other"
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, passedLog())
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"form not allowed: unlisted"}, got.Reasons)
		})

		t.Run("許す一覧と禁じる一覧の両方にある書き方は不成立", func(t *testing.T) {
			t.Parallel()
			sub := miniSpec(t).Cases[0].SubCases[0]
			sub.Forms.Forbidden = []string{"gen"}
			rec := getRecord()
			assert.Equal(t, ClassFailed, Classify(sub, &rec, passedLog()).Class)
		})

		t.Run("値が合っても、試験が失敗していれば不成立", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, TestLog{tests: map[string]string{"TestGet": actionFail}})
			assert.Equal(t, ClassFailed, got.Class)
			assert.Equal(t, []string{"test failed"}, got.Reasons)
		})

		t.Run("値が合っても、試験の終了の記録が無ければ未検証", func(t *testing.T) {
			t.Parallel()
			rec := getRecord()
			got := Classify(miniSpec(t).Cases[0].SubCases[0], &rec, TestLog{tests: map[string]string{"TestGet": ""}})
			assert.Equal(t, ClassUnverified, got.Class)
			assert.Equal(t, []string{"no pass record of the test"}, got.Reasons)
		})
	})
}

func Test_worse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成立・条件付き・未検証・不成立の順に悪いものを、並びによらず選ぶ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ClassConditional, worse(ClassSatisfied, ClassConditional))
			assert.Equal(t, ClassUnverified, worse(ClassUnverified, ClassConditional))
			assert.Equal(t, ClassFailed, worse(ClassUnverified, ClassFailed))
			assert.Equal(t, ClassFailed, worse(ClassFailed, ClassSatisfied))
		})
	})
}

func Test_contractMismatches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期待に無い項目が多くても、合わない所は無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, contractMismatches(map[string]any{"a": nil}, map[string]any{"a": nil, "b": true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けと違いを、名前の順に並べて返す", func(t *testing.T) {
			t.Parallel()
			got := contractMismatches(map[string]any{"c": true, "b": nil, "a": "x"}, map[string]any{"a": "y", "c": true})
			assert.Equal(t, []string{"mismatch: a", "missing: b"}, got)
		})
	})
}

func Test_sameJSON(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身の同じ入れ子の値は等しい", func(t *testing.T) {
			t.Parallel()
			assert.True(t, sameJSON(map[string]any{"a": []any{json.Number("1"), nil}}, map[string]any{"a": []any{json.Number("1"), nil}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並びが違えば等しくない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameJSON([]any{"a", "b"}, []any{"b", "a"}))
		})

		t.Run("空の並びと null は等しくない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameJSON([]any{}, nil))
		})

		t.Run("JSON にできない値は等しくない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameJSON(make(chan int), make(chan int)))
			assert.False(t, sameJSON(nil, make(chan int)))
		})
	})
}

func Test_eventMismatches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須があり、あってはならないものが無ければ、合わない所は無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(
				t,
				eventMismatches(
					SubCase{RequiredEvents: []string{"sent"}, AbsentEvents: []string{"txCommit"}},
					[]Event{{Kind: "sent"}, {Kind: "result"}},
				),
			)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足りないものと、あってはならないものを返す", func(t *testing.T) {
			t.Parallel()
			got := eventMismatches(SubCase{RequiredEvents: []string{"sent"}, AbsentEvents: []string{"txCommit"}}, []Event{{Kind: "txCommit"}})
			assert.Equal(t, []string{"missing event: sent", "unexpected event: txCommit"}, got)
		})

		t.Run("COPY の受け入れとデータが別の接続のものなら、合わない所として返す", func(t *testing.T) {
			t.Parallel()
			got := eventMismatches(SubCase{RequiredEvents: []string{"copyAccepted", "copyData"}},
				[]Event{{Kind: "sent", ConnSeq: 1, OpSeq: 1}, {Kind: "copyAccepted", ConnSeq: 1, OpSeq: 1}, {Kind: "copyData", ConnSeq: 2, OpSeq: 1}})
			assert.Equal(t, []string{"sent, copyAccepted and copyData are not of one copy"}, got)
		})
	})
}

func Test_copyConnected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ接続の同じ文で、送信、受け入れ、データの順にあれば真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, copyConnected([]Event{
				{Kind: "sent", ConnSeq: 1, OpSeq: 3},
				{Kind: "copyAccepted", ConnSeq: 1, OpSeq: 3},
				{Kind: "sent", ConnSeq: 2, OpSeq: 4},
				{Kind: "copyData", ConnSeq: 1, OpSeq: 3},
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の文のデータは偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, copyConnected([]Event{
				{Kind: "sent", ConnSeq: 1, OpSeq: 3}, {Kind: "copyAccepted", ConnSeq: 1, OpSeq: 3}, {Kind: "copyData", ConnSeq: 1, OpSeq: 4},
			}))
		})

		t.Run("文の送信が残っていなければ偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, copyConnected([]Event{
				{Kind: "copyAccepted", ConnSeq: 1, OpSeq: 3}, {Kind: "copyData", ConnSeq: 1, OpSeq: 3},
			}))
		})

		t.Run("受け入れより前のデータは偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, copyConnected([]Event{
				{Kind: "sent", ConnSeq: 1, OpSeq: 3}, {Kind: "copyData", ConnSeq: 1, OpSeq: 3}, {Kind: "copyAccepted", ConnSeq: 1, OpSeq: 3},
			}))
		})
	})
}

func Test_keepObserved(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期待にある項目と、真偽値と数値だけを写す", func(t *testing.T) {
			t.Parallel()
			got := keepObserved(map[string]any{"want": "x"}, map[string]any{
				"want": "x", "flag": false, "count": json.Number("3"), "text": "z", "list": []any{"z"},
			})
			assert.Equal(t, map[string]any{"want": "x", "flag": false, "count": json.Number("3")}, got)
		})

		t.Run("期待と違う値は、コードと数の並びだけを残し、文章やオブジェクトは写さない", func(t *testing.T) {
			t.Parallel()
			want := map[string]any{"state": "23505", "binds": []any{json.Number("1")}, "text": "x", "object": json.Number("1")}
			got := keepObserved(want, map[string]any{
				"state": "42P01", "binds": []any{json.Number("2")}, "text": "host=db",
				"object": map[string]any{"mail": "someone@example.invalid"},
			})
			assert.Equal(t, map[string]any{"state": "42P01", "binds": []any{json.Number("2")}}, got)
		})
	})
}

func Test_checkOwner(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け持ちの試験の子なら、結果を変えない", func(t *testing.T) {
			t.Parallel()
			got := checkOwner(Result{Class: ClassSatisfied}, &Record{TestName: "TestA/子"}, "TestA")
			assert.Equal(t, Result{Class: ClassSatisfied}, got)
		})

		t.Run("記録が無ければ、結果を変えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Result{Class: ClassUnverified}, checkOwner(Result{Class: ClassUnverified}, nil, "TestA"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の先頭が同じだけの別の試験は未検証", func(t *testing.T) {
			t.Parallel()
			got := checkOwner(Result{Class: ClassSatisfied}, &Record{TestName: "TestAB/子"}, "TestA")
			assert.Equal(t, ClassUnverified, got.Class)
			assert.NotEmpty(t, got.Reasons)
		})

		t.Run("受け持ちの試験が決まっていなければ未検証", func(t *testing.T) {
			t.Parallel()
			got := checkOwner(Result{Class: ClassSatisfied}, &Record{}, "")
			assert.Equal(t, ClassUnverified, got.Class)
		})

		t.Run("不成立は未検証に弱めない", func(t *testing.T) {
			t.Parallel()
			got := checkOwner(Result{Class: ClassFailed}, &Record{TestName: "TestB"}, "TestA")
			assert.Equal(t, ClassFailed, got.Class)
		})
	})
}

func Test_isScalar(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真偽値と数だけが真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isScalar(true))
			assert.True(t, isScalar(json.Number("1")))
			assert.False(t, isScalar("1"))
			assert.False(t, isScalar(nil))
		})
	})
}

func Test_isCodeOrList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQLSTATE の形の文字列と、数の並びは真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isCodeOrList("42P01"))
			assert.True(t, isCodeOrList([]any{json.Number("1"), true}))
		})

		t.Run("文章、文章を含む並び、オブジェクトは偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isCodeOrList("42P01 host=db"))
			assert.False(t, isCodeOrList([]any{json.Number("1"), "text"}))
			assert.False(t, isCodeOrList(map[string]any{"a": true}))
		})
	})
}

func Test_knownForm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期待値にある名前だけをそのまま返す", func(t *testing.T) {
			t.Parallel()
			forms := Forms{Predicted: "gen", Allowed: map[string]*string{"field": nil}, Forbidden: []string{"raw"}}
			assert.Equal(t, "gen", knownForm(forms, "gen"))
			assert.Equal(t, "field", knownForm(forms, "field"))
			assert.Equal(t, "raw", knownForm(forms, "raw"))
			assert.Equal(t, "unlisted", knownForm(forms, "host=db"))
		})
	})
}
