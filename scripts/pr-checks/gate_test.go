package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRunID      = 900
	testHeadRepoID = 42
	automatic      = "AutomaticBaseChangeSucceededEvent"
	testNumber     = 7
)

// scenario は、gate を始めてからの経過時間ごとに GitHub が返す内容です。
type scenario struct {
	runs   func(elapsed time.Duration) []workflowRun
	state  func(elapsed time.Duration) pullRequestState
	shared bool
}

func testEvent() event {
	var e event
	e.PullRequest.Number = testNumber
	e.PullRequest.UpdatedAt = testStart
	e.PullRequest.Head.SHA = headSHA
	e.PullRequest.Head.Ref = "feature"
	e.PullRequest.Head.Repo.ID = testHeadRepoID
	e.PullRequest.Head.Repo.Owner.Login = "owner"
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

func testRun(file, status, conclusion string) workflowRun {
	run := workflowRun{
		ID: 11, RunNumber: 3, RunAttempt: 2, Name: file, Path: workflowDir + "/" + file,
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
		case "/repos/" + testRepository + "/pulls":
			number := testNumber
			if s.shared {
				number++
			}
			writeJSON(w, []map[string]any{{"number": number, "head": map[string]string{"sha": headSHA}}})
		default:
			writeJSON(w, map[string]any{"workflow_runs": s.runs(elapsed)})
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

		t.Run("すべて成功していても決めた時間までは緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{runs: always(passed("a.yaml")), state: steady(openState())}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, verdict{}, got)
			assert.Equal(t, earliestSuccess, fake.current.Sub(testStart))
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
			assert.Equal(t, verdict{}, got)
			assert.Equal(t, 10*time.Minute, fake.current.Sub(testStart))
		})

		t.Run("同じ head の別の PR があってもすべての run が成功していれば緑を返す", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{
				runs: always(passed("a.yaml")), state: steady(openState()), shared: true,
			}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, verdict{}, got)
			assert.Equal(t, earliestSuccess+pollInterval, fake.current.Sub(testStart))
		})

		t.Run("待つ検査が無くても緑を返す", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{runs: always(), state: steady(openState())})
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, verdict{}, got)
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

		t.Run("手動で付け替える前の成功は数えない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{
				runs: always(passed("a.yaml")),
				state: steady(openState(
					baseChange{Type: manualChange, CreatedAt: testStart, From: "parent", To: mainLine},
				)),
			}, "a.yaml")
			g.event = retargetEvent()
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []string{"a.yaml"}, got.missing)
		})

		t.Run("失敗があっても残りの検査が終わるまで待つ", func(t *testing.T) {
			t.Parallel()
			failed := testRun("a.yaml", statusCompleted, "failure")
			runs := func(elapsed time.Duration) []workflowRun {
				if elapsed < 10*time.Minute {
					return []workflowRun{gateRun(), failed, testRun("b.yaml", "in_progress", "")}
				}
				return []workflowRun{gateRun(), failed, passed("b.yaml")}
			}
			g, fake := newTestGate(t, scenario{runs: runs, state: steady(openState())}, "a.yaml", "b.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			assert.Len(t, got.failed, 1)
			assert.Equal(t, 10*time.Minute, fake.current.Sub(testStart))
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

		t.Run("判定の間に手動で付け替えられたら落ちる", func(t *testing.T) {
			t.Parallel()
			state := func(elapsed time.Duration) pullRequestState {
				if elapsed <= firstPoll {
					return openState()
				}
				return openState(baseChange{Type: manualChange, CreatedAt: testStart.Add(time.Second)})
			}
			g, _ := newTestGate(t, scenario{runs: always(passed("a.yaml")), state: state}, "a.yaml")
			_, err := g.wait(t.Context())
			require.ErrorIs(t, err, errPullRequestMoved)
		})

		t.Run("同じ head の別の PR があれば古い run の失敗でも落ちる", func(t *testing.T) {
			t.Parallel()
			older := testRun("a.yaml", statusCompleted, "failure")
			newer := passed("a.yaml")
			newer.RunNumber++
			g, _ := newTestGate(t, scenario{
				runs: always(older, newer), state: steady(openState()), shared: true,
			}, "a.yaml")
			got, err := g.wait(t.Context())
			require.NoError(t, err)
			require.Len(t, got.failed, 1)
			assert.Equal(t, older.RunNumber, got.failed[0].RunNumber)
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
			early, err := (&gate{}).decided(t.Context(), missing, nil, arrivalLimit-time.Second)
			require.NoError(t, err)
			assert.False(t, early)
			due, err := (&gate{}).decided(t.Context(), missing, nil, arrivalLimit)
			require.NoError(t, err)
			assert.True(t, due)
		})

		t.Run("自分の run が一覧に無ければ決めない", func(t *testing.T) {
			t.Parallel()
			done, err := (&gate{runID: testRunID}).decided(t.Context(), verdict{}, nil, earliestSuccess)
			require.NoError(t, err)
			assert.False(t, done)
		})

		t.Run("緑は PR の状態を確かめてから決める", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState())})
			done, err := g.decided(t.Context(), verdict{}, []workflowRun{gateRun()}, earliestSuccess)
			require.NoError(t, err)
			assert.True(t, done)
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

		t.Run("付け替えが一覧に出るまで待つ", func(t *testing.T) {
			t.Parallel()
			change := baseChange{Type: automatic, CreatedAt: testStart, From: "parent", To: mainLine}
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

		t.Run("5 分たっても出なければ種類を決めつけずに落ちる", func(t *testing.T) {
			t.Parallel()
			g, fake := newTestGate(t, scenario{state: steady(openState())})
			g.event = retargetEvent()
			_, err := g.settledState(t.Context())
			require.ErrorIs(t, err, errBaseChangeUnknown)
			assert.Equal(t, arrivalLimit, fake.current.Sub(testStart))
		})
	})
}

