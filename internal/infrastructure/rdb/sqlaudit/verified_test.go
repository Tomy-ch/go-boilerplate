package sqlaudit

import (
	"encoding/json"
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

		for name, tc := range map[string]struct {
			event           Event
			shape, queryRun string
		}{
			"呼び出しには、文と query_name の名前を付ける": {Event{Kind: KindCall, SQLShape: "SELECT 1"}, "s", "q"},
			"Batch の中の文には、その文の名前を付ける":      {Event{Kind: KindCall, BatchSeq: 1}, "b", ""},
			"準備には、準備した文の名前を付ける":            {Event{Kind: KindPrepare}, "p", ""},
			"結果には、文の名前を付けない":               {Event{Kind: KindResult}, "", ""},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				v := newVerifiedEvent(op, tc.event)
				assert.Equal(t, tc.shape, v.Shape)
				assert.Equal(t, tc.queryRun, v.QueryName)
				assert.Equal(t, 1, v.ConnSeq)
			})
		}
	})
}
