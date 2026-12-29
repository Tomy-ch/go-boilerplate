package issue

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerSink(t *testing.T) {
	t.Parallel()

	t.Run("専用ラベルのIssueから複数ページのコメントを読む", func(t *testing.T) {
		t.Parallel()
		var calls [][]string
		number, observations, err := WorkerSink(func(args ...string) (string, error) {
			calls = append(calls, args)
			if len(calls) == 1 {
				return `[[],[{"number":41,"body":"<!-- closed-loop-worker-sink:v1 -->\n集計"}]]`, nil
			}

			return "[[],[]]", nil
		}, "team/app")
		require.NoError(t, err)
		assert.Equal(t, 41, number)
		assert.Empty(t, observations)
		assert.Equal(t, [][]string{
			{"--slurp", "repos/team/app/issues?state=open&labels=feedback-worker-observations&per_page=100"},
			{"--slurp", "repos/team/app/issues/41/comments?per_page=100"},
		}, calls)
	})
}

func Test_workerSinkNumber(t *testing.T) {
	t.Parallel()

	t.Run("同じマーカーを持つIssueが複数あれば失敗する", func(t *testing.T) {
		t.Parallel()
		number, err := workerSinkNumber(`[[{"number":1,"body":"<!-- closed-loop-worker-sink:v1 -->\nA"},` +
			`{"number":2,"body":"<!-- closed-loop-worker-sink:v1 -->\nB"}]]`)
		require.ErrorIs(t, err, errWorkerSink)
		assert.Zero(t, number)
	})

	t.Run("PRとマーカーの無いIssueは候補にしない", func(t *testing.T) {
		t.Parallel()
		number, err := workerSinkNumber(`[[{"number":1,"body":"A"},` +
			`{"number":2,"body":"<!-- closed-loop-worker-sink:v1 -->\nB","pull_request":{}}]]`)
		require.NoError(t, err)
		assert.Zero(t, number)
	})
}

func Test_workerComments(t *testing.T) {
	t.Parallel()

	t.Run("書き込み権限のある投稿者の完全な観測を担当IDで重複排除する", func(t *testing.T) {
		t.Parallel()
		w := Observation{WindowID: "w1", Client: "claude", Kind: "cluster-worker", ClosedAt: new(int64(100)), ToolCalls: new(4)}
		body := WorkerCommentPrefix + w.Block()
		pages := [][]map[string]string{
			{{"author_association": "NONE", "body": body}, {"author_association": "OWNER", "body": body + "\n追加文"}},
			{{"author_association": "MEMBER", "body": body}, {"author_association": "COLLABORATOR", "body": body}},
		}
		input, err := json.Marshal(pages)
		require.NoError(t, err)
		observations, err := workerComments(string(input))
		require.NoError(t, err)
		require.Len(t, observations, 1)
		assert.Equal(t, w.Block(), observations["w1"].Block())
	})
}
