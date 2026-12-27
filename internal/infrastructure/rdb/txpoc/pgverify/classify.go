package pgverify

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// 子ケースと親ケースの区分です。
const (
	ClassSatisfied   Class = "satisfied"
	ClassConditional Class = "conditional"
	ClassUnverified  Class = "unverified"
	ClassFailed      Class = "failed"
)

const reasonNoCopy = "no copy observed from its transaction to its data"

var sqlStatePattern = regexp.MustCompile(`^[0-9A-Z]{5}$`)

// Class は、照合の結果の区分です。
type Class string

// Result は、1 つの子ケースの区分と、その理由です。
type Result struct {
	SubCaseID     string         `json:"subCaseId"`
	Class         Class          `json:"class"`
	Reasons       []string       `json:"reasons,omitempty"`
	PredictedForm string         `json:"predictedForm"`
	Form          string         `json:"form,omitempty"`
	Condition     string         `json:"condition,omitempty"`
	Observed      map[string]any `json:"observed,omitempty"`
	Events        []Event        `json:"events,omitempty"`
	Observers     []string       `json:"observers,omitempty"`
}

// Classify は、記録 rec を sub と照合します。記録が無いか、確かめる場所に届いていなければ ClassUnverified を返します。
// 違いも試験の失敗も無くても、試験の成功の記録が無ければ、成立にせず ClassUnverified を返します。
func Classify(sub SubCase, rec *Record, log TestLog) Result {
	res := Result{SubCaseID: sub.ID, Class: ClassUnverified, PredictedForm: sub.Forms.Predicted}
	if rec == nil {
		res.Reasons = []string{"no record"}
		return res
	}
	res.Form, res.Events, res.Observers = knownForm(sub.Forms, rec.Form), rec.Events, rec.Observers
	res.Observed = keepObserved(sub.Contract, rec.Observed)
	if !rec.Reached {
		res.Reasons = []string{"injection point not reached"}
		return res
	}

	connected := !needsCopy(sub) || copyConnected(rec.Events)
	if !connected && slices.Contains(sub.AbsentEvents, "copyDone") {
		// COPY の途中で起こす異常は、データが送られたところまで進んでいなければ、起こせていない。
		res.Reasons = []string{reasonNoCopy}
		return res
	}

	condition, allowed := sub.Forms.Allowed[rec.Form]
	res.Reasons = append(contractMismatches(sub.Contract, rec.Observed), eventMismatches(sub, rec.Events)...)
	if !allowed || slices.Contains(sub.Forms.Forbidden, rec.Form) {
		res.Reasons = append(res.Reasons, "form not allowed: "+res.Form)
	}
	if !connected {
		res.Reasons = append(res.Reasons, reasonNoCopy)
	}
	status := log.tests[rec.TestName]
	if status == actionFail {
		res.Reasons = append(res.Reasons, "test failed")
	}
	switch {
	case len(res.Reasons) > 0:
		res.Class = ClassFailed
	case status != actionPass:
		res.Reasons = []string{"no pass record of the test"}
	case condition == nil:
		res.Class = ClassSatisfied
	default:
		res.Class = ClassConditional
		res.Condition = *condition
	}
	return res
}

// knownForm は、期待値に無い書き方の名前を、結果へ写さずに "unlisted" に替えます。
func knownForm(forms Forms, form string) string {
	if _, ok := forms.Allowed[form]; ok || form == forms.Predicted || slices.Contains(forms.Forbidden, form) {
		return form
	}
	return "unlisted"
}

// checkOwner は、rec を測った試験が、その親ケースを受け持つ試験 owner でなければ、res を未検証にします。
func checkOwner(res Result, rec *Record, owner string) Result {
	if rec == nil {
		return res
	}
	name, _, _ := strings.Cut(rec.TestName, "/")
	if owner == "" || name != owner {
		res.Class = worse(res.Class, ClassUnverified)
		res.Reasons = append(res.Reasons, "not measured by the test of this case")
	}
	return res
}

func worse(a, b Class) Class {
	order := []Class{ClassSatisfied, ClassConditional, ClassUnverified, ClassFailed}
	if slices.Index(order, a) > slices.Index(order, b) {
		return a
	}
	return b
}

func contractMismatches(contract, observed map[string]any) []string {
	var out []string
	for key, want := range contract {
		got, ok := observed[key]
		switch {
		case !ok:
			out = append(out, "missing: "+key)
		case !sameJSON(want, got):
			out = append(out, "mismatch: "+key)
		}
	}
	sort.Strings(out)
	return out
}

func sameJSON(a, b any) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

func eventMismatches(sub SubCase, events []Event) []string {
	kinds := map[string]bool{}
	for _, e := range events {
		kinds[e.Kind] = true
	}
	var out []string
	for _, kind := range sub.RequiredEvents {
		if !kinds[kind] {
			out = append(out, "missing event: "+kind)
		}
	}
	for _, kind := range sub.AbsentEvents {
		if kinds[kind] {
			out = append(out, "unexpected event: "+kind)
		}
	}
	return out
}

// needsCopy は、sub が、COPY のデータが送られたところまで進んだことを前提にするかを返します。
func needsCopy(sub SubCase) bool {
	return slices.Contains(sub.RequiredEvents, "copyAccepted") && slices.Contains(sub.RequiredEvents, "copyData")
}

// copyConnected は、同じ接続の同じ tx で、tx の開始の後に、1 つの文の送信、COPY の受け入れ、データの送信が、この順に起きたかを返します。
func copyConnected(events []Event) bool {
	type copyOp struct{ attempt, conn, tx, op int }
	last := map[copyOp]string{}
	for _, e := range events {
		tx := copyOp{attempt: e.Attempt, conn: e.ConnSeq, tx: e.TxSeq}
		key := tx
		key.op = e.OpSeq
		switch {
		case e.Kind == "txBegin":
			last[tx] = e.Kind
		case e.Kind == "sent" && last[tx] == "txBegin":
			last[key] = e.Kind
		case e.Kind == "copyAccepted" && last[key] == "sent":
			last[key] = e.Kind
		case e.Kind == "copyData" && last[key] == "copyAccepted":
			return true
		}
	}
	return false
}

func keepObserved(contract, observed map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range observed {
		want, listed := contract[key]
		if isScalar(value) || (listed && (sameJSON(want, value) || isCodeOrList(value))) {
			out[key] = value
		}
	}
	return out
}

func isScalar(value any) bool {
	switch value.(type) {
	case bool, json.Number:
		return true
	}
	return false
}

// isCodeOrList は、期待と違っていても結果に残してよい値かを返します。SQLSTATE の形の文字列と、数か真偽値だけの並びです。
func isCodeOrList(value any) bool {
	switch v := value.(type) {
	case string:
		return sqlStatePattern.MatchString(v)
	case []any:
		return !slices.ContainsFunc(v, func(e any) bool { return !isScalar(e) })
	}
	return false
}