func Test_gate_recorded(t *testing.T) {
	t.Parallel()

	change := func(from, to string, at time.Time) pullRequestState {
		return openState(baseChange{Type: manualChange, CreatedAt: at, From: from, To: to})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("付け替えで起動していなければ待たない", func(t *testing.T) {
			t.Parallel()
			assert.True(t, (&gate{event: testEvent()}).recorded(openState()))
		})

		t.Run("起動のもとになった付け替えが出ていれば true", func(t *testing.T) {
			t.Parallel()
			g := &gate{event: retargetEvent()}
			assert.True(t, g.recorded(change("parent", mainLine, testStart.Add(-eventTolerance))))
		})

		t.Run("以前の同じ付け替えとは取り違えない", func(t *testing.T) {
			t.Parallel()
			g := &gate{event: retargetEvent()}
			assert.False(t, g.recorded(change("parent", mainLine, testStart.Add(-eventTolerance-time.Second))))
		})

		t.Run("別の付け替えとは取り違えない", func(t *testing.T) {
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
			settled, err := g.confirm(t.Context(), testStart)
			require.NoError(t, err)
			assert.True(t, settled)
		})

		t.Run("手動の付け替えと同じ秒に作られた gate は落とさない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState(
				baseChange{Type: manualChange, CreatedAt: testStart},
			))})
			settled, err := g.confirm(t.Context(), testStart)
			require.NoError(t, err)
			assert.True(t, settled)
		})

		t.Run("自動の付け替えでは落とさない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState(
				baseChange{Type: automatic, CreatedAt: testStart.Add(time.Second)},
			))})
			settled, err := g.confirm(t.Context(), testStart)
			require.NoError(t, err)
			assert.True(t, settled)
		})

		t.Run("同じ head の別の PR が見つかれば判定をやり直させる", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState()), shared: true})
			settled, err := g.confirm(t.Context(), testStart)
			require.NoError(t, err)
			assert.False(t, settled)
			assert.True(t, g.shared)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("head が変わっている", func(t *testing.T) {
			t.Parallel()
			state := openState()
			state.HeadSHA = otherSHA
			g, _ := newTestGate(t, scenario{state: steady(state)})
			_, err := g.confirm(t.Context(), testStart)
			require.ErrorIs(t, err, errPullRequestMoved)
		})

		t.Run("手動の付け替えの前に作られた gate を再実行しても緑を返さない", func(t *testing.T) {
			t.Parallel()
			g, _ := newTestGate(t, scenario{state: steady(openState(
				baseChange{Type: manualChange, CreatedAt: testStart.Add(time.Second)},
			))})
			_, err := g.confirm(t.Context(), testStart)
			require.ErrorIs(t, err, errPullRequestMoved)
		})
	})
}

