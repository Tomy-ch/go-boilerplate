package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTip  = "3333333333333333333333333333333333333333"
	testTree = "4444444444444444444444444444444444444444"
)

type fakeOrigin struct {
	tree   fakeTree
	tips   []string
	failOn string
	calls  *[]string
}

// pullServer は、読み取りのたびに次の要素を返し、最後の要素を繰り返します。
type pullServer struct {
	pulls     []map[string]any
	histories []any
	runs      [][]workflowRun
	refuse    string
	reads     map[string]int
}

func (f fakeOrigin) run(ctx context.Context, args ...string) (string, error) {
	command := strings.Join(args, " ")
	seen := 0
	for _, call := range *f.calls {
		if strings.HasPrefix(call, "ls-remote") {
			seen++
		}
	}
	*f.calls = append(*f.calls, command)
	if f.failOn != "" && strings.HasPrefix(command, f.failOn) {
		return "", errFakeGit
	}
	switch args[0] {
	case "remote":
		return "https://github.com/" + testRepository + ".git\n", nil
	case "ls-remote":
		tip := f.tips[min(seen, len(f.tips)-1)]
		if tip == "" {
			return "", nil
		}
		return tip + "\t" + args[2] + "\n", nil
	case "fetch":
		return "", nil
	case "merge-tree":
		return testTree + "\n", nil
	default:
		renamed := make([]string, 0, len(args))
		for _, arg := range args {
			renamed = append(renamed, strings.NewReplacer(testTip, "HEAD^1", testTree, "HEAD").Replace(arg))
		}
		return f.tree.run(ctx, renamed...)
	}
}

