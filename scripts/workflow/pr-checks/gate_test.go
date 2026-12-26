package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRunID      = 900
	testHeadRepoID = 42
	testNumber     = 7
)

// scenario は、gate を始めてからの経過時間ごとに GitHub が返す内容です。
type scenario struct {
	runs  func(elapsed time.Duration) []workflowRun
	state func(elapsed time.Duration) pullRequestState
	jobs  []workflowJob
}

func testEvent() event {
	var e event
	e.PullRequest.Number = testNumber
	e.PullRequest.UpdatedAt = testStart
	e.PullRequest.Head.SHA = headSHA
	e.PullRequest.Head.Ref = "feature"
	e.PullRequest.Head.Repo.ID = testHeadRepoID
	e.PullRequest.Base.Ref = mainLine
	return e
}

func retargetEvent() event {
	e := testEvent()
	payload := `{"changes":{"base":{"ref":{"from":"parent"}}}}`
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		panic(err)
	}
	return e
}

func testTitle(number int, base string) string {
	return strings.NewReplacer("{0}", strconv.Itoa(number), "{1}", base, "{2}", "opened").Replace(titleFormat)
}

func testRun(file, status, conclusion string) workflowRun {
	run := workflowRun{
		ID: int64(file[0]), RunNumber: 3, RunAttempt: 2, Title: testTitle(testNumber, mainLine), Path: workflowDir + "/" + file,
		Status: status, Conclusion: conclusion, HeadBranch: "feature", CreatedAt: testStart,
		HTMLURL: "https://example.com/" + file,
	}
	run.HeadRepository.ID = testHeadRepoID
	return run
}

func passed(file string) workflowRun { return testRun(file, statusCompleted, conclusionSuccess) }

func gateRun() workflowRun {
	run := testRun(gateFile, "in_progress", "")
	run.ID = testRunID
	return run
}

func openState(changes ...baseChange) pullRequestState {
	state := pullRequestState{HeadSHA: headSHA, CreatedAt: testStart.Add(-time.Hour)}
	state.Timeline.Changes = changes
	return state
}

func always(runs ...workflowRun) func(time.Duration) []workflowRun {
	return func(time.Duration) []workflowRun { return append([]workflowRun{gateRun()}, runs...) }
}

func steady(state pullRequestState) func(time.Duration) pullRequestState {
	return func(time.Duration) pullRequestState { return state }
}

func newTestGate(t *testing.T, s scenario, required ...string) (*gate, *fakeClock) {
	t.Helper()
	var fake *fakeClock
	c, fake := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		elapsed := fake.current.Sub(testStart)
		switch r.URL.Path {
		case "/graphql":
			writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{
				"pullRequest": s.state(elapsed),
			}}})
		case "/repos/" + testRepository + "/actions/runs":
			var runs []workflowRun
			if r.URL.Query().Get("head_sha") == headSHA {
				runs = s.runs(elapsed)
			}
			writeJSON(w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
		default:
			writeJSON(w, map[string]any{"jobs": s.jobs})
		}
	})
	return &gate{
		client: c, clock: fake.clock(), started: testStart, event: testEvent(),
		owner: "owner", repo: "repo", runID: testRunID, selected: selection{required: required},
	}, fake
}

func Test_event_destination(t *testing.T) {
	t.Parallel()

	const baseRepoID = testHeadRepoID
	from := func(headRepoID int64, head, base string) destination {
		var e event
		e.PullRequest.Head.Ref = head
		e.PullRequest.Head.Repo.ID = headRepoID
		e.PullRequest.Base.Ref = base
		e.PullRequest.Base.Repo.ID = baseRepoID
		return e.destination()
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("release から環境ブランチへの PR は昇格", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, destination{branch: "develop", promotion: true}, from(baseRepoID, mainLine, "develop"))
			assert.Equal(t, destination{branch: "staging", promotion: true}, from(baseRepoID, mainLine, "staging"))
			assert.Equal(t, destination{branch: "production", promotion: true}, from(baseRepoID, mainLine, "production"))
		})

		t.Run("hotfix から環境ブランチへの PR は昇格", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				destination{branch: "production", promotion: true}, from(baseRepoID, "hotfix/v1.0.1", "production"))
		})

		t.Run("fork の同じ名前のブランチからの PR は昇格ではない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, destination{branch: "develop"}, from(baseRepoID+1, mainLine, "develop"))
		})

		t.Run("release から release への PR は昇格ではない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, destination{branch: "release/v1.1.0"}, from(baseRepoID, mainLine, "release/v1.1.0"))
		})

		t.Run("環境ブランチどうしの PR は昇格ではない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, destination{branch: "develop"}, from(baseRepoID, "production", "develop"))
		})

		t.Run("作業ブランチから環境ブランチへの PR は昇格ではない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, destination{branch: "develop"}, from(baseRepoID, "feature/release/a", "develop"))
		})
	})
}

