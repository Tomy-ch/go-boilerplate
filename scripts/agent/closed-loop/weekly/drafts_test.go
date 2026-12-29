package weekly

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitHub_PublishDrafts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成済みの案を飛ばし、残りの案だけを起票する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			answer := "## 手順の入口\nsources: 1\nkinds: skill\n対象の手順を確認する\n\n## 手順の出口\nsources: 2\nkinds: skill\n結果の確認手順をそろえる"
			concerns, err := ParseConcerns(answer, []Source{material(1), material(2)})
			require.NoError(t, err)

			batch := fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))
			batchSources := []int{1, 2}
			closed := newRow(1, "feedback", "feedback/skill")
			closed["body"] = improvable(t, 1, "feedback/skill").Body
			closed["state"] = "closed"
			feedback := newRow(2, "feedback", "feedback/skill")
			feedback["body"] = improvable(t, 2, "feedback/skill").Body
			first := newRow(10, integrationLabel)
			first["body"] = draftBody(batch, 1, 2, batchSources, concerns[0])
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"api", "--hostname", "github.com", "--paginate", "--slurp",
				"repos/example/feedback/issues?state=all&labels=feedback&sort=created&direction=asc&per_page=100",
			}).Return([]byte(pagesJSON(t, []row{closed, feedback})), nil)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"api", "--hostname", "github.com", "--paginate", "--slurp",
				"repos/example/feedback/issues?state=all&labels=feedback-integration&per_page=100",
			}).Return([]byte(pagesJSON(t, []row{first})), nil)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"issue", "create", "--repo", "github.com/example/feedback", "--title", concerns[1].Title,
				"--body", draftBody(batch, 2, 2, batchSources, concerns[1]), "--label", integrationLabel, "--label", "feedback/skill",
			}).Return([]byte("https://github.com/example/feedback/issues/11\n"), nil)

			numbers, err := github.PublishDrafts(t.Context(), answer)

			require.NoError(t, err)
			assert.Equal(t, []int{10, 11}, numbers)
		})
	})
}

func TestUncoveredSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中の計画が予約した元Issueを除き、無関係なIssueは残す", func(t *testing.T) {
			t.Parallel()

			batch := fmt.Sprintf("%x", sha256.Sum256([]byte("前回の計画")))
			published := Issue{Number: 10, Body: draftBody(batch, 1, 2, []int{1, 2}, Concern{Sources: []int{1}})}

			got := UncoveredSources([]Source{material(1), material(2), material(3)}, []Issue{published})

			assert.Equal(t, []Source{material(3)}, got)
		})
	})
}