func (s *pullServer) serve(w http.ResponseWriter, r *http.Request) {
	repo := "/repos/" + testRepository
	kind := r.Method + " " + r.URL.Path
	switch kind {
	case "POST /graphql":
		kind = "graphql"
		var sent struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			panic(err)
		}
		if sent.Query != pullHistoryQuery || sent.Variables["number"] != float64(testNumber) ||
			fmt.Sprintf("%v/%v", sent.Variables["owner"], sent.Variables["name"]) != testRepository {
			kind = "unknown"
		}
	case "GET " + repo + "/pulls/7":
		kind = "pulls"
	case "GET " + repo + "/actions/runs":
		kind = "runs"
		if r.URL.Query().Get("head_sha") != headSHA || r.URL.Query().Get("event") != "pull_request" {
			kind = "unknown"
		}
	}
	at := s.reads[kind]
	s.reads[kind]++
	switch {
	case kind == s.refuse:
		w.WriteHeader(http.StatusUnauthorized)
	case kind == "graphql":
		history := s.histories[min(at, len(s.histories)-1)]
		writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": history}}})
	case kind == "pulls":
		writeJSON(w, s.pulls[min(at, len(s.pulls)-1)])
	case kind == "runs":
		runs := s.runs[min(at, len(s.runs)-1)]
		writeJSON(w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func openHistory(events ...historyEvent) pullHistory {
	h := pullHistory{State: "OPEN", HeadSHA: headSHA, BaseRef: mainLine, CreatedAt: testStart.Add(-time.Hour)}
	h.Timeline.Events = append([]historyEvent{}, events...)
	return h
}

func startedAt(run workflowRun, at time.Time) workflowRun {
	run.CreatedAt = at
	return run
}

func testPull(changes map[string]any) map[string]any {
	pull := map[string]any{
		"number": testNumber, "state": stateOpen, "updated_at": testStart,
		"head": map[string]any{"sha": headSHA, "ref": "feature", "repo": map[string]any{"id": testHeadRepoID}},
		"base": map[string]any{"ref": mainLine, "repo": map[string]any{"id": testHeadRepoID}},
	}
	maps.Copy(pull, changes)
	return pull
}

func greenOrigin() fakeOrigin {
	return fakeOrigin{
		tree: fakeTree{
			files: []string{"main.go"}, base: declare(goOnly, docsOnly), merged: declare(goOnly, docsOnly),
			workflows: []string{"go.yaml", "docs.yaml"},
		},
		tips: []string{testTip}, calls: &[]string{},
	}
}

func greenServer(runs ...workflowRun) *pullServer {
	return &pullServer{
		pulls: []map[string]any{testPull(nil)}, histories: []any{openHistory()}, runs: [][]workflowRun{runs}, reads: map[string]int{},
	}
}

func newInspection(t *testing.T, origin fakeOrigin, server *pullServer) inspection {
	t.Helper()
	c, _ := newTestClient(t, server.serve)
	return inspection{client: c, git: origin.run, number: testNumber}
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_runVerdict(t *testing.T) {
	execute := func(t *testing.T, number string, git fakeOrigin, server *pullServer) (string, error) {
		t.Helper()
		captureLog(t)
		c, fake := newTestClient(t, server.serve)
		var out strings.Builder
		err := runVerdict(t.Context(), number, &out, git.run, fixedToken, fake.clock(), c.apiURL)
		return out.String(), err
	}
	refuses := func(t *testing.T, number string) {
		t.Helper()
		git, server := greenOrigin(), greenServer(passed("go.yaml"))
		out, err := execute(t, number, git, server)
		require.ErrorIs(t, err, errPullNumber)
		assert.Empty(t, out)
		assert.Empty(t, *git.calls)
		assert.Empty(t, server.reads)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("検査がすべて成功していれば head の SHA だけを書く", func(t *testing.T) {
			out, err := execute(t, "7", greenOrigin(), greenServer(passed("go.yaml")))
			require.NoError(t, err)
			assert.Equal(t, headSHA+"\n", out)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("検査が失敗していれば何も書かない", func(t *testing.T) {
			out, err := execute(t, "7", greenOrigin(), greenServer(testRun("go.yaml", statusCompleted, "failure")))
			require.ErrorIs(t, err, errNotSucceeded)
			assert.Empty(t, out)
		})

		t.Run("番号が空なら何も読まない", func(t *testing.T) { refuses(t, "") })

		t.Run("番号が 0 なら何も読まない", func(t *testing.T) { refuses(t, "0") })

		t.Run("番号が負なら何も読まない", func(t *testing.T) { refuses(t, "-7") })

		t.Run("番号に数字以外が混ざれば何も読まない", func(t *testing.T) { refuses(t, "7x") })

		t.Run("origin を読めない失敗を伝播する", func(t *testing.T) {
			git := greenOrigin()
			git.failOn = "remote"
			_, err := execute(t, "7", git, greenServer())
			require.ErrorIs(t, err, errFakeGit)
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_inspection_verdict(t *testing.T) {
	judge := func(t *testing.T, git fakeOrigin, server *pullServer) (string, string, error) {
		t.Helper()
		logged := captureLog(t)
		head, err := newInspection(t, git, server).verdict(t.Context())
		return head, logged.String(), err
	}
	rejects := func(t *testing.T, want error, git fakeOrigin, server *pullServer) string {
		t.Helper()
		head, logged, err := judge(t, git, server)
		require.ErrorIs(t, err, want)
		assert.Empty(t, head)
		return logged
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("成功した検査と、見ていないものを出して head を返す", func(t *testing.T) {
			head, logged, err := judge(t, greenOrigin(), greenServer(passed("go.yaml")))
			require.NoError(t, err)
			assert.Equal(t, headSHA, head)
			assert.Contains(t, logged, "✅ Go: 成功")
			assert.Contains(t, logged, unseen)
		})

		t.Run("ci-gate の値が欠けていても、ほかの検査で決める", func(t *testing.T) {
			gate := testRun(gateFile, statusCompleted, "success")
			gate.Title = ""
			head, _, err := judge(t, greenOrigin(), greenServer(passed("go.yaml"), gate))
			require.NoError(t, err)
			assert.Equal(t, headSHA, head)
		})

		t.Run("ci-gate が失敗していても数えない", func(t *testing.T) {
			head, logged, err := judge(t, greenOrigin(), greenServer(passed("go.yaml"), testRun(gateFile, statusCompleted, "failure")))
			require.NoError(t, err)
			assert.Equal(t, headSHA, head)
			assert.NotContains(t, logged, gateFile)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗した検査を名指しする", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer(testRun("go.yaml", statusCompleted, "failure")))
			assert.Contains(t, logged, "❌ Go: failure")
		})

		t.Run("取り消された検査を通さない", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer(testRun("go.yaml", statusCompleted, conclusionStopped)))
			assert.Contains(t, logged, "❌ Go: "+conclusionStopped)
		})

		t.Run("待たずに、終わっていない検査を返す", func(t *testing.T) {
			server := greenServer(testRun("go.yaml", "in_progress", ""))
			logged := rejects(t, errNotSucceeded, greenOrigin(), server)
			assert.Contains(t, logged, "⏳ Go: 終わっていません")
			assert.Equal(t, 1, server.reads["runs"])
		})

		t.Run("起動すべきなのに起動していない検査を名指しする", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer())
			assert.Contains(t, logged, "❌ Go: 起動していません")
		})

		t.Run("base の先端にだけ足された検査も求める", func(t *testing.T) {
			git := greenOrigin()
			git.tree.base = declare(goOnly, sqlOnly)
			git.tree.merged = declare(goOnly)
			git.tree.files = []string{"main.go", "a.sql"}
			git.tree.workflows = []string{"go.yaml", "sql.yaml"}
			logged := rejects(t, errNotSucceeded, git, greenServer(passed("go.yaml")))
			assert.Contains(t, logged, "❌ SQL: 起動していません")
		})

		t.Run("緑を読んだ後に始まった再実行を見落とさない", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.runs = append(server.runs, []workflowRun{testRun("go.yaml", "queued", "")})
			logged := rejects(t, errNotSucceeded, greenOrigin(), server)
			assert.Contains(t, logged, "⏳ Go: 終わっていません")
		})

		t.Run("読む間に head が動いた", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			moved := openHistory()
			moved.HeadSHA = otherSHA
			server.pulls = append(server.pulls, testPull(map[string]any{
				"head": map[string]any{"sha": otherSHA, "ref": "feature", "repo": map[string]any{"id": testHeadRepoID}},
			}))
			server.histories = append(server.histories, moved)
			rejects(t, errPullRequestMoved, greenOrigin(), server)
		})

		t.Run("読む間に base の先端が進んだ", func(t *testing.T) {
			git := greenOrigin()
			git.tips = []string{testTip, otherSHA}
			rejects(t, errPullRequestMoved, git, greenServer(passed("go.yaml")))
		})

		t.Run("結果を読み直す間に base の先端が進んだ", func(t *testing.T) {
			git := greenOrigin()
			git.tips = []string{testTip, testTip, otherSHA}
			rejects(t, errPullRequestMoved, git, greenServer(passed("go.yaml")))
		})

		t.Run("head を別のコミットから強制 push で戻したら、前の成功を数えない", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.histories = []any{openHistory(historyEvent{Type: eventForcePushed, CreatedAt: testStart.Add(time.Minute)})}
			logged := rejects(t, errNotSucceeded, greenOrigin(), server)
			assert.Contains(t, logged, "❌ Go: 起動していません")
		})

		t.Run("読む間に開き直された", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.histories = append(server.histories, openHistory(historyEvent{Type: eventReopened, CreatedAt: testStart}))
			rejects(t, errPullRequestMoved, greenOrigin(), server)
		})

		t.Run("読む間に閉じられた", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.pulls = append(server.pulls, testPull(map[string]any{"state": "closed"}))
			rejects(t, errNotOpen, greenOrigin(), server)
		})

		t.Run("PR を読めない失敗を伝播する", func(t *testing.T) {
			server := greenServer()
			server.refuse = "pulls"
			rejects(t, errAPI, greenOrigin(), server)
		})

		t.Run("検査を選べない失敗を伝播する", func(t *testing.T) {
			git := greenOrigin()
			git.failOn = "fetch"
			rejects(t, errFakeGit, git, greenServer())
		})

		t.Run("run を読めない失敗を伝播する", func(t *testing.T) {
			server := greenServer()
			server.refuse = "runs"
			rejects(t, errAPI, greenOrigin(), server)
		})
	})
}