func Test_gate_wait(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて成功していても 2 分までは緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{runs: always(passed("a.yaml")), state: steady(openState())}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.True(t, got.passed())
			assert.Equal(t, earliestVerdict, fake.current.Sub(testStart))
		})

		t.Run("終わっていない検査を待つ", func(t *testing.T) {
			t.Parallel()
			runs := func(elapsed time.Duration) []workflowRun {
				if elapsed < 10*time.Minute {
					return []workflowRun{gateRun(), testRun("a.yaml", "in_progress", "")}
				}
				return []workflowRun{gateRun(), passed("a.yaml")}
			}
			g, fake := newTestGate(t, scenario{runs: runs, state: steady(openState())}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.True(t, got.passed())
			assert.Equal(t, 10*time.Minute, fake.current.Sub(testStart))
		})

		t.Run("同じ head の別の PR の失敗では落ちない", func(t *testing.T) {
			t.Parallel()
			other := testRun("a.yaml", statusCompleted, "failure")
			other.ID++
			other.RunNumber++
			other.Title = testTitle(testNumber+1, "develop")
			g, _ := newTestGate(t, scenario{
				runs: always(passed("a.yaml"), other), state: steady(openState()),
			}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.True(t, got.passed())
		})

		t.Run("待つ検査が無くても 2 分までは緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{runs: always(), state: steady(openState())})
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.True(t, got.passed())
			assert.Equal(t, earliestVerdict, fake.current.Sub(testStart))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走るべき検査が 5 分たっても起動しなければ名指しする", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t,
				scenario{runs: always(passed("a.yaml")), state: steady(openState())}, "a.yaml", "b.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []string{"b.yaml"}, got.missing)
			assert.Equal(t, arrivalLimit, fake.current.Sub(testStart))
		})

		t.Run("待つと決めていない検査の失敗でも落ちる", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{
				runs:  always(passed("a.yaml"), testRun("b.yaml", statusCompleted, "failure")),
				state: steady(openState()),
			}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			require.Len(t, got.failed, 1)
			assert.Equal(t, "b.yaml", got.failed[0].file())
		})

		t.Run("base が変わる前の成功は数えない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{
				runs: always(passed("a.yaml")),
				state: steady(openState(
					baseChange{CreatedAt: testStart, From: "parent", To: mainLine},
				)),
			}, "a.yaml")
			g.event = retargetEvent()
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []string{"a.yaml"}, got.missing)
		})

		t.Run("1 つ失敗したら残りを待たずに返す。ただし最初の 2 分は返さない", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{
				runs: always(
					testRun("a.yaml", statusCompleted, "failure"), testRun("b.yaml", "in_progress", ""),
				),
				state: steady(openState()),
			}, "a.yaml", "b.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Len(t, got.failed, 1)
			assert.Len(t, got.unfinished, 1)
			assert.Equal(t, earliestVerdict, fake.current.Sub(testStart))
		})

		t.Run("60 分たっても終わらなければ未完の検査を返す", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{
				runs: always(testRun("a.yaml", "queued", "")), state: steady(openState()),
			}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Empty(t, got.missing)
			assert.Len(t, got.unfinished, 1)
			assert.Equal(t, completionLimit, fake.current.Sub(testStart))
		})

		t.Run("自分の run が一覧に無いまま緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{
				runs:  func(time.Duration) []workflowRun { return []workflowRun{passed("a.yaml")} },
				state: steady(openState()),
			}, "a.yaml")
			_, err := g.wait(t.Context())
			require.ErrorIs(t, err, errNotFinished)
		})

		t.Run("判定の間に base が変わったら落ちる", func(t *testing.T) {
			t.Parallel()
			state := func(elapsed time.Duration) pullRequestState {
				if elapsed <= firstPoll {
					return openState()
				}
				return openState(baseChange{CreatedAt: testStart.Add(time.Second)})
			}
			g, _ := newTestGate(t, scenario{runs: always(passed("a.yaml")), state: state}, "a.yaml")
			_, err := g.wait(t.Context())
			require.ErrorIs(t, err, errPullRequestMoved)
		})

		t.Run("同じ head の別の PR の成功で自分の未着を埋めない", func(t *testing.T) {
			t.Parallel()
			other := passed("a.yaml")
			other.Title = testTitle(testNumber+1, "develop")
			g, _ := newTestGate(t, scenario{runs: always(other), state: steady(openState())}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []string{"a.yaml"}, got.missing)
		})

		t.Run("run の一覧を確かめられなければ判定しない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{runs: always(passed("a.yaml"), passed("a.yaml")), state: steady(openState())}, "a.yaml")
			_, err := g.wait(t.Context())
			require.ErrorIs(t, err, errRunList)
		})
	})
}

func Test_gate_decided(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未着の検査は 5 分ちょうどで打ち切る", func(t *testing.T) {
			t.Parallel()
			missing := verdict{missing: []string{"a.yaml"}}
			early, err := (&gate{}).decided(t.Context(), missing, nil, 299*time.Second)
			require.NoError(t, err)
			assert.False(t, early)
			due, err := (&gate{}).decided(t.Context(), missing, nil, 300*time.Second)
			require.NoError(t, err)
			assert.True(t, due)
		})

		t.Run("失敗は残りの検査があっても 2 分ちょうどで決める", func(t *testing.T) {
			t.Parallel()
			failed := verdict{
				failed:  []workflowRun{testRun("a.yaml", statusCompleted, "failure")},
				missing: []string{"b.yaml"},
			}
			early, err := (&gate{}).decided(t.Context(), failed, nil, 119*time.Second)
			require.NoError(t, err)
			assert.False(t, early)
			due, err := (&gate{}).decided(t.Context(), failed, nil, 120*time.Second)
			require.NoError(t, err)
			assert.True(t, due)
		})

		t.Run("自分の run が一覧に無ければ決めない", func(t *testing.T) {
			t.Parallel()
			done, err := (&gate{runID: testRunID}).decided(t.Context(), verdict{}, nil, earliestVerdict)
			require.NoError(t, err)
			assert.False(t, done)
		})

		t.Run("緑は PR の状態を確かめてから決める", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState())})
			done, err := g.decided(t.Context(), verdict{}, []workflowRun{gateRun()}, earliestVerdict)
			require.NoError(t, err)
			assert.True(t, done)
		})

		t.Run("終わらない検査は 60 分ちょうどで打ち切る", func(t *testing.T) {
			t.Parallel()
			unfinished := verdict{unfinished: []workflowRun{testRun("a.yaml", "queued", "")}}
			early, err := (&gate{}).decided(t.Context(), unfinished, nil, completionLimit-time.Second)
			require.NoError(t, err)
			assert.False(t, early)
			due, err := (&gate{}).decided(t.Context(), unfinished, nil, completionLimit)
			require.NoError(t, err)
			assert.True(t, due)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何も残っていないのに 60 分で決まらなければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := (&gate{}).decided(t.Context(), verdict{}, nil, completionLimit)
			require.ErrorIs(t, err, errNotFinished)
		})
	})
}

