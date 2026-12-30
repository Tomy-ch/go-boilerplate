package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_workflowRun_name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照の付いたパスから、拡張子の無いファイル名を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "go-lint", workflowRun{Path: ".github/workflows/go-lint.yaml@refs/heads/main"}.name())
		})
	})
}

func Test_workflowRun_isGate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CI Gate に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, gateRun(1, "queued").isGate())
		})

		t.Run("ほかの検査には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, checkRun(1, "ci-gate-docs", "queued").isGate())
		})
	})
}

func Test_workflowRun_finished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わった実行に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, checkRun(1, "a", conclusionSuccess).finished())
		})

		t.Run("待っている実行には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, checkRun(1, "a", "queued").finished())
		})
	})
}

func Test_workflowRun_belongsTo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("題の番号と base が同じなら当たる", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}

			assert.True(t, workflowRun{Title: "pr=7 base=main action=opened"}.belongsTo(pr))
		})

		t.Run("題の番号が違えば、つながりが在っても当たらない", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}

			assert.False(t, workflowRun{Title: "pr=8 base=main action=opened", PullRequests: []linkedPullRequest{{Number: 7}}}.belongsTo(pr))
		})

		t.Run("付け替える前の base の実行には当たらない", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}

			assert.False(t, workflowRun{Title: "pr=7 base=old action=opened"}.belongsTo(pr))
		})

		t.Run("題に番号が無ければ、つながりで見る", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}

			assert.True(t, workflowRun{Title: "題", PullRequests: []linkedPullRequest{{Number: 8}, {Number: 7}}}.belongsTo(pr))
		})

		t.Run("どちらにも無ければ当たらない", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}

			assert.False(t, workflowRun{Title: "題"}.belongsTo(pr))
		})

		t.Run("CI Gate は、題が検査の書式でも、つながりで見る", func(t *testing.T) {
			t.Parallel()

			pr := pullRequest{Number: 7, Base: "main"}
			run := gateRun(1, "queued")
			run.Title = "pr=8 base=main action=opened"

			assert.True(t, run.belongsTo(pr))
		})
	})
}

func Test_github_call(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gh を引数どおりに呼ぶ", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			out, err := gh.github().call(t.Context(), "pr", "view", "7")

			require.NoError(t, err)
			assert.Contains(t, string(out), head)
			assert.Equal(t, []string{"gh pr view 7"}, gh.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗に、呼んだ引数を添える", func(t *testing.T) {
			t.Parallel()

			_, err := newFakeGh().github().call(t.Context(), "auth")

			require.ErrorIs(t, err, errGh)
			require.ErrorContains(t, err, "gh auth")
		})
	})
}

func Test_github_pullRequests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いているものをすべて返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			got, err := gh.github().pullRequests(t.Context())

			require.NoError(t, err)
			assert.Equal(t, []pullRequest{gh.pr}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gh の失敗を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "", errGh)

			_, err := gh.github().pullRequests(t.Context())

			require.ErrorIs(t, err, errGh)
		})

		t.Run("JSON でない答えを拒む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "x", nil)

			_, err := gh.github().pullRequests(t.Context())

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
		})

		t.Run("上限まで在れば、残りを捨てずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "["+strings.Repeat("{},", pullRequestLimit-1)+"{}]", nil)

			_, err := gh.github().pullRequests(t.Context())

			require.ErrorIs(t, err, errTooMany)
		})

		t.Run("一覧が無い答えを、0 本とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "null", nil)

			_, err := gh.github().pullRequests(t.Context())

			require.ErrorIs(t, err, errPullList)
		})
	})
}

func Test_github_operable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いている pull request を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			got, err := gh.github().operable(t.Context(), prNumber)

			require.NoError(t, err)
			assert.Equal(t, gh.pr, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在りもしない番号では、gh の失敗を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr view", "", errGh)

			_, err := gh.github().operable(t.Context(), 9)

			require.ErrorIs(t, err, errGh)
		})

		t.Run("閉じていれば拒む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.pr.State = "CLOSED"

			_, err := gh.github().operable(t.Context(), prNumber)

			require.ErrorIs(t, err, errNotOpen)
		})

		t.Run("fork からのものは拒む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.pr.Fork = true

			_, err := gh.github().operable(t.Context(), prNumber)

			require.ErrorIs(t, err, errFork)
		})

		t.Run("JSON でない答えを拒む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr view", "x", nil)

			_, err := gh.github().operable(t.Context(), prNumber)

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
		})
	})
}