func Test_pullRequestState_manuallyRetargeted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最後の手動の付け替えの時刻を返す", func(t *testing.T) {
			t.Parallel()
			got := openState(
				baseChange{Type: manualChange, CreatedAt: testStart.Add(time.Minute)},
				baseChange{Type: manualChange, CreatedAt: testStart},
				baseChange{Type: automatic, CreatedAt: testStart.Add(time.Hour)},
			).manuallyRetargeted()
			assert.Equal(t, testStart.Add(time.Minute), got)
		})

		t.Run("自動の付け替えだけならゼロ値を返す", func(t *testing.T) {
			t.Parallel()
			got := openState(baseChange{Type: automatic, CreatedAt: testStart}).manuallyRetargeted()
			assert.True(t, got.IsZero())
		})
	})
}

func Test_gate_judge(t *testing.T) {
	t.Parallel()

	g := &gate{event: testEvent(), selected: selection{required: []string{"a.yaml"}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功した検査は何も残さない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, verdict{}, g.judge([]workflowRun{passed("a.yaml")}, openState()))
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

		t.Run("同じ head の別の PR があればすべて残す", func(t *testing.T) {
			t.Parallel()
			newer := passed("a.yaml")
			newer.RunNumber++
			got := (&gate{event: testEvent(), shared: true}).currentRuns(
				[]workflowRun{passed("a.yaml"), newer}, openState(),
			)
			assert.Len(t, got, 2)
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

		t.Run("手動の付け替えと同じ秒までの run は数えない", func(t *testing.T) {
			t.Parallel()
			state := openState(baseChange{Type: manualChange, CreatedAt: testStart})
			g := &gate{event: testEvent()}
			assert.Empty(t, g.currentRuns([]workflowRun{createdAt(testStart.Add(-time.Second))}, state))
			assert.Empty(t, g.currentRuns([]workflowRun{createdAt(testStart)}, state))
			assert.Len(t, g.currentRuns([]workflowRun{createdAt(testStart.Add(time.Second))}, state), 1)
		})

		t.Run("自動の付け替えの前の run は数える", func(t *testing.T) {
			t.Parallel()
			state := openState(baseChange{Type: automatic, CreatedAt: testStart.Add(time.Hour)})
			assert.Len(t, (&gate{event: testEvent()}).currentRuns([]workflowRun{createdAt(testStart)}, state), 1)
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
	return reporter{summary: filepath.Join(dir, "summary"), output: filepath.Join(dir, "output")}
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
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_reporter_verdict(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("何も残っていなければ成功する", func(t *testing.T) {
			r := newTestReporter(t)
			require.NoError(t, r.verdict(verdict{}, selection{}))
			assert.Empty(t, readReport(t, r.summary))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("未着と未完を分けて名指しする", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			err := r.verdict(verdict{
				missing: []string{"a.yaml"}, unfinished: []workflowRun{testRun("b.yaml", "queued", "")},
			}, selection{})
			require.ErrorIs(t, err, errNotSucceeded)
			assert.Equal(t, "::error::a.yaml should run for this change but no run was created\n"+
				"::error::b.yaml has not finished: https://example.com/b.yaml\n", logged.String())
			summary := readReport(t, r.summary)
			assert.Contains(t, summary, "- `a.yaml`: 起動していません")
			assert.Contains(t, summary, "- [`b.yaml`](https://example.com/b.yaml): 終わっていません")
			assert.Empty(t, readReport(t, r.output))
		})

		t.Run("失敗した run は後続の step へ渡す", func(t *testing.T) {
			r := newTestReporter(t)
			logged := captureLog(t)
			err := r.verdict(verdict{failed: []workflowRun{testRun("a.yaml", statusCompleted, "failure")}}, selection{})
			require.ErrorIs(t, err, errNotSucceeded)
			assert.Equal(t, "::error::a.yaml concluded failure: https://example.com/a.yaml\n", logged.String())
			assert.Contains(t, readReport(t, r.output), "failed_runs=")
		})
	})
}

func Test_reporter_failedRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後続の step が読む項目を 1 行の JSON で書く", func(t *testing.T) {
			t.Parallel()
			r := newTestReporter(t)
			require.NoError(t, r.failedRuns([]workflowRun{testRun("a.yaml", statusCompleted, "failure")}))
			assert.Equal(t, `failed_runs=[{"id":11,"run_attempt":2,"name":"a.yaml","status":"completed",`+
				`"conclusion":"failure","html_url":"https://example.com/a.yaml","path":".github/workflows/a.yaml"}]`+"\n",
				readReport(t, r.output))
		})

		t.Run("失敗が無ければ書かない", func(t *testing.T) {
			t.Parallel()
			r := newTestReporter(t)
			require.NoError(t, r.failedRuns(nil))
			assert.Empty(t, readReport(t, r.output))
		})
	})
}