func Test_inspection_judge(t *testing.T) {
	t.Parallel()

	judge := func(t *testing.T, history pullHistory, runs ...workflowRun) (verdict, error) {
		t.Helper()
		s := snapshot{event: testEvent(), tip: testTip, history: history}
		return newInspection(t, greenOrigin(), greenServer(runs...)).judge(t.Context(), s, selection{required: []string{"go.yaml"}})
	}
	incomplete := func(t *testing.T, spoil func(*workflowRun)) {
		t.Helper()
		newer := testRun("go.yaml", statusCompleted, "failure")
		newer.ID, newer.RunNumber = 99, 4
		spoil(&newer)
		_, err := judge(t, openHistory(), passed("go.yaml"), newer)
		require.ErrorIs(t, err, errRunList)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開き直した後の検査を数える", func(t *testing.T) {
			t.Parallel()
			got, err := judge(
				t,
				openHistory(historyEvent{Type: eventReopened, CreatedAt: testStart}),
				startedAt(passed("go.yaml"), testStart.Add(time.Second)),
			)
			require.NoError(t, err)
			assert.True(t, got.passed())
		})

		t.Run("開き直す前の成功を、起動していないと数える", func(t *testing.T) {
			t.Parallel()
			got, err := judge(t, openHistory(historyEvent{Type: eventReopened, CreatedAt: testStart.Add(time.Second)}), passed("go.yaml"))
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.missing)
		})

		t.Run("base を変える前の成功を、起動していないと数える", func(t *testing.T) {
			t.Parallel()
			got, err := judge(t, openHistory(historyEvent{Type: eventBaseChanged, CreatedAt: testStart, From: "a", To: mainLine}), passed("go.yaml"))
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.missing)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい失敗の番号が欠けていれば、古い成功で通さない", func(t *testing.T) {
			t.Parallel()
			incomplete(t, func(run *workflowRun) { run.RunNumber = 0 })
		})

		t.Run("新しい失敗の題が欠けている", func(t *testing.T) {
			t.Parallel()
			incomplete(t, func(run *workflowRun) { run.Title = "" })
		})

		t.Run("新しい失敗のブランチが欠けている", func(t *testing.T) {
			t.Parallel()
			incomplete(t, func(run *workflowRun) { run.HeadBranch = "" })
		})

		t.Run("新しい失敗のリポジトリが欠けている", func(t *testing.T) {
			t.Parallel()
			incomplete(t, func(run *workflowRun) { run.HeadRepository.ID = 0 })
		})
	})
}