func Test_gate_settledState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base の変更が履歴に出るまで待つ", func(t *testing.T) {
			t.Parallel()
			change := baseChange{CreatedAt: testStart, From: "parent", To: mainLine}
			state := func(elapsed time.Duration) pullRequestState {
				if elapsed < 2*pollInterval {
					return openState()
				}
				return openState(change)
			}
			g, fake := newTestGate(t, scenario{state: state})
			g.event = retargetEvent()
			got, err := g.settledState(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []baseChange{change}, got.Timeline.Changes)
			assert.Equal(t, 2*pollInterval, fake.current.Sub(testStart))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("5 分たっても出なければ落ちる", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{state: steady(openState())})
			g.event = retargetEvent()
			_, err := g.settledState(t.Context())
			require.ErrorIs(t, err, errBaseChangeUnknown)
			assert.Equal(t, arrivalLimit, fake.current.Sub(testStart))
		})

		t.Run("PR の状態を読めなければ落ちる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
			_, err := (&gate{client: c, event: testEvent()}).settledState(t.Context())
			require.ErrorIs(t, err, errAPI)
		})
	})
}

func Test_gate_recorded(t *testing.T) {
	t.Parallel()

	change := func(from, to string, at time.Time) pullRequestState {
		return openState(baseChange{CreatedAt: at, From: from, To: to})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base の変更で起動していなければ待たない", func(t *testing.T) {
			t.Parallel()
			assert.True(t, (&gate{event: testEvent()}).recorded(openState()))
		})

		t.Run("起動のもとになった変更が出ていれば true", func(t *testing.T) {
			t.Parallel()
			g := &gate{event: retargetEvent()}
			assert.True(t, g.recorded(change("parent", mainLine, testStart.Add(-eventTolerance))))
		})

		t.Run("以前の同じ変更とは取り違えない", func(t *testing.T) {
			t.Parallel()
			g := &gate{event: retargetEvent()}
			assert.False(t, g.recorded(change("parent", mainLine, testStart.Add(-eventTolerance-time.Second))))
		})

		t.Run("別の変更とは取り違えない", func(t *testing.T) {
			t.Parallel()
			g := &gate{event: retargetEvent()}
			assert.False(t, g.recorded(change("other", mainLine, testStart)))
			assert.False(t, g.recorded(change("parent", "other", testStart)))
		})
	})
}

func Test_gate_confirm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わっていなければ確定する", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState())})
			require.NoError(t, g.confirm(t.Context(), testStart))
		})

		t.Run("base の変更と同じ秒に作られた gate は落とさない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState(
				baseChange{CreatedAt: testStart},
			))})
			require.NoError(t, g.confirm(t.Context(), testStart))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("head が変わっている", func(t *testing.T) {
			t.Parallel()
			state := openState()
			state.HeadSHA = otherSHA
			g, _ := newTestGate(t, scenario{state: steady(state)})
			require.ErrorIs(t, g.confirm(t.Context(), testStart), errPullRequestMoved)
		})

		t.Run("base の変更の前に作られた gate を再実行しても緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState(
				baseChange{CreatedAt: testStart.Add(time.Second)},
			))})
			require.ErrorIs(t, g.confirm(t.Context(), testStart), errPullRequestMoved)
		})

		t.Run("PR の状態を読めなければ緑を返さない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
			require.ErrorIs(t, (&gate{client: c, event: testEvent()}).confirm(t.Context(), testStart), errAPI)
		})
	})
}

func Test_pullRequestState_retargeted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後の変更の時刻を返す", func(t *testing.T) {
			t.Parallel()
			got := openState(
				baseChange{CreatedAt: testStart},
				baseChange{CreatedAt: testStart.Add(time.Minute)},
				baseChange{CreatedAt: testStart.Add(time.Second)},
			).retargeted()
			assert.Equal(t, testStart.Add(time.Minute), got)
		})

		t.Run("変更が無ければゼロ値を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, openState().retargeted().IsZero())
		})
	})
}

func Test_gate_judge(t *testing.T) {
	t.Parallel()

	g := &gate{event: testEvent(), selected: selection{required: []string{"a.yaml"}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功した検査は成功に数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, verdict{succeeded: []workflowRun{passed("a.yaml")}},
				g.judge([]workflowRun{passed("a.yaml")}, openState()))
		})

		t.Run("待ち行列にある検査は起動済みに数える", func(t *testing.T) {
			t.Parallel()
			got := g.judge([]workflowRun{testRun("a.yaml", "queued", "")}, openState())
			assert.Empty(t, got.missing)
			assert.Len(t, got.unfinished, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("run が無い検査は未着になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a.yaml"}, g.judge(nil, openState()).missing)
		})

		t.Run("failure は成功に数えない", func(t *testing.T) {
			t.Parallel()
			got := g.judge([]workflowRun{testRun("a.yaml", statusCompleted, "failure")}, openState())
			assert.Len(t, got.failed, 1)
		})

		t.Run("取り消された検査は成功に数えない", func(t *testing.T) {
			t.Parallel()
			stopped := testRun("a.yaml", statusCompleted, "cancelled") //nolint:misspell // GitHub API の値
			got := g.judge([]workflowRun{stopped}, openState())
			assert.Len(t, got.failed, 1)
		})

		t.Run("skipped は成功に数えない", func(t *testing.T) {
			t.Parallel()
			got := g.judge([]workflowRun{testRun("a.yaml", statusCompleted, "skipped")}, openState())
			assert.Len(t, got.failed, 1)
		})

		t.Run("startup_failure は成功に数えない", func(t *testing.T) {
			t.Parallel()
			got := g.judge([]workflowRun{testRun("a.yaml", statusCompleted, "startup_failure")}, openState())
			assert.Len(t, got.failed, 1)
		})

		t.Run("timed_out は成功に数えない", func(t *testing.T) {
			t.Parallel()
			got := g.judge([]workflowRun{testRun("a.yaml", statusCompleted, "timed_out")}, openState())
			assert.Len(t, got.failed, 1)
		})
	})
}

