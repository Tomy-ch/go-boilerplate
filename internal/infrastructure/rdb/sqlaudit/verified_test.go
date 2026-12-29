package sqlaudit

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_newVerified(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版の事実は ID と版と状態だけを写し、区間ごとに件数を付ける", func(t *testing.T) {
			t.Parallel()
			spec := loadFixture(t)
			spec.LibraryFacts = []LibraryFact{{ID: "F", Version: "v1", Status: "confirmed", Statement: "SELECT 1"}}
			v := newVerified(spec, nil, wantSource(), []Record{batchRecord()})
			assert.Equal(t, []VerifiedFact{{ID: "F", Version: "v1", Status: "confirmed"}}, v.LibraryFacts)
			assert.Equal(t, wantSource(), v.Source)
			assert.Equal(t, spec.FixedVersions, v.FixedVersions)
			require.Len(t, v.Records, 1)
			assert.Equal(t, CountOf(batchRecord().Events), v.Records[0].Counts)
			assert.Equal(t, "read", v.Records[0].Events[1].Shape)
		})
	})
}

func Test_newVerifiedRecord(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL の本文、文字列の事実、照合していない値を出さない", func(t *testing.T) {
			t.Parallel()
			const unverified = "observed-value"
			r := canceledRecord()
			r.Facts = map[string]any{"plan": unverified, "business": float64(2), "same": true}
			r.Observers = append(r.Observers, unverified)
			r.Events[0].QueryName, r.Spans[0].ParentName = unverified, unverified
			v := newVerifiedRecord(loadFixture(t).Cases[2].SubCases[0], r)

			assert.Equal(t, map[string]any{"business": float64(2), "same": true}, v.Facts)
			assert.Zero(t, v.Events[0].ConnSeq)
			b, err := json.Marshal(v)
			require.NoError(t, err)
			assert.NotContains(t, string(b), unverified)
			assert.NotContains(t, string(b), "SELECT")
		})

		t.Run("記録の並びが違っても、イベントを起きた順に並べる", func(t *testing.T) {
			t.Parallel()
			sub, r := loadFixture(t).Cases[3].SubCases[0], productRecord()
			want := newVerifiedRecord(sub, r).Events
			slices.Reverse(r.Events)
			assert.Equal(t, want, newVerifiedRecord(sub, r).Events)
		})

		t.Run("製品の操作には、期待値の query_name と親の span の名前を付ける", func(t *testing.T) {
			t.Parallel()
			v := newVerifiedRecord(loadFixture(t).Cases[3].SubCases[0], productRecord())
			assert.Equal(t, "thing.read", v.Events[3].QueryName)
			assert.Equal(t, []string{ParentRequest, "infrastructure.thing.Read"}, []string{v.Spans[0].ParentName, v.Spans[1].ParentName})
		})
	})
}

func Test_newVerifiedEvent(t *testing.T) {
	t.Parallel()
	op := OpSpec{Shape: "s", PrepareShape: "p", QueryName: "q", ConnSeq: 1, Batch: []BatchSpec{{Shape: "b", BatchSeq: 1}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しには、期待値の文と query_name の名前を付ける", func(t *testing.T) {
			t.Parallel()
			v := newVerifiedEvent(op, Event{Kind: KindCall, SQLShape: "SELECT 1", QueryName: "observed"})
			assert.Equal(t, VerifiedEvent{ConnSeq: 1, Kind: KindCall, Shape: "s", QueryName: "q"}, v)
		})

		t.Run("Batch の中の文には、その文の名前を付ける", func(t *testing.T) {
			t.Parallel()
			v := newVerifiedEvent(op, Event{Kind: KindCall, BatchSeq: 1})
			assert.Equal(t, VerifiedEvent{ConnSeq: 1, BatchSeq: 1, Kind: KindCall, Shape: "b"}, v)
		})

		t.Run("準備には、準備した文の名前だけを付ける", func(t *testing.T) {
			t.Parallel()
			v := newVerifiedEvent(op, Event{Kind: KindPrepare, QueryName: "observed"})
			assert.Equal(t, VerifiedEvent{ConnSeq: 1, Kind: KindPrepare, Shape: "p"}, v)
		})

		t.Run("結果には、文の名前を付けず、0 を含む件数を写す", func(t *testing.T) {
			t.Parallel()
			v := newVerifiedEvent(op, Event{
				Kind: KindResult, RowsAffected: new(int64(0)), RowsReturned: new(int64(1)), BusinessCount: new(int64(2)),
			})
			assert.Equal(t, VerifiedEvent{
				ConnSeq: 1, Kind: KindResult, RowsAffected: new(int64(0)), RowsReturned: new(int64(1)), BusinessCount: new(int64(2)),
			}, v)
		})
	})
}
