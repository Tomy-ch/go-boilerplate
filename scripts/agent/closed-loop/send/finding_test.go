package send

import (
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_actionable(t *testing.T) {
	t.Parallel()

	assert.False(t, actionable(nil))
	assert.False(t, actionable(map[string]string{"Outcome": "PR ができた", issue.Improvement: "該当なし。", "Evidence": "呼び出しが数えられた"}))
	assert.False(t, actionable(map[string]string{issue.Improvement: "手順を変える"}))
	assert.True(t, actionable(map[string]string{issue.Improvement: "保存手順を追加する", "Evidence": "復元チェックが失敗しました"}))
}

func Test_recordedFinding(t *testing.T) {
	t.Parallel()

	assert.True(t, actionable(recordedFinding(testFinding)))
	assert.Nil(t, recordedFinding("kind: unknown\n## Evidence\n根拠"))
	assert.False(t, actionable(recordedFinding(testFinding+"\nDB_PASS=hunter2secret")))
}

func TestSender_skipsEmptyCodexWindows(t *testing.T) {
	t.Parallel()

	s, o := newSender(t)
	require.NoError(t, os.Remove(filepath.Join(s.Records.Marks, "w1", "feedbackNote")))
	mark(t, s, "w1", map[string]string{"codexSessionId": "s1"})
	s.Model = silentModel(t)

	require.NoError(t, s.Send(t.Context()))
	assert.Empty(t, o.calls)
	assert.Empty(t, o.created)
}

func TestSender_publishesCodexFinding(t *testing.T) {
	t.Parallel()

	s, o := newSender(t)
	mark(t, s, "w1", map[string]string{"codexSessionId": "s1", "feedbackNote": testFinding})
	s.Model = silentModel(t)

	require.NoError(t, s.Send(t.Context()))
	require.Len(t, o.created, 1)
	assert.Contains(t, o.bodies()[0], "client: codex")
	assert.Contains(t, o.bodies()[0], "保存手順を追加する")
}

func Test_state_saveFiltered(t *testing.T) {
	t.Parallel()

	s, o := newSender(t)
	require.NoError(t, os.Remove(filepath.Join(s.Records.Marks, "w1", "feedbackNote")))
	s.Observer = speaking()
	calls := 0
	s.Model = func(string) (string, error) {
		calls++

		return "## Outcome\nPR を作成した\n## Suggested Improvement\n該当なし\n## Evidence\n失敗の内容を特定できない", nil
	}

	require.NoError(t, s.Send(t.Context()))
	require.NoError(t, s.Send(t.Context()))
	assert.Equal(t, 1, calls)
	assert.Empty(t, o.created)
	assert.FileExists(t, filepath.Join(s.Records.Marks, "w1", "feedbackFiltered"))
}
