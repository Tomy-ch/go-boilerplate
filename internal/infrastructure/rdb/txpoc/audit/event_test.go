package audit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCountOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("tx の制御は業務の文に数えず、証拠の無い COMMIT は届いた数にも実行の数にも入れない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 4, Reached: 3, Executed: 3, Business: 2, Undetermined: 1}, CountOf(txRecord().Events))
		})

		t.Run("Batch の本体は呼び出し 1 回で、業務の文は中の文で数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 1, Reached: 2, Executed: 2, Business: 2}, CountOf(batchRecord().Events))
		})

		t.Run("拒否された操作は届いた数だけに入り、実行していない文は不明に入れない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 1, Reached: 1, Rejected: 1, Business: 1}, CountOf(rejectedBatchRecord().Events))
		})

		t.Run("送っていない文は不明に入れない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 1, Business: 1}, CountOf([]Event{
				{OpSeq: 1, Kind: KindCall, SQLShape: "SELECT $1::int4"},
				{OpSeq: 1, Kind: KindResult, Outcome: OutcomeNotSent},
			}))
		})

		t.Run("証拠が 2 種類ある文も、届いた数は 1 件", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 1, Reached: 1, Executed: 1, Rejected: 1, Business: 1}, CountOf([]Event{
				{OpSeq: 1, Kind: KindCall, SQLShape: "INSERT"},
				{OpSeq: 1, Kind: KindReached, Evidence: EvidenceStatementLog},
				{OpSeq: 1, Kind: KindReached, Evidence: EvidenceServerError},
				{OpSeq: 1, Kind: KindResult, Outcome: OutcomeError},
			}))
		})

		t.Run("準備の失敗が準備と操作の両方に SQLSTATE を残しても、拒否は 1 件", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{Calls: 1, Reached: 1, Rejected: 1, Business: 1}, CountOf([]Event{
				{OpSeq: 1, Kind: KindCall, SQLShape: "SELEC $1"},
				{OpSeq: 1, Kind: KindPrepare, SQLShape: "SELEC $1", Outcome: OutcomeError, SQLState: "42601"},
				{OpSeq: 1, Kind: KindReached, Evidence: EvidenceServerError},
				{OpSeq: 1, Kind: KindResult, Outcome: OutcomeError, SQLState: "42601"},
			}))
		})

		t.Run("イベントが無ければすべて 0", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, Counts{}, CountOf(nil))
		})
	})
}