func Test_inspection_snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR と base の先端と履歴をそろえる", func(t *testing.T) {
			t.Parallel()
			server := greenServer()
			want := openHistory(historyEvent{Type: eventBaseChanged, CreatedAt: testStart, From: "parent", To: mainLine})
			server.histories = []any{want}
			got, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.NoError(t, err)
			assert.Equal(t, headSHA, got.event.PullRequest.Head.SHA)
			assert.Equal(t, testTip, got.tip)
			assert.Equal(t, want, got.history)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base のブランチが origin に無い", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.tips = []string{""}
			_, err := newInspection(t, git, greenServer()).snapshot(t.Context())
			require.ErrorIs(t, err, errBaseGone)
			require.ErrorContains(t, err, mainLine)
		})

		t.Run("base の先端を読めない", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.failOn = "ls-remote"
			_, err := newInspection(t, git, greenServer()).snapshot(t.Context())
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("履歴を読めない", func(t *testing.T) {
			t.Parallel()
			server := greenServer()
			server.refuse = "graphql"
			_, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.ErrorIs(t, err, errAPI)
		})

		t.Run("2 つの API が違う head を返す", func(t *testing.T) {
			t.Parallel()
			server := greenServer()
			history := openHistory()
			history.HeadSHA = otherSHA
			server.histories = []any{history}
			_, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.ErrorIs(t, err, errPullRequestMoved)
		})
	})
}

