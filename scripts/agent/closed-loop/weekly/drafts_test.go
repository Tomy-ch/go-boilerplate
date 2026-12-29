package weekly

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	mock_exec "go-boilerplate/pkg/exec/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitHub_DraftPrompt(t *testing.T) {
	t.Parallel()

	github, runner := newGitHub(t)
	first := newRow(1, "feedback", "feedback/skill")
	first["body"] = improvable(t, 1, "feedback/skill").Body
	covered := newRow(10, integrationLabel)
	covered["body"] = "## 根拠\n\n- #1"
	appendDraftReads(t, runner, []row{first}, []row{covered})

	prompt, err := github.DraftPrompt(t.Context())

	require.NoError(t, err)
	assert.Empty(t, prompt)
}

func TestGitHub_draftInputs(t *testing.T) {
	t.Parallel()

	github, runner := newGitHub(t)
	appendDraftReads(t, runner, []row{newRow(1)}, []row{newRow(10)})

	feedback, integrations, err := github.draftInputs(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []int{1}, numbersOf(feedback))
	assert.Equal(t, []int{10}, numbersOf(integrations))
}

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

func Test_draftTargets(t *testing.T) {
	t.Parallel()

	closed := improvable(t, 1, "feedback/skill")
	closed.State = stateClosed
	existing := Issue{Number: 10, Body: "## 根拠\n\n- #1"}

	assert.Empty(t, draftTargets([]Issue{closed}, []Issue{existing}, nil))
	targets := draftTargets([]Issue{closed}, []Issue{existing}, map[int]Issue{1: existing})
	require.Len(t, targets, 1)
	assert.Equal(t, 1, targets[0].Number)
	assert.Equal(t, stateClosed, closed.State)
}

func Test_existingDrafts(t *testing.T) {
	t.Parallel()

	batch := strings.Repeat("a", 64)
	first := Issue{Number: 10, Body: draftBody(batch, 1, 2, []int{1}, Concern{Sources: []int{1}})}
	existing, err := existingDrafts([]Issue{first}, batch)

	require.NoError(t, err)
	assert.Equal(t, map[int]Issue{1: first}, existing)

	duplicate := first
	duplicate.Number = 11
	_, err = existingDrafts([]Issue{first, duplicate}, batch)

	require.ErrorIs(t, err, errDraftMarkerClash)
}

func Test_draftBodies(t *testing.T) {
	t.Parallel()

	answer := "## 手順\nsources: 1, 99\nkinds: skill\n手順を確認する"
	concerns, err := ParseConcerns(answer, []Source{material(1)})
	require.NoError(t, err)

	_, err = draftBodies(answer, strings.Repeat("a", 64), concerns)

	require.ErrorIs(t, err, errUnknownSource)
}

func Test_integrationSources(t *testing.T) {
	t.Parallel()

	body := draftBody(strings.Repeat("a", 64), 1, 2, []int{1, 2}, Concern{Sources: []int{1}})

	assert.ElementsMatch(t, []int{1, 1, 2}, integrationSources(body))
	assert.Equal(t, []int{3}, integrationSources("## 根拠\n\n- #3"))
}

func Test_reservedDraftSources(t *testing.T) {
	t.Parallel()

	body := draftBody(strings.Repeat("a", 64), 1, 2, []int{1, 2}, Concern{Sources: []int{1}})

	assert.Equal(t, []int{1, 2}, reservedDraftSources(body))
	assert.Empty(t, reservedDraftSources("## 根拠\n\n- #1"))
}

func Test_draftBody(t *testing.T) {
	t.Parallel()

	batch := strings.Repeat("a", 64)
	body := draftBody(batch, 1, 2, []int{1, 2}, Concern{Body: "手順を確認する", Sources: []int{1, 1}})

	assert.Contains(t, body, "<!-- closed-loop-draft:"+batch+":1:2 -->\n")
	assert.Contains(t, body, "<!-- closed-loop-draft-sources:1,2 -->\n")
	assert.True(t, strings.HasSuffix(body, "手順を確認する\n\n## 根拠\n\n- #1"))
}

func appendDraftReads(t *testing.T, runner *mock_exec.MockRunner, feedback, integrations []row) {
	t.Helper()

	runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
		"api", "--hostname", "github.com", "--paginate", "--slurp",
		"repos/example/feedback/issues?state=all&labels=feedback&sort=created&direction=asc&per_page=100",
	}).Return([]byte(pagesJSON(t, feedback)), nil)
	runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
		"api", "--hostname", "github.com", "--paginate", "--slurp",
		"repos/example/feedback/issues?state=all&labels=feedback-integration&per_page=100",
	}).Return([]byte(pagesJSON(t, integrations)), nil)
}
