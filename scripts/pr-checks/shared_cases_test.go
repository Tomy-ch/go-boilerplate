package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sharedCasesDigest は、shared-cases.json を jq -S -c . で整えた出力の sha256 です。
// 例を直すときは revision を上げ、共有するすべてのリポジトリで、例とこの値を同じにします。
const sharedCasesDigest = "053da6921f3065a7d3e576912324df73bb88fa2e8b9f0b1feaecf3c2738eb6c7"

// sharedCases は、同じ判定の gate を持つほかのリポジトリと共有するテスト例です。時刻は gate の起動からの秒数です。
type sharedCases struct {
	Revision int             `json:"revision"`
	Titles   []sharedTitle   `json:"titles"`
	Removals []sharedRemoval `json:"removals"`
	Gates    []sharedGate    `json:"gates"`
}

type sharedPull struct {
	Number int    `json:"number"`
	Head   string `json:"head"`
	Base   string `json:"base"`
}

type sharedTitle struct {
	Name  string     `json:"name"`
	Title string     `json:"title"`
	Pull  sharedPull `json:"pull"`
	Want  bool       `json:"want"`
}

type sharedRemoval struct {
	Name   string          `json:"name"`
	Base   []declaredCheck `json:"base"`
	Merged []string        `json:"merged"`
	Want   struct {
		Rejected []string `json:"rejected"`
		Warned   []string `json:"warned"`
	} `json:"want"`
}