func Test_inspection_history(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, timeline any) (pullHistory, error) {
		t.Helper()
		server := greenServer()
		server.histories = []any{map[string]any{
			"state": "OPEN", "headRefOid": headSHA, "baseRefName": mainLine, "createdAt": testStart, "timelineItems": timeline,
		}}
		return newInspection(t, greenOrigin(), server).history(t.Context())
	}
	node := func(fields map[string]any) any { return map[string]any{"nodes": []any{fields}} }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の履歴を、変更なしとして読む", func(t *testing.T) {
			t.Parallel()
			got, err := read(t, map[string]any{"nodes": []any{}})
			require.NoError(t, err)
			assert.Empty(t, got.Timeline.Events)
		})

		t.Run("4 種類の操作を問い合わせる", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, pullHistoryQuery,
				"BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT, REOPENED_EVENT, HEAD_REF_FORCE_PUSHED_EVENT")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("履歴が無い応答を、変更なしと読まない", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, nil)
			require.ErrorIs(t, err, errHistory)
		})

		t.Run("履歴の一覧が無い応答を、変更なしと読まない", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, map[string]any{"nodes": nil})
			require.ErrorIs(t, err, errHistory)
		})

		t.Run("操作の時刻が無い", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, node(map[string]any{"__typename": eventReopened}))
			require.ErrorIs(t, err, errHistory)
		})

		t.Run("base の変更に変更先が無い", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, node(map[string]any{"__typename": eventBaseChanged, "createdAt": testStart}))
			require.ErrorIs(t, err, errHistory)
		})

		t.Run("種類の無い操作", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, node(map[string]any{"createdAt": testStart}))
			require.ErrorIs(t, err, errHistory)
		})

		t.Run("型の違う応答", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, "timeline")
			var typeErr *json.UnmarshalTypeError
			require.ErrorAs(t, err, &typeErr)
		})
	})
}

func Test_inspection_pullRequest(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, pull map[string]any) (event, error) {
		t.Helper()
		server := greenServer()
		server.pulls = []map[string]any{pull}
		return newInspection(t, greenOrigin(), server).pullRequest(t.Context())
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gate が受け取る event と同じ形で返す", func(t *testing.T) {
			t.Parallel()
			got, err := read(t, testPull(nil))
			require.NoError(t, err)
			want := testEvent()
			want.PullRequest.Base.Repo.ID = testHeadRepoID
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた PR", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"state": "closed"}))
			require.ErrorIs(t, err, errNotOpen)
		})

		t.Run("違う番号の PR が返る", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"number": testNumber + 1}))
			require.ErrorIs(t, err, errPullRequest)
		})

		t.Run("head のリポジトリが消えている", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"head": map[string]any{"sha": headSHA, "ref": "feature", "repo": nil}}))
			require.ErrorIs(t, err, errPullRequest)
		})

		t.Run("head が SHA でない", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{
				"head": map[string]any{"sha": "--upload-pack=x", "ref": "feature", "repo": map[string]any{"id": testHeadRepoID}},
			}))
			require.ErrorIs(t, err, errPullRequest)
		})

		t.Run("base のリポジトリの ID が無い", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"base": map[string]any{"ref": mainLine}}))
			require.ErrorIs(t, err, errPullRequest)
		})

		t.Run("型の違う応答", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"number": "7"}))
			var typeErr *json.UnmarshalTypeError
			require.ErrorAs(t, err, &typeErr)
		})

		t.Run("状態の型が違う応答", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, testPull(map[string]any{"state": 1}))
			var typeErr *json.UnmarshalTypeError
			require.ErrorAs(t, err, &typeErr)
		})
	})
}