func Test_github_unchanged(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じなら、何も返さない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			require.NoError(t, gh.github().unchanged(t.Context(), gh.pr))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭が変わっていれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			before := gh.pr
			gh.pr.Head = "other"

			require.ErrorIs(t, gh.github().unchanged(t.Context(), before), errMoved)
		})

		t.Run("base が変わっていれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			before := gh.pr
			gh.pr.Base = "other"

			require.ErrorIs(t, gh.github().unchanged(t.Context(), before), errMoved)
		})

		t.Run("閉じていれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			before := gh.pr
			gh.pr.State = "MERGED"

			require.ErrorIs(t, gh.github().unchanged(t.Context(), before), errMoved)
		})

		t.Run("読めなければ、その失敗を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr view", "", errGh)

			require.ErrorIs(t, gh.github().unchanged(t.Context(), gh.pr), errGh)
		})
	})
}

func Test_github_runs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの pull request の実行を除く", func(t *testing.T) {
			t.Parallel()

			other := checkRun(2, "a", "queued")
			other.Title = "pr=8 base=main action=opened"
			gh := newFakeGh(checkRun(1, "a", "queued"), other)

			got, err := gh.github().runs(t.Context(), gh.pr)

			require.NoError(t, err)
			assert.Equal(t, []int64{1}, ids(got))
		})

		t.Run("一覧がそろわなければ、読み直す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			reads := 0
			gh.answer = func(string) ([]byte, bool, error) {
				reads++

				return page(2), reads == 1, nil
			}

			got, err := gh.github().runs(t.Context(), gh.pr)

			require.NoError(t, err)
			assert.Equal(t, []int64{1}, ids(got))
			assert.Equal(t, 1, gh.sleeps)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み直してもそろわなければ、番号を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", string(page(2)), nil)

			_, err := gh.github().runs(t.Context(), gh.pr)

			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "#7")
			assert.Len(t, gh.calls, readAttempts)
		})

		t.Run("gh の失敗は、読み直さずに返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := gh.github().runs(t.Context(), gh.pr)

			require.ErrorIs(t, err, errGh)
			assert.Len(t, gh.calls, 1)
		})

		t.Run("待つ間に取り消されたら、そこで終わる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", string(page(2)), nil)
			gh.sleepErr = errGh

			_, err := gh.github().runs(t.Context(), gh.pr)

			require.ErrorIs(t, err, errGh)
			assert.Len(t, gh.calls, 1)
		})
	})
}

func Test_github_readRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続けて返るページを、すべて読む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", string(page(2, checkRun(1, "a", "queued")))+string(page(2, checkRun(2, "b", "queued"))), nil)

			got, err := gh.github().readRuns(t.Context(), head)

			require.NoError(t, err)
			assert.Equal(t, []int64{1, 2}, ids(got))
		})

		t.Run("実行が 1 本も無いことを、失敗と分ける", func(t *testing.T) {
			t.Parallel()

			got, err := newFakeGh().github().readRuns(t.Context(), head)

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("答えが空なら、0 本とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", nil)

			_, err := gh.github().readRuns(t.Context(), head)

			require.ErrorIs(t, err, errRunList)
		})

		t.Run("総数が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "{}", nil)

			_, err := gh.github().readRuns(t.Context(), head)

			require.ErrorIs(t, err, errRunList)
		})

		t.Run("JSON でない答えを拒む", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "x", nil)

			_, err := gh.github().readRuns(t.Context(), head)

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
		})

		t.Run("gh の失敗を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := gh.github().readRuns(t.Context(), head)

			require.ErrorIs(t, err, errGh)
		})

		t.Run("実行の列が無ければ、0 本とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", `{"total_count":0}`, nil)

			_, err := gh.github().readRuns(t.Context(), head)

			require.ErrorIs(t, err, errRunList)
		})

		t.Run("ページで総数が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", string(page(3, checkRun(1, "a", "queued")))+string(page(2, checkRun(2, "b", "queued"))), nil)

			_, err := gh.github().readRuns(t.Context(), head)

			require.ErrorIs(t, err, errRunList)
		})
	})
}