func Test_gate_currentRuns(t *testing.T) {
	t.Parallel()

	createdAt := func(at time.Time) workflowRun {
		run := passed("a.yaml")
		run.CreatedAt = at
		return run
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査ごとに最新の run だけを残す", func(t *testing.T) {
			t.Parallel()
			newer := passed("a.yaml")
			newer.RunNumber++
			got := (&gate{event: testEvent()}).currentRuns([]workflowRun{passed("a.yaml"), newer}, openState())
			require.Len(t, got, 1)
			assert.Equal(t, newer.RunNumber, got[0].RunNumber)
		})

		t.Run("別の PR の新しい run があっても自分の run を残す", func(t *testing.T) {
			t.Parallel()
			other := passed("a.yaml")
			other.RunNumber++
			other.Title = testTitle(testNumber+1, mainLine)
			assert.Equal(t, []workflowRun{passed("a.yaml")},
				(&gate{event: testEvent()}).currentRuns([]workflowRun{other, passed("a.yaml")}, openState()))
		})

		t.Run("元に戻した base でも、変わる前の run は数えない", func(t *testing.T) {
			t.Parallel()
			state := openState(
				baseChange{CreatedAt: testStart.Add(time.Minute), From: mainLine, To: "develop"},
				baseChange{CreatedAt: testStart.Add(2 * time.Minute), From: "develop", To: mainLine},
			)
			assert.Empty(t, (&gate{event: testEvent()}).currentRuns([]workflowRun{createdAt(testStart)}, state))
		})

		t.Run("gate 自身は数えない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, (&gate{event: testEvent()}).currentRuns([]workflowRun{gateRun()}, openState()))
		})

		t.Run("別のリポジトリと別のブランチの run は数えない", func(t *testing.T) {
			t.Parallel()
			otherRepo, otherBranch := passed("a.yaml"), passed("b.yaml")
			otherRepo.HeadRepository.ID++
			otherBranch.HeadBranch = "other"
			assert.Empty(t, (&gate{event: testEvent()}).currentRuns(
				[]workflowRun{otherRepo, otherBranch}, openState(),
			))
		})

		t.Run("PR を作る前の run は数えない", func(t *testing.T) {
			t.Parallel()
			state := openState()
			g := &gate{event: testEvent()}
			assert.Empty(t, g.currentRuns([]workflowRun{createdAt(state.CreatedAt.Add(-time.Second))}, state))
			assert.Len(t, g.currentRuns([]workflowRun{createdAt(state.CreatedAt)}, state), 1)
		})

		t.Run("base の変更と同じ秒までの run は数えない", func(t *testing.T) {
			t.Parallel()
			state := openState(baseChange{CreatedAt: testStart})
			g := &gate{event: testEvent()}
			assert.Empty(t, g.currentRuns([]workflowRun{createdAt(testStart.Add(-time.Second))}, state))
			assert.Empty(t, g.currentRuns([]workflowRun{createdAt(testStart)}, state))
			assert.Len(t, g.currentRuns([]workflowRun{createdAt(testStart.Add(time.Second))}, state), 1)
		})

		t.Run("題から PR を読めない run は数えない", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			run.Title = "Go Test"
			assert.Empty(t, (&gate{event: testEvent()}).currentRuns([]workflowRun{run}, openState()))
		})
	})
}

func Test_workflowRun_startedFor(t *testing.T) {
	t.Parallel()

	started := func(title string) bool {
		return workflowRun{Title: title}.startedFor(testNumber, mainLine)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号と base が合えば true", func(t *testing.T) {
			t.Parallel()
			assert.True(t, started(testTitle(testNumber, mainLine)))
		})

		t.Run("番号が違えば false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(testTitle(testNumber*10, mainLine)))
		})

		t.Run("base が違えば false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(testTitle(testNumber, "develop")))
		})

		t.Run("action が _ を含む語でも true", func(t *testing.T) {
			t.Parallel()
			assert.True(t, started(strings.Replace(testTitle(testNumber, mainLine), "opened", "ready_for_review", 1)))
		})

		t.Run("番号の頭に 0 があれば false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(strings.Replace(testTitle(testNumber, mainLine), "pr=7", "pr=07", 1)))
		})

		t.Run("base の前の部分だけが同じなら false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(testTitle(testNumber, mainLine+"-next")))
		})

		t.Run("base の大文字と小文字が違えば false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(testTitle(testNumber, strings.ToUpper(mainLine))))
		})

		t.Run("action の値が無ければ false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(strings.TrimSuffix(testTitle(testNumber, mainLine), "opened")))
		})

		t.Run("action の項が無ければ false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(strings.TrimSuffix(testTitle(testNumber, mainLine), " action=opened")))
		})

		t.Run("決めた形でない題は false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, started(""))
			assert.False(t, started("Go Test"))
			assert.False(t, started("題 "+testTitle(testNumber, mainLine)))
			assert.False(t, started(testTitle(testNumber, mainLine)+" 題"))
		})
	})
}

func Test_workflowRun_file(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリと ref を除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a.yaml", workflowRun{Path: ".github/workflows/a.yaml"}.file())
			assert.Equal(t, "a.yaml", workflowRun{Path: ".github/workflows/a.yaml@refs/heads/main"}.file())
		})
	})
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buffer := &bytes.Buffer{}
	previous, flags := log.Writer(), log.Flags()
	log.SetOutput(buffer)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
	})
	return buffer
}