func Test_inspection_selectChecks(t *testing.T) {
	t.Parallel()

	target := func(tip, head string) snapshot {
		s := snapshot{event: testEvent(), tip: tip}
		s.event.PullRequest.Head.SHA = head
		return s
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base の先端と head と、2 つを merge した木を読む", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			got, err := newInspection(t, git, greenServer()).selectChecks(t.Context(), target(testTip, headSHA))
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Contains(t, *git.calls, "fetch --quiet --no-tags --no-write-fetch-head --no-prune --no-recurse-submodules "+
				"--no-auto-maintenance --no-write-commit-graph --refmap= origin "+testTip+" "+headSHA)
			assert.Contains(t, *git.calls, "merge-tree --write-tree "+testTip+" "+headSHA)
			assert.Contains(t, strings.Join(*git.calls, "\n"), testTip+"..."+headSHA)
		})

		t.Run("実際の git で、作業ツリーと ref を変えずに選ぶ", func(t *testing.T) {
			t.Parallel()
			source, head := mergedRepo(t)
			dir := t.TempDir()
			git := func(ctx context.Context, args ...string) (string, error) {
				return runGit(ctx, append([]string{"-C", dir}, args...)...)
			}
			read := func(args ...string) string {
				out, err := git(t.Context(), args...)
				require.NoError(t, err)
				return strings.TrimSpace(out)
			}
			tip, err := runGit(t.Context(), "-C", source, "rev-parse", "HEAD^1")
			require.NoError(t, err)
			tip = strings.TrimSpace(tip)
			read("init", "--quiet")
			read("remote", "add", "origin", source)
			fetchHead := filepath.Join(dir, ".git", "FETCH_HEAD")
			require.NoError(t, os.WriteFile(fetchHead, []byte("前の取得\n"), filePerm))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("未コミット"), filePerm))
			_, err = git(t.Context(), "cat-file", "-e", head)
			require.ErrorIs(t, err, errGit)

			got, err := inspection{git: git, number: testNumber}.selectChecks(t.Context(), target(tip, head))
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Equal(t, 2, got.changedFiles)
			assert.Empty(t, read("for-each-ref"))
			assert.Equal(t, "?? draft.txt", read("status", "--porcelain"))
			kept, err := os.ReadFile(fetchHead) //nolint:gosec // path from t.TempDir
			require.NoError(t, err)
			assert.Equal(t, "前の取得\n", string(kept))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		choose := func(t *testing.T, git fakeOrigin) error {
			t.Helper()
			_, err := newInspection(t, git, greenServer()).selectChecks(t.Context(), target(testTip, headSHA))
			return err
		}

		t.Run("commit を取り込めない", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.failOn = "fetch"
			require.ErrorIs(t, choose(t, git), errFakeGit)
		})

		t.Run("base と競合している", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.failOn = "merge-tree"
			require.ErrorIs(t, choose(t, git), errMergeTree)
		})

		t.Run("base に宣言が無い", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.tree.base = ""
			err := choose(t, git)
			require.ErrorIs(t, err, errNoDeclaration)
			require.ErrorContains(t, err, testTip)
		})

		t.Run("merge した後の木に宣言が無い", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.tree.merged = ""
			err := choose(t, git)
			require.ErrorIs(t, err, errNoDeclaration)
			require.ErrorContains(t, err, testTree)
		})

		t.Run("宣言が壊れている", func(t *testing.T) {
			t.Parallel()
			git := greenOrigin()
			git.tree.base = brokenDeclare
			require.ErrorIs(t, choose(t, git), errSyntax)
		})
	})
}

func Test_snapshot_same(t *testing.T) {
	t.Parallel()

	base := func() snapshot { return snapshot{event: testEvent(), tip: testTip, history: openHistory()} }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文の編集で動く更新時刻は変化に数えない", func(t *testing.T) {
			t.Parallel()
			other := base()
			other.event.PullRequest.UpdatedAt = testStart.Add(time.Minute)
			assert.True(t, base().same(other))
		})

		t.Run("base の名前が変われば違う", func(t *testing.T) {
			t.Parallel()
			other := base()
			other.event.PullRequest.Base.Ref = "other"
			assert.False(t, base().same(other))
		})
	})
}

func Test_pullHistory_settledOn(t *testing.T) {
	t.Parallel()

	moved := func(from, to string) historyEvent {
		return historyEvent{Type: eventBaseChanged, CreatedAt: testStart, From: from, To: to}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が無ければ今の base に届いている", func(t *testing.T) {
			t.Parallel()
			assert.True(t, openHistory().settledOn(headSHA, mainLine))
		})

		t.Run("最後の変更の先が今の base なら届いている", func(t *testing.T) {
			t.Parallel()
			h := openHistory(moved("a", "b"), moved("b", mainLine), historyEvent{Type: eventReopened, CreatedAt: testStart})
			assert.True(t, h.settledOn(headSHA, mainLine))
		})

		t.Run("最後の変更の先が違えば届いていない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, openHistory(moved(mainLine, "b")).settledOn(headSHA, mainLine))
		})

		t.Run("閉じていれば届いていない", func(t *testing.T) {
			t.Parallel()
			h := openHistory()
			h.State = "CLOSED"
			assert.False(t, h.settledOn(headSHA, mainLine))
		})

		t.Run("base の名前が違えば届いていない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, openHistory().settledOn(headSHA, "other"))
		})
	})
}

