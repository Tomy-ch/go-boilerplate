package send

import (
	"slices"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workerCheckpoint = "kind: ci\n## Friction\n手動の再実行が必要でした\n" +
	"## Evidence\n初回のチェックが失敗しました\n## Suggested Improvement\nチェックの再試行条件を記録する"

func TestSender_plansWorkerWindowsWithoutSessionFindings(t *testing.T) {
	t.Parallel()

	s, _ := newSender(t)
	mark(t, s, "ordinary", map[string]string{"codexSessionId": "s1", "implStartedAt": ""})
	mark(t, s, "worker-metrics", map[string]string{"codexSessionId": "s2", "worker": "true", "implStartedAt": ""})
	mark(t, s, "worker-finding", map[string]string{"codexSessionId": "s3", "worker": "true", "workerNote": workerCheckpoint, "implStartedAt": ""})

	plan, err := s.plan("")

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"w1", "worker-metrics", "worker-finding"}, jobIDs(plan))
}

func Test_workerFinding(t *testing.T) {
	t.Parallel()

	t.Run("分類と根拠を備えた所見だけを公開用に整える", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, map[string]string{
			"kind": "ci", "Friction": "手動の再実行が必要でした", "Evidence": "初回のチェックが失敗しました",
			issue.Improvement: "チェックの再試行条件を記録する",
		}, workerFinding(workerCheckpoint))
		assert.Nil(t, workerFinding(workerCheckpoint+"\nDB_PASS=hunter2secret"))
		assert.Nil(t, workerFinding("kind: ci\n## Suggested Improvement\n改善する"))
	})
}

func Test_delivery_sendWorker(t *testing.T) {
	t.Parallel()

	t.Run("試行を控えて専用Issueに数値だけを送り、索引に記録する", func(t *testing.T) {
		t.Parallel()
		d, o := newDelivery(t)
		d.workerSink = 41
		d.workerSeen = map[string]issue.Observation{}
		target := measured()
		target.window.Worker = true
		target.observation.Branch = "feature/private"
		d.Create = func(args ...string) (string, error) {
			require.FileExists(t, d.state.attemptFile("w1"))
			assert.Equal(t, "repos/team/app/issues/41/comments", args[len(args)-1])
			assert.True(t, slices.ContainsFunc(args, func(arg string) bool {
				return arg == "body="+issue.WorkerCommentPrefix+workerBodyForTest(*target)
			}))

			return "OWNER", nil
		}
		d.Model = silentModel(t)

		assert.Equal(t, sent, settledAs(t, d, target))
		assert.Empty(t, o.created)
		assert.False(t, needsSend(d.store.find("w1")))
		assert.NoFileExists(t, d.state.attemptFile("w1"))
	})

	t.Run("応答が失われても同じ担当のコメントがあれば再投稿しない", func(t *testing.T) {
		t.Parallel()
		d, o := newDelivery(t)
		attempted(t, d, testURL)
		target := measured()
		target.window.Worker = true
		d.workerSink = 41
		d.workerSeen = map[string]issue.Observation{"w1": target.observation}

		assert.Equal(t, sent, settledAs(t, d, target))
		assert.Empty(t, o.created)
		assert.NoFileExists(t, d.state.attemptFile("w1"))
	})

	t.Run("所見付きの担当には通常のFeedback Issueを作る", func(t *testing.T) {
		t.Parallel()
		d, o := newDelivery(t)
		o.labels = `[{"name":"feedback"},{"name":"feedback/ci"}]`
		d.Model = silentModel(t)
		target := measured()
		target.window.Worker = true
		target.window.WorkerNote = workerCheckpoint

		assert.Equal(t, sent, settledAs(t, d, target))
		require.Len(t, o.created, 1)
		assert.Contains(t, o.bodies()[0], "チェックの再試行条件を記録する")
		assert.Equal(t, []string{"--label", "feedback", "--label", "feedback/ci"}, o.created[0][8:])
	})
}

func workerBodyForTest(target observed) string {
	target.observation.Branch, target.observation.BranchState = "", ""
	target.observation.SummaryState = issue.SummaryDisabled

	return target.observation.Block()
}