func newTestReporter(t *testing.T) reporter {
	t.Helper()
	dir := t.TempDir()
	return reporter{summary: filepath.Join(dir, "summary")}
}

func readReport(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // path from t.TempDir
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return string(data)
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_reporter_released(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("待たなかった検査を名指しする", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			require.NoError(t, r.released(selection{released: []string{"a.yaml"}, promoted: []string{"b.yaml"}}))
			assert.Equal(t,
				"::warning::a.yaml was not waited for: its workflow is gone and the base marks it removable\n"+
					"::warning::b.yaml was not waited for: its workflow is gone and this pull request is a promotion\n",
				logged.String())
			summary := readReport(t, r.summary)
			assert.Contains(t, summary, "- `a.yaml`: base の宣言に `removable` があります\n")
			assert.Contains(t, summary, "- `b.yaml`: 昇格の PR です。base の宣言に `removable` はありません\n")
		})

		t.Run("無ければ何も書かない", func(t *testing.T) {
			r := newTestReporter(t)
			require.NoError(t, r.released(selection{required: []string{"a.yaml"}}))
			assert.Empty(t, readReport(t, r.summary))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("要約を書けなければ落ちる", func(t *testing.T) {
			captureLog(t)
			r := reporter{summary: filepath.Join(t.TempDir(), "missing", "summary")}
			require.ErrorIs(t, r.released(selection{released: []string{"a.yaml"}}), os.ErrNotExist)
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_reporter_failure(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("原因を要約に書き同じエラーを返す", func(t *testing.T) {
			r := newTestReporter(t)
			require.ErrorIs(t, r.failure(errNotRemovable, selection{}), errNotRemovable)
			assert.Contains(t, readReport(t, r.summary), errNotRemovable.Error())
		})

		t.Run("複数行の原因を 1 つの注釈にまとめる", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			require.ErrorIs(t, r.failure(problemsError{errNotRemovable, errSyntax}, selection{}), errSyntax)
			assert.Equal(t, "::error::CI Gate could not decide: "+errNotRemovable.Error()+"%0A"+errSyntax.Error()+"\n",
				logged.String())
		})

		t.Run("要約を書けなければ落ちる", func(t *testing.T) {
			captureLog(t)
			r := reporter{summary: filepath.Join(t.TempDir(), "missing", "summary")}
			require.ErrorIs(t, r.failure(errNotRemovable, selection{}), os.ErrNotExist)
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_reporter_verdict(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("成功した検査の一覧を要約に書いて成功する", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			require.NoError(t, r.verdict(
				verdict{succeeded: []workflowRun{passed("a.yaml")}}, selection{required: []string{"a.yaml"}}, "",
			))
			assert.Equal(t, "✅ 検査 1 本の成功を確認しました\n", logged.String())
			assert.Equal(t, "## CI Gate の判定\n\n| 検査 | 状態 |\n| --- | --- |\n"+
				"| [`a.yaml`](https://example.com/a.yaml) | ✅ 成功 |\n", readReport(t, r.summary))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("未着と未完を分けて名指しする", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			err := r.verdict(verdict{
				missing: []string{"a.yaml"}, unfinished: []workflowRun{testRun("b.yaml", "queued", "")},
			}, selection{}, "")
			require.ErrorIs(t, err, errNotSucceeded)
			assert.Equal(t, "::error::a.yaml should run for this change but no run was created\n"+
				"::error::b.yaml has not finished: https://example.com/b.yaml\n", logged.String())
			summary := readReport(t, r.summary)
			assert.Contains(t, summary, "| `a.yaml` | ❌ 起動していません |")
			assert.Contains(t, summary, "| [`b.yaml`](https://example.com/b.yaml) | ⏳ 終わっていません |")
			assert.Contains(t, summary, "PR を閉じて開き直してください")
		})

		t.Run("表には宣言の name を、注釈には workflow のファイル名を書く", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			require.ErrorIs(t, r.verdict(verdict{
				missing: []string{"a.yaml"}, failed: []workflowRun{testRun("b.yaml", statusCompleted, "failure")},
				unfinished: []workflowRun{testRun("c.yaml", "queued", "")}, succeeded: []workflowRun{passed("d.yaml")},
			}, selection{names: map[string]string{"a.yaml": "検査A", "b.yaml": "検査B", "c.yaml": "検査C", "d.yaml": "検査D"}}, ""),
				errNotSucceeded)
			summary := readReport(t, r.summary)
			assert.Contains(t, summary, "| `検査A` | ❌ 起動していません |")
			assert.Contains(t, summary, "| [`検査B`](https://example.com/b.yaml) | ❌ failure |")
			assert.Contains(t, summary, "| [`検査C`](https://example.com/c.yaml) | ⏳ 終わっていません |")
			assert.Contains(t, summary, "| [`検査D`](https://example.com/d.yaml) | ✅ 成功 |")
			assert.Contains(t, logged.String(), "::error::a.yaml should run")
			assert.Contains(t, logged.String(), "::error::b.yaml concluded failure")
		})

		t.Run("失敗があれば、待たなかった検査は注釈にせず要約だけに書く", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			err := r.verdict(verdict{
				failed:     []workflowRun{testRun("a.yaml", statusCompleted, "failure")},
				unfinished: []workflowRun{testRun("b.yaml", "queued", "")},
			}, selection{}, "失敗の詳細")
			require.ErrorIs(t, err, errNotSucceeded)
			assert.Equal(t, "::error::a.yaml concluded failure: https://example.com/a.yaml\n", logged.String())
			summary := readReport(t, r.summary)
			assert.Contains(t, summary, "| [`a.yaml`](https://example.com/a.yaml) | ❌ failure |")
			assert.Contains(t, summary, "| [`b.yaml`](https://example.com/b.yaml) | ⏳ 終わっていません |")
			assert.Contains(t, summary, "失敗の詳細")
		})

		t.Run("失敗があっても、起動していない検査は注釈にする", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			require.ErrorIs(t, r.verdict(verdict{
				failed: []workflowRun{testRun("a.yaml", statusCompleted, "failure")}, missing: []string{"b.yaml"},
			}, selection{}, ""), errNotSucceeded)
			assert.Contains(t, logged.String(), "::error::a.yaml concluded failure")
			assert.Contains(t, logged.String(), "::error::b.yaml should run")
		})

		t.Run("成功していても要約を書けなければ落ちる", func(t *testing.T) {
			captureLog(t)
			r := reporter{summary: filepath.Join(t.TempDir(), "missing", "summary")}
			require.ErrorIs(t, r.verdict(verdict{}, selection{}, ""), os.ErrNotExist)
		})

		t.Run("失敗した検査のファイル名の改行で注釈を増やさせない", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			run := testRun("a.yaml", statusCompleted, "failure")
			run.Path = workflowDir + "/a\n::error::b.yaml"
			require.ErrorIs(t, r.verdict(verdict{failed: []workflowRun{run}}, selection{}, ""), errNotSucceeded)
			assert.Equal(t, "::error::a ::error::b.yaml concluded failure: https://example.com/a.yaml\n", logged.String())
		})

		t.Run("終わらない検査のファイル名の改行で注釈を増やさせない", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			run := testRun("a.yaml", "queued", "")
			run.Path = workflowDir + "/a\n::error::b.yaml"
			require.ErrorIs(t, r.verdict(verdict{unfinished: []workflowRun{run}}, selection{}, ""), errNotSucceeded)
			assert.Equal(t, "::error::a ::error::b.yaml has not finished: https://example.com/a.yaml\n", logged.String())
		})
	})
}