func Test_pullHistory_state(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手動と自動の base の変更だけを渡す", func(t *testing.T) {
			t.Parallel()
			h := openHistory(
				historyEvent{Type: eventBaseChanged, CreatedAt: testStart, From: "a", To: "b"},
				historyEvent{Type: eventReopened, CreatedAt: testStart},
				historyEvent{Type: eventBaseMoved, CreatedAt: testStart, From: "b", To: "c"},
			)
			assert.Equal(t, openState(
				baseChange{CreatedAt: testStart, From: "a", To: "b"}, baseChange{CreatedAt: testStart, From: "b", To: "c"},
			), h.state())
		})
	})
}

func Test_pullHistory_outdates(t *testing.T) {
	t.Parallel()

	reopened := openHistory(historyEvent{Type: eventReopened, CreatedAt: testStart})
	pushed := openHistory(historyEvent{Type: eventForcePushed, CreatedAt: testStart})
	at := func(offset time.Duration) workflowRun { return startedAt(passed("go.yaml"), testStart.Add(offset)) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("操作より後の run を残す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, reopened.outdates(at(time.Second)))
			assert.False(t, pushed.outdates(at(time.Second)))
		})

		t.Run("操作より前の run を捨てる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, reopened.outdates(at(-time.Second)))
			assert.True(t, pushed.outdates(at(-time.Second)))
		})

		t.Run("同じ秒の run は、前後が分からないので捨てる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, reopened.outdates(at(0)))
			assert.True(t, pushed.outdates(at(0)))
		})

		t.Run("base の変更は、gate の判定に任せる", func(t *testing.T) {
			t.Parallel()
			h := openHistory(historyEvent{Type: eventBaseChanged, CreatedAt: testStart, From: "a", To: mainLine})
			assert.False(t, h.outdates(at(-time.Second)))
		})
	})
}

func Test_historyEvent_changesBase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base の変更だけに当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, historyEvent{Type: eventBaseChanged}.changesBase())
			assert.True(t, historyEvent{Type: eventBaseMoved}.changesBase())
			assert.False(t, historyEvent{Type: eventReopened}.changesBase())
		})
	})
}

func Test_historyEvent_readable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base の変更には変更元と変更先を求める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, historyEvent{Type: eventBaseMoved, From: "a", To: mainLine}.readable())
			assert.False(t, historyEvent{Type: eventBaseMoved, From: "a"}.readable())
			assert.False(t, historyEvent{Type: eventBaseMoved, To: mainLine}.readable())
		})

		t.Run("強制 push には変更先を求めない", func(t *testing.T) {
			t.Parallel()
			assert.True(t, historyEvent{Type: eventForcePushed}.readable())
		})

		t.Run("知らない種類を読めないとする", func(t *testing.T) {
			t.Parallel()
			assert.False(t, historyEvent{Type: "ClosedEvent", From: "a", To: mainLine}.readable())
		})
	})
}

func Test_verdictRows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("待たない検査、落ちたもの、待ち、成功の順に並べる", func(t *testing.T) {
			t.Parallel()
			result := verdict{
				missing: []string{"sql.yaml"}, failed: []workflowRun{testRun("lint.yaml", statusCompleted, "failure")},
				unfinished: []workflowRun{testRun("docs.yaml", "queued", "")}, succeeded: []workflowRun{passed("go.yaml")},
			}
			selected := selection{
				released: []string{"old.yaml"}, promoted: []string{"gone.yaml"}, changedFiles: maxFilteredFiles + 1,
				names: map[string]string{"go.yaml": "Go"},
			}
			assert.Equal(t, []string{
				"⚠️ old.yaml: workflow が消えているので待ちません",
				"⚠️ gone.yaml: workflow が消えているので待ちません",
				"❌ sql.yaml: 起動していません",
				"❌ lint.yaml: failure https://example.com/lint.yaml",
				"⏳ docs.yaml: 終わっていません https://example.com/docs.yaml",
				"✅ Go: 成功",
				"変更が 3001 ファイルあり、GitHub が paths を判定する上限の 3000 を超えています。検査が起動しなかったときの手順は " + setupGuide + " にあります",
			}, verdictRows(result, selected))
		})
	})
}