func Test_inspectRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("そろっていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, inspectRuns([]workflowRun{checkRun(1, "a", "queued"), checkRun(2, "a", "queued")}, 2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("総数と合わなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectRuns([]workflowRun{checkRun(1, "a", "queued")}, 2), errRunList)
		})

		t.Run("ID が重なれば失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, inspectRuns([]workflowRun{checkRun(1, "a", "queued"), checkRun(1, "a", "queued")}, 2), errRunList)
		})

		t.Run("ID が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.ID = 0

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("pull_request でない実行が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.Event = "push"

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("パスが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.Path = ""

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("状態が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.Status = ""

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("回数が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.Attempt = 0

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("作成時刻が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.CreatedAt = time.Time{}

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("番号が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.Number = 0

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("つながる pull request の列が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := checkRun(1, "a", "queued")
			run.PullRequests = nil

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("つながる pull request の番号が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			run := gateRun(1, "queued")
			run.PullRequests = []linkedPullRequest{{}}

			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})
	})
}

func Test_latestRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査ごとに、番号の最も大きい 1 件を返し、元の列を変えない", func(t *testing.T) {
			t.Parallel()

			runs := []workflowRun{checkRun(1, "b", "queued"), checkRun(3, "a", "queued"), checkRun(2, "b", "queued")}

			assert.Equal(t, []int64{3, 2}, ids(latestRuns(runs)))
			assert.Equal(t, []int64{1, 3, 2}, ids(runs))
		})
	})
}

func Test_github_waiting(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待っている状態ごとの件数を合わせる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			totals := map[string]int{"queued": 1, "pending": 10, "waiting": 100, "requested": 1000}
			gh.answer = func(call string) ([]byte, bool, error) {
				_, status, _ := strings.Cut(strings.TrimSuffix(call, "&per_page=1"), "?status=")

				return page(totals[status]), true, nil
			}

			got, err := gh.github().waiting(t.Context())

			require.NoError(t, err)
			assert.Equal(t, 1111, got)
			assert.Len(t, gh.calls, len(totals))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つの状態でも読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("status=waiting", "", errGh)

			_, err := gh.github().waiting(t.Context())

			require.ErrorIs(t, err, errGh)
		})

		t.Run("総数が無ければ、0 件とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("status=pending", "{}", nil)

			_, err := gh.github().waiting(t.Context())

			require.ErrorIs(t, err, errNoTotal)
			require.ErrorContains(t, err, "pending")
		})
	})
}

func Test_github_interrupted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("今の回に取り消された job が在る実行だけを返す", func(t *testing.T) {
			t.Parallel()

			again := checkRun(3, "c", statusInProgress)
			again.Attempt = 2
			gh := newFakeGh(checkRun(1, "a", statusInProgress), checkRun(2, "b", statusInProgress), again)
			gh.jobs[1] = []workflowJob{{Conclusion: conclusionSuccess}, {}}
			gh.jobs[2] = []workflowJob{{}, {Conclusion: conclusionCancelled}}
			gh.jobs[3] = []workflowJob{{Conclusion: conclusionCancelled}}

			got, err := gh.github().interrupted(t.Context(), gh.runs)

			require.NoError(t, err)
			assert.Equal(t, []int64{2, 3}, ids(got))
		})

		t.Run("実行が無ければ、何も読まない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			got, err := gh.github().interrupted(t.Context(), nil)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Empty(t, gh.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つでも読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", statusInProgress), checkRun(2, "b", statusInProgress))
			gh.answer = answering("/runs/2/", "", errGh)

			_, err := gh.github().interrupted(t.Context(), gh.runs)

			require.ErrorIs(t, err, errGh)
		})

		t.Run("総数が無ければ、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", statusInProgress))
			gh.answer = answering("/jobs?", `{"jobs":[]}`, nil)

			_, err := gh.github().interrupted(t.Context(), gh.runs)

			require.ErrorIs(t, err, errJobList)
			require.ErrorContains(t, err, "a:")
		})

		t.Run("総数より少なければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", statusInProgress))
			gh.answer = answering("/jobs?", `{"total_count":2,"jobs":[{"conclusion":"success"}]}`, nil)

			_, err := gh.github().interrupted(t.Context(), gh.runs)

			require.ErrorIs(t, err, errJobList)
		})
	})
}

func Test_github_post(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("断られた実行だけを返し、残りも送る", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.refuse[1] = true

			got := gh.github().post(t.Context(), gh.runs, "cancel")

			assert.Equal(t, map[int64]bool{1: true}, got)
			assert.ElementsMatch(t, []string{"cancel 1", "cancel 2"}, gh.posted)
		})
	})
}