func Test_workflowRun_row(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の名前から run へリンクする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "| [`a.yaml`](https://example.com/a.yaml) | 状態 |", passed("a.yaml").row("a.yaml", "状態"))
		})

		t.Run("名前で表を崩させない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "| [`a'/b`](https://example.com/a.yaml) | 状態 |", passed("a.yaml").row("a`|b", "状態"))
		})
	})
}

func Test_selection_name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の name を返し、宣言に無ければファイル名のまま返す", func(t *testing.T) {
			t.Parallel()
			s := selection{names: map[string]string{"a.yaml": "検査A"}}
			assert.Equal(t, "検査A", s.name("a.yaml"))
			assert.Equal(t, "b.yaml", s.name("b.yaml"))
		})
	})
}

func Test_verdict_passed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功した検査だけなら合格", func(t *testing.T) {
			t.Parallel()
			assert.True(t, verdict{succeeded: []workflowRun{passed("a.yaml")}}.passed())
		})

		t.Run("未着・未完・失敗のどれかがあれば合格にしない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, verdict{missing: []string{"a.yaml"}}.passed())
			assert.False(t, verdict{unfinished: []workflowRun{testRun("a.yaml", "queued", "")}}.passed())
			assert.False(t, verdict{failed: []workflowRun{testRun("a.yaml", statusCompleted, "failure")}}.passed())
		})
	})
}

func Test_verdict_waiting(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未着と未完を名前の順に並べる", func(t *testing.T) {
			t.Parallel()
			got := verdict{
				missing: []string{"c.yaml", "a.yaml"}, unfinished: []workflowRun{testRun("b.yaml", "queued", "")},
				succeeded: []workflowRun{passed("d.yaml")},
			}.waiting()
			assert.Equal(t, "a.yaml, b.yaml, c.yaml", got)
		})

		t.Run("残っていなければ空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, verdict{succeeded: []workflowRun{passed("a.yaml")}}.waiting())
		})

		t.Run("ファイル名の改行でログの行を増やさせない", func(t *testing.T) {
			t.Parallel()
			run := testRun("a.yaml", "queued", "")
			run.Path = workflowDir + "/a\n::error::b.yaml"
			assert.Equal(t, "a ::error::b.yaml", verdict{unfinished: []workflowRun{run}}.waiting())
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_progress_report(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("待っている検査が変わったときと 5 分たったときだけ書く", func(t *testing.T) {
			logged := captureLog(t)
			var p progress
			p.report("a.yaml, b.yaml", time.Minute)
			p.report("a.yaml, b.yaml", 2*time.Minute)
			p.report("a.yaml", 3*time.Minute)
			p.report("a.yaml", 3*time.Minute+progressInterval-time.Second)
			p.report("a.yaml", 3*time.Minute+progressInterval)
			assert.Equal(t, "1m0s 経過。待っている検査: a.yaml, b.yaml\n"+
				"3m0s 経過。待っている検査: a.yaml\n"+
				"8m0s 経過。待っている検査: a.yaml\n", logged.String())
		})

		t.Run("待つものが無ければ書かない", func(t *testing.T) {
			logged := captureLog(t)
			(&progress{}).report("", time.Hour)
			assert.Empty(t, logged.String())
		})
	})
}

