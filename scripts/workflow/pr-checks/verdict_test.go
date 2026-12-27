package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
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

// fakeOrigin は、base の先端と、手元で作った merge 後の木を文字列で表した git の代わりです。
type fakeOrigin struct {
	tree   fakeTree
	tips   []string
	failOn string
	calls  *[]string
}

// pullServer は、1 つの PR の状態を返す GitHub の代わりです。後ろの要素ほど後の読み取りで返し、最後の要素を繰り返します。
type pullServer struct {
	pulls     []map[string]any
	histories []pullRequestState
	runs      []workflowRun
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
	kind := "runs"
	switch {
	case r.URL.Path == "/graphql":
		kind = "graphql"
	case strings.Contains(r.URL.Path, "/pulls/"):
		kind = "pulls"
	}
	at := s.reads[kind]
	s.reads[kind]++
	if kind == s.refuse {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch kind {
	case "graphql":
		history := s.histories[min(at, len(s.histories)-1)]
		writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": history}}})
	case "pulls":
		writeJSON(w, s.pulls[min(at, len(s.pulls)-1)])
	default:
		writeJSON(w, map[string]any{"total_count": len(s.runs), "workflow_runs": s.runs})
	}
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
		pulls: []map[string]any{testPull(nil)}, histories: []pullRequestState{openState()}, runs: runs, reads: map[string]int{},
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
		return runVerdict(t.Context(), number, git.run, fixedToken, fake.clock(), c.apiURL)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("検査がすべて成功していれば head の SHA を返す", func(t *testing.T) {
			got, err := execute(t, "7", greenOrigin(), greenServer(passed("go.yaml")))
			require.NoError(t, err)
			assert.Equal(t, headSHA, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("番号が正の整数でなければ何も読まない", func(t *testing.T) {
			git, server := greenOrigin(), greenServer(passed("go.yaml"))
			for _, number := range []string{"", "0", "-7", "7x"} {
				_, err := execute(t, number, git, server)
				require.ErrorIs(t, err, errPullNumber, number)
			}
			assert.Empty(t, *git.calls)
			assert.Empty(t, server.reads)
		})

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

		t.Run("開き直しと同じ秒に起きた検査を数える", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.histories = []pullRequestState{openState(baseChange{CreatedAt: testStart})}
			head, _, err := judge(t, greenOrigin(), server)
			require.NoError(t, err)
			assert.Equal(t, headSHA, head)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("失敗した検査を名指しする", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer(testRun("go.yaml", statusCompleted, "failure")))
			assert.Contains(t, logged, "❌ Go: failure")
		})

		t.Run("取り消された検査を通さない", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer(testRun("go.yaml", statusCompleted, "cancelled")))
			assert.Contains(t, logged, "❌ Go: cancelled")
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

		t.Run("ci-gate の成功を検査の成功に数えない", func(t *testing.T) {
			logged := rejects(t, errNotSucceeded, greenOrigin(), greenServer(passed(gateFile)))
			assert.Contains(t, logged, "❌ Go: 起動していません")
		})

		t.Run("開き直す前の成功を数えない", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.histories = []pullRequestState{openState(baseChange{CreatedAt: testStart.Add(2 * time.Second)})}
			logged := rejects(t, errNotSucceeded, greenOrigin(), server)
			assert.Contains(t, logged, "❌ Go: 起動していません")
		})

		t.Run("読む間に head が動いた", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			moved := openState()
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

		t.Run("読む間に開き直された", func(t *testing.T) {
			server := greenServer(passed("go.yaml"))
			server.histories = append(server.histories, openState(baseChange{CreatedAt: testStart}))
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

func Test_inspection_snapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR と base の先端と履歴をそろえる", func(t *testing.T) {
			t.Parallel()
			server := greenServer()
			change := baseChange{CreatedAt: testStart, From: "parent", To: mainLine}
			server.histories = []pullRequestState{openState(change)}
			got, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.NoError(t, err)
			assert.Equal(t, headSHA, got.event.PullRequest.Head.SHA)
			assert.Equal(t, testTip, got.tip)
			assert.Equal(t, []baseChange{change}, got.history.Timeline.Changes)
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
			server.histories[0].HeadSHA = otherSHA
			_, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.ErrorIs(t, err, errPullRequestMoved)
		})

		t.Run("base の変更の履歴が今の base に届いていない", func(t *testing.T) {
			t.Parallel()
			server := greenServer()
			server.histories = []pullRequestState{openState(baseChange{CreatedAt: testStart, From: mainLine, To: "other"})}
			_, err := newInspection(t, greenOrigin(), server).snapshot(t.Context())
			require.ErrorIs(t, err, errPullRequestMoved)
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
			assert.Contains(t, *git.calls, "fetch --quiet --no-tags --no-write-fetch-head origin "+testTip+" "+headSHA)
			assert.Contains(t, *git.calls, "merge-tree --write-tree "+testTip+" "+headSHA)
			assert.Contains(t, strings.Join(*git.calls, "\n"), testTip+"..."+headSHA)
		})

		t.Run("実際の git で、作業ツリーと ref を変えずに選ぶ", func(t *testing.T) {
			t.Parallel()
			dir, head := mergedRepo(t)
			git := func(ctx context.Context, args ...string) (string, error) {
				return runGit(ctx, append([]string{"-C", dir}, args...)...)
			}
			read := func(args ...string) string {
				out, err := git(t.Context(), args...)
				require.NoError(t, err)
				return strings.TrimSpace(out)
			}
			read("remote", "add", "origin", dir)
			tip, refs := read("rev-parse", "HEAD^1"), read("for-each-ref")
			got, err := inspection{git: git, number: testNumber}.selectChecks(t.Context(), target(tip, head))
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Equal(t, 2, got.changedFiles)
			assert.Equal(t, refs, read("for-each-ref"))
			assert.Empty(t, read("status", "--porcelain"))
			assert.NoFileExists(t, filepath.Join(dir, ".git", "FETCH_HEAD"))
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

	base := func() snapshot { return snapshot{event: testEvent(), tip: testTip, history: openState()} }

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

func Test_pullRequestState_settledOn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更が無ければ今の base に届いている", func(t *testing.T) {
			t.Parallel()
			assert.True(t, openState().settledOn(mainLine))
		})

		t.Run("最後の変更の先で決め、開き直しは飛ばす", func(t *testing.T) {
			t.Parallel()
			state := openState(baseChange{From: "a", To: "b"}, baseChange{From: "b", To: mainLine}, baseChange{CreatedAt: testStart})
			assert.True(t, state.settledOn(mainLine))
			assert.False(t, state.settledOn("b"))
		})
	})
}

func Test_widenReopened(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開き直しだけを 1 秒早め、元の値を変えない", func(t *testing.T) {
			t.Parallel()
			changes := []baseChange{{CreatedAt: testStart, From: "a", To: "b"}, {CreatedAt: testStart}}
			assert.Equal(t, []baseChange{
				{CreatedAt: testStart, From: "a", To: "b"}, {CreatedAt: testStart.Add(-time.Second)},
			}, widenReopened(changes))
			assert.Equal(t, testStart, changes[1].CreatedAt)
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
				selected.note(),
			}, verdictRows(result, selected))
		})
	})
}