type sharedRun struct {
	ID         int64  `json:"id"`
	Check      string `json:"check"`
	Title      string `json:"title"`
	Head       string `json:"head"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Created    int    `json:"created"`
}

type sharedGate struct {
	Name   string     `json:"name"`
	Pull   sharedPull `json:"pull"`
	Checks []struct {
		Name   string `json:"name"`
		Should bool   `json:"should"`
	} `json:"checks"`
	Elapsed     int `json:"elapsed"`
	BaseChanges []struct {
		At        int  `json:"at"`
		Automatic bool `json:"automatic"`
	} `json:"base_changes"` //nolint:tagliatelle // 共有する JSON の項目名
	Runs           []sharedRun `json:"runs"`
	PullBeforePass sharedPull  `json:"pull_before_pass"` //nolint:tagliatelle // 共有する JSON の項目名
	Want           string      `json:"want"`
}

func readSharedCases(t *testing.T) sharedCases {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "shared-cases.json"))
	require.NoError(t, err)
	canonical := jsontext.Value(raw)
	require.NoError(t, canonical.Canonicalize())
	digest := sha256.Sum256(append(canonical, '\n'))
	require.Equal(t, sharedCasesDigest, hex.EncodeToString(digest[:]))

	var cases sharedCases
	require.NoError(t, json.Unmarshal(canonical, &cases, json.RejectUnknownMembers(true)))
	return cases
}

func sharedWorkflows(names []string) []string {
	workflows := make([]string, 0, len(names))
	for _, name := range names {
		workflows = append(workflows, name+".yaml")
	}
	return workflows
}

func sharedDeclarations(t *testing.T, checks []declaredCheck) *declarations {
	t.Helper()
	reason := "x"
	decls := &declarations{checks: map[string]*prCheck{}}
	for _, declared := range checks {
		declared.Workflow, declared.Always = declared.Name+".yaml", &reason
		check, err := declared.read()
		require.NoError(t, err)
		decls.names = append(decls.names, declared.Workflow)
		decls.checks[declared.Workflow] = check
	}
	require.NoError(t, decls.validate())
	return decls
}

func (s sharedGate) state(elapsed time.Duration) pullRequestState {
	state := openState()
	state.HeadSHA = s.Pull.Head
	if elapsed >= firstPoll+pollInterval {
		state.HeadSHA = s.PullBeforePass.Head
	}
	for _, change := range s.BaseChanges {
		if at := time.Duration(change.At) * time.Second; at <= elapsed {
			state.Timeline.Changes = append(state.Timeline.Changes, baseChange{CreatedAt: testStart.Add(at)})
		}
	}
	return state
}

func (s sharedGate) runsFor(head string) []workflowRun {
	runs := []workflowRun{gateRun()}
	for _, shared := range s.Runs {
		if shared.Head != head {
			continue
		}
		run := testRun(shared.Check+".yaml", shared.Status, shared.Conclusion)
		run.ID, run.RunNumber, run.Title = shared.ID, shared.ID, shared.Title
		run.CreatedAt = testStart.Add(time.Duration(shared.Created) * time.Second)
		runs = append(runs, run)
	}
	return runs
}

// verdict は、gate を実際の間隔で問い合わせさせ、起動から Elapsed 秒までに出た判定を共有する語で返します。
// 問い合わせが Elapsed 秒ちょうどにも来るように、最初の待ちを始める時刻をずらします。
// それより後に出た判定は、その時点では決まっていないので pending です。
func (s sharedGate) verdict(t *testing.T) string {
	t.Helper()
	var fake *fakeClock
	c, fake := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/graphql" {
			writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{
				"pullRequest": s.state(fake.current.Sub(testStart)),
			}}})
			return
		}
		runs := s.runsFor(r.URL.Query().Get("head_sha"))
		writeJSON(w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
	})
	g := &gate{
		client: c, clock: fake.clock(), started: testStart, event: testEvent(),
		owner: "owner", repo: "repo", runID: testRunID,
	}
	g.event.PullRequest.Number = s.Pull.Number
	g.event.PullRequest.Head.SHA = s.Pull.Head
	g.event.PullRequest.Base.Ref = s.Pull.Base
	for _, check := range s.Checks {
		if check.Should {
			g.selected.required = append(g.selected.required, check.Name+".yaml")
		}
	}

	limit := time.Duration(s.Elapsed) * time.Second
	fake.current = testStart.Add((limit - firstPoll) % pollInterval)
	got, err := g.wait(t.Context())
	if err != nil {
		require.ErrorIs(t, err, errPullRequestMoved)
	}
	switch {
	case fake.current.Sub(testStart) > limit:
		return "pending"
	case err != nil:
		return "moved"
	case len(got.failed) > 0:
		return "failed"
	case len(got.missing) > 0:
		return "not_started"
	case len(got.unfinished) > 0:
		return "unfinished"
	default:
		return "pass"
	}
}

func Test_sharedCases_titles(t *testing.T) {
	t.Parallel()

	cases := readSharedCases(t).Titles
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.Want, workflowRun{Title: tc.Title}.startedFor(tc.Pull.Number, tc.Pull.Base))
		})
	}
}

func Test_sharedCases_removals(t *testing.T) {
	t.Parallel()

	cases := readSharedCases(t).Removals
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			workflows := map[string]bool{}
			merged := make([]declaredCheck, 0, len(tc.Merged))
			for _, name := range tc.Merged {
				workflows[name+".yaml"] = true
				merged = append(merged, declaredCheck{Name: name})
			}

			got, err := resolveChecks(
				sharedDeclarations(t, tc.Base), sharedDeclarations(t, merged), workflows, destination{branch: mainLine}, nil,
			)

			assert.ElementsMatch(t, sharedWorkflows(tc.Want.Warned), got.released)
			assert.Empty(t, got.promoted)
			if len(tc.Want.Rejected) == 0 {
				require.NoError(t, err)
				return
			}
			var want problemsError
			for _, name := range sharedWorkflows(tc.Want.Rejected) {
				want = append(want, &detailError{errNotRemovable, name})
			}
			assert.Equal(t, want, err)
		})
	}
}

func Test_sharedCases_gates(t *testing.T) {
	t.Parallel()

	cases := readSharedCases(t).Gates
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.Want, tc.verdict(t))
		})
	}
}