func Test_gate_failureDetails(t *testing.T) {
	t.Parallel()

	failed := []workflowRun{testRun("a.yaml", statusCompleted, "failure")}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した run のジョブを書く", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{jobs: []workflowJob{{Name: "test", Conclusion: "failure"}}})
			assert.Equal(t, "\n### [`a.yaml`](https://example.com/a.yaml)\n\n<pre>test (failure)</pre>\n",
				g.failureDetails(t.Context(), failed))
		})

		t.Run("失敗が無ければ何も書かない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{})
			assert.Empty(t, g.failureDetails(t.Context(), nil))
		})

		t.Run("ファイル名で見出しを崩させない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{})
			run := failed[0]
			run.Path = workflowDir + "/a`\nb.yaml"
			assert.Contains(t, g.failureDetails(t.Context(), []workflowRun{run}), "### [`a' b.yaml`](https://example.com/a.yaml)\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブを読めなくても run へのリンクは残す", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
			got := (&gate{client: c}).failureDetails(t.Context(), failed)
			assert.Contains(t, got, "https://example.com/a.yaml")
			assert.Contains(t, got, "ジョブの情報を取得できませんでした")
		})

		t.Run("1 つのジョブを読めなくても残りの run を書く", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/runs/97/") {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				writeJSON(w, map[string]any{"jobs": []workflowJob{{Name: "test", Conclusion: "failure"}}})
			})
			other := testRun("b.yaml", statusCompleted, "failure")
			unreadable := failed[0]
			unreadable.ID = 97
			got := (&gate{client: c}).failureDetails(t.Context(), []workflowRun{unreadable, other})
			assert.Contains(t, got, "ジョブの情報を取得できませんでした")
			assert.Contains(t, got, "<pre>test (failure)</pre>")
		})
	})
}

func Test_describeJobs(t *testing.T) {
	t.Parallel()

	repeat := func(count int) []workflowJob {
		jobs := make([]workflowJob, count)
		for i := range jobs {
			jobs[i] = workflowJob{Name: "job", Conclusion: "failure"}
		}
		return jobs
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したジョブと step だけを書く", func(t *testing.T) {
			t.Parallel()
			got := describeJobs([]workflowJob{
				{Name: "lint", Conclusion: conclusionSuccess},
				{Name: "test", Conclusion: "failure", Steps: []workflowStep{
					{Name: "setup", Conclusion: conclusionSuccess}, {Name: "run", Conclusion: "failure"},
				}},
			})
			assert.Equal(t, "<pre>test (failure)\n  - run (failure)</pre>\n", got)
		})

		t.Run("再生成した成果物の差分で落ちたことを書く", func(t *testing.T) {
			t.Parallel()
			got := describeJobs([]workflowJob{{
				Name: "generate", Conclusion: "failure", Steps: []workflowStep{{Name: artifactDiffStep, Conclusion: "failure"}},
			}})
			assert.Contains(t, got, "再生成した成果物に差分があります")
		})

		t.Run("失敗したジョブが無ければそう書く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "失敗したジョブは記録されていません。\n",
				describeJobs([]workflowJob{{Name: "test", Conclusion: "skipped"}}))
		})

		t.Run("上限を超えたジョブはリンク先に任せる", func(t *testing.T) {
			t.Parallel()
			assert.NotContains(t, describeJobs(repeat(maxListedJobs)), "ほかのジョブ")
			got := describeJobs(repeat(maxListedJobs + 1))
			assert.Equal(t, maxListedJobs, strings.Count(got, "job (failure)"))
			assert.Contains(t, got, "ほかのジョブはリンク先を見てください")
		})

		t.Run("上限を超えた step は書かない", func(t *testing.T) {
			t.Parallel()
			steps := make([]workflowStep, maxListedSteps+1)
			for i := range steps {
				steps[i] = workflowStep{Name: "step", Conclusion: "failure"}
			}
			got := describeJobs([]workflowJob{{Name: "test", Conclusion: "failure", Steps: steps}})
			assert.Equal(t, maxListedSteps, strings.Count(got, "step (failure)"))
		})

		t.Run("ジョブと step の名前で要約の HTML を閉じさせない", func(t *testing.T) {
			t.Parallel()
			got := describeJobs([]workflowJob{{
				Name: "</pre>job", Conclusion: "failure", Steps: []workflowStep{{Name: "</pre>step", Conclusion: "failure"}},
			}})
			assert.Equal(t, "<pre>&lt;/pre&gt;job (failure)\n  - &lt;/pre&gt;step (failure)</pre>\n", got)
		})
	})
}

func Test_unsuccessful(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗と時間切れは true", func(t *testing.T) {
			t.Parallel()
			assert.True(t, unsuccessful("failure"))
			assert.True(t, unsuccessful("timed_out"))
		})

		t.Run("成功と、結論の無いものと、飛ばしたものは false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, unsuccessful(conclusionSuccess))
			assert.False(t, unsuccessful(""))
			assert.False(t, unsuccessful("skipped"))
			assert.False(t, unsuccessful("neutral"))
		})
	})
}

func Test_plainText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTML と改行を無害にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "&lt;/pre&gt; ::error::x", plainText("</pre>\n::error::x"))
		})

		t.Run("長い名前は文字の途中で切らない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, strings.Repeat("検", maxNameLength), plainText(strings.Repeat("検", maxNameLength+1)))
		})

		t.Run("上限ちょうどの名前は切らない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, strings.Repeat("a", maxNameLength), plainText(strings.Repeat("a", maxNameLength)))
		})
	})
}

func Test_label(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("普通のファイル名は変えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "go-test.yaml", label("go-test.yaml"))
		})

		t.Run("コードと表の区切りと改行を置き換える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a'/b ::error::x", label("a`|b\n::error::x"))
		})
	})
}

func Test_visible(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表示の順序を変える文字と行の区切りを空白にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a b c d 検査", visible("a\u202eb\u2028c\nd 検査"))
		})
	})
}

func Test_selection_advice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base が変わった PR の直し方を書く", func(t *testing.T) {
			t.Parallel()
			got := selection{}.advice()
			assert.Contains(t, got, "自動の変更でも、それより前の実行は数えません。push するか、PR を閉じて開き直してください")
			assert.NotContains(t, got, setupGuide)
		})

		t.Run("上限を超えた PR には手順の場所を足す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, selection{changedFiles: maxFilteredFiles + 1}.advice(), setupGuide)
		})

		t.Run("題に番号と base の無い古い実行の直し方を書く", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, selection{}.advice(), "古い実行は数えません。push するか、PR を閉じて開き直してください")
		})
	})
}