func Test_selection_advice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("付け替えた PR の直し方を書く", func(t *testing.T) {
			t.Parallel()
			got := selection{}.advice()
			assert.Contains(t, got, "閉じて開き直す")
			assert.NotContains(t, got, setupGuide)
		})

		t.Run("上限を超えた PR には手順の場所を足す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, selection{changedFiles: maxFilteredFiles + 1}.advice(), setupGuide)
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
			"GITHUB_STEP_SUMMARY": r.summary, "GITHUB_OUTPUT": r.output,
		}
		return func(key string) string { return env[key] }, fake.clock(), r
	}
	payload := `{"pull_request":{"number":7,"updated_at":"2026-01-01T00:00:00Z",
		"head":{"sha":"` + headSHA + `","ref":"feature","repo":{"id":42,"owner":{"login":"owner"}}},
		"base":{"ref":"` + mainLine + `"}}}`
	tree := fakeTree{
		secondParent: headSHA, files: []string{"main.go"}, base: goOnly, merged: goOnly, workflows: []string{"go.yaml"},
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
			removed.base, removed.merged, removed.workflows = goRemovable, docsOnly, nil
			require.NoError(t, runGate(t.Context(), getenv, removed.run, c))
			assert.Contains(t, readReport(t, r.summary), "- `go.yaml`")
		})

		t.Run("昇格の PR では印の無い検査の workflow が消えていても待たずに要約へ残す", func(t *testing.T) {
			t.Parallel()
			promotion := `{"pull_request":{"number":7,"updated_at":"2026-01-01T00:00:00Z",
				"head":{"sha":"` + headSHA + `","ref":"release/v1.0.0","repo":{"id":42,"owner":{"login":"owner"}}},
				"base":{"ref":"develop","repo":{"id":42}}}}`
			getenv, c, r := setup(t, scenario{runs: always(), state: steady(openState())}, promotion)
			removed := tree
			removed.merged, removed.workflows = docsOnly, nil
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
			assert.Contains(t, readReport(t, r.summary), "- `go.yaml`: 起動していません")
		})

		t.Run("昇格ではない PR が印の無い検査の workflow を消せば落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			removed := tree
			removed.merged, removed.workflows = docsOnly, nil
			require.ErrorIs(t, runGate(t.Context(), getenv, removed.run, c), errNotRemovable)
		})

		t.Run("宛先のブランチで決まる検査が起動していなければ落ちる", func(t *testing.T) {
			t.Parallel()
			getenv, c, _ := setup(t, scenario{runs: always(), state: steady(openState())}, payload)
			targeted := tree
			targeted.base = "[check.\"go.yaml\"]\nbranches = [\"" + mainLine + "\"]\n"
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