func Test_appendTo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の内容を残して追記する", func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "summary")
			require.NoError(t, appendTo(file, "a\n"))
			require.NoError(t, appendTo(file, "b\n"))
			assert.Equal(t, "a\nb\n", readReport(t, file))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けない場所なら落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, appendTo(filepath.Join(t.TempDir(), "none", "summary"), "a"), os.ErrNotExist)
		})
	})
}

func Test_runGate(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T, s scenario, payload string) (func(string) string, clock, reporter) {
		t.Helper()
		g, fake := newTestGate(t, s)
		r := newTestReporter(t)
		eventFile := filepath.Join(t.TempDir(), "event.json")
		require.NoError(t, os.WriteFile(eventFile, []byte(payload), filePerm))
		env := map[string]string{
			"GITHUB_EVENT_PATH": eventFile, "GITHUB_RUN_ID": "900", "GITHUB_REPOSITORY": testRepository,
			"GITHUB_API_URL": g.client.apiURL, "GITHUB_GRAPHQL_URL": g.client.graphqlURL, "GH_TOKEN": testToken,
			"GITHUB_STEP_SUMMARY": r.summary,
		}
		return func(key string) string { return env[key] }, fake.clock(), r
	}
	payload := `{"pull_request":{"number":7,"updated_at":"2026-01-01T00:00:00Z",
		"head":{"sha":"` + headSHA + `","ref":"feature","repo":{"id":42}},
		"base":{"ref":"` + mainLine + `"}}}`
	tree := fakeTree{
		secondParent: headSHA, files: []string{"main.go"}, base: declare(goOnly), merged: declare(goOnly), workflows: []string{"go.yaml"},
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言から決めた検査がすべて成功していれば成功する", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{runs: always(passed("go.yaml")), state: steady(openState())}, payload)
			require.NoError(t, runGate(t.Context(), getenv, tree.run, c))
		})

		t.Run("印のある検査の workflow が消えていれば待たずに要約へ残す", func(t *testing.T) {
			t.Parallel()
			getenv, c, r := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			removed := tree
			removed.base, removed.merged, removed.workflows = declare(goRemovable), declare(docsOnly), nil
			require.NoError(t, runGate(t.Context(), getenv, removed.run, c))
			assert.Contains(t, readReport(t, r.summary), "- `go.yaml`")
		})

		t.Run("昇格の PR では印の無い検査の workflow が消えていても待たずに要約へ残す", func(t *testing.T) {
			t.Parallel()
			promotion := `{"pull_request":{"number":7,"updated_at":"2026-01-01T00:00:00Z",
				"head":{"sha":"` + headSHA + `","ref":"release/v1.0.0","repo":{"id":42}},
				"base":{"ref":"develop","repo":{"id":42}}}}`
			getenv, c, r := setup(t, scenario{runs: always(), state: steady(openState())}, promotion)
			removed := tree
			removed.merged, removed.workflows = declare(docsOnly), nil
			require.NoError(t, runGate(t.Context(), getenv, removed.run, c))
			assert.Contains(t, readReport(t, r.summary), "- `go.yaml`: 昇格の PR です")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言から決めた検査が起動していなければ落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, r := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			require.ErrorIs(t, runGate(t.Context(), getenv, tree.run, c), errNotSucceeded)
			assert.Contains(t, readReport(t, r.summary), "| `Go` | ❌ 起動していません |")
		})

		t.Run("検査が失敗すれば落ちたジョブを要約に書く", func(t *testing.T) {
			t.Parallel()
			getenv, c, r := setup(t, scenario{
				runs: always(testRun("go.yaml", statusCompleted, "failure")), state: steady(openState()),
				jobs: []workflowJob{{Name: "test", Conclusion: "failure"}},
			}, payload)
			require.ErrorIs(t, runGate(t.Context(), getenv, tree.run, c), errNotSucceeded)
			assert.Contains(t, readReport(t, r.summary), "<pre>test (failure)</pre>")
		})

		t.Run("昇格ではない PR が印の無い検査の workflow を消せば落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			removed := tree
			removed.merged, removed.workflows = declare(docsOnly), nil
			require.ErrorIs(t, runGate(t.Context(), getenv, removed.run, c), errNotRemovable)
		})

		t.Run("宛先のブランチで決まる検査が起動していなければ落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			targeted := tree
			targeted.base = declare(`{"name": "Go", "workflow": "go.yaml", "branches": ["` + mainLine + `"]}`)
			targeted.merged = targeted.base
			require.ErrorIs(t, runGate(t.Context(), getenv, targeted.run, c), errNotSucceeded)
		})

		t.Run("待つ間に PR が変われば原因を要約に書く", func(t *testing.T) {
			t.Parallel()
			moved := openState()
			moved.HeadSHA = otherSHA
			getenv, c, r := setup(t, scenario{runs: always(passed("go.yaml")), state: steady(moved)}, payload)
			require.ErrorIs(t, runGate(t.Context(), getenv, tree.run, c), errPullRequestMoved)
			assert.Contains(t, readReport(t, r.summary), errPullRequestMoved.Error())
		})

		t.Run("走るべき検査を決められなければ落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, r := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			broken := tree
			broken.secondParent = otherSHA
			require.ErrorIs(t, runGate(t.Context(), getenv, broken.run, c), errMergeCommit)
			assert.Contains(t, readReport(t, r.summary), errMergeCommit.Error())
		})

		t.Run("イベントの内容を読めない", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{}, "{")
			var syntax *json.SyntaxError
			require.ErrorAs(t, runGate(t.Context(), getenv, tree.run, c), &syntax)
		})
	})
}
