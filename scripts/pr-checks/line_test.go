package main

import (
	"context"
	"encoding/json"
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
	errFakeToken checkError = "fake token failed"

	docsSkipped = `{"name": "Docs", "workflow": "docs.yaml", "always": "x", "skipUnfilteredRun": "理由"}`
	sqlOnly     = `{"name": "SQL", "workflow": "sql.yaml", "paths": ["**.sql"]}`
)

// fakeLine は、checkout したブランチと origin の先端を文字列で表した git の代わりです。
type fakeLine struct {
	tip         string
	remote      string
	declaration string
	failOn      string
}

func (f fakeLine) run(_ context.Context, args ...string) (string, error) {
	command := strings.Join(args, " ")
	if f.failOn != "" && strings.HasPrefix(command, f.failOn) {
		return "", errFakeGit
	}
	switch args[0] {
	case "symbolic-ref":
		return mainLine + "\n", nil
	case "rev-parse":
		return headSHA + "\n", nil
	case "ls-remote":
		if f.tip == "" {
			return "", nil
		}
		return f.tip + "\t" + args[2] + "\n", nil
	case "remote":
		return f.remote + "\n", nil
	case "show":
		return f.declaration, nil
	default:
		if f.declaration == "" {
			return "", nil
		}
		return declarationFile + "\n", nil
	}
}

func syncedLine() fakeLine {
	return fakeLine{tip: headSHA, remote: "git@github.com:" + testRepository + ".git", declaration: declare(goOnly, docsSkipped, sqlOnly)}
}

func fixedToken(context.Context) (string, error) { return testToken, nil }

// lineServer は、手動の run の一覧を返し、起動の要求を記録する GitHub の代わりです。
type lineServer struct {
	runs       []workflowRun
	refuse     string
	dispatched []string
	refs       []string
}

func (s *lineServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("event") != dispatchEvent || r.URL.Query().Get("head_sha") != headSHA {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"total_count": len(s.runs), "workflow_runs": s.runs})
		return
	}
	file := filepath.Base(filepath.Dir(r.URL.Path))
	var body struct {
		Ref string `json:"ref"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		panic(err)
	}
	s.dispatched = append(s.dispatched, file)
	s.refs = append(s.refs, body.Ref)
	if file == s.refuse {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func newTestLine(t *testing.T, server *lineServer) (*line, *fakeClock) {
	t.Helper()
	c, fake := newTestClient(t, server.serve)
	return &line{client: c, branch: mainLine, sha: headSHA, decls: mustParse(t, goOnly, docsSkipped, sqlOnly)}, fake
}

func numbered(run workflowRun, id int64) workflowRun {
	run.ID, run.RunNumber = id, id
	return run
}

func Test_ghToken(t *testing.T) {
	fakeGH := func(t *testing.T, script string) {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o700)) //nolint:gosec // 実行する偽の gh
		t.Setenv("PATH", dir)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("gh が持つ認証を、改行を落として返す", func(t *testing.T) {
			fakeGH(t, `echo "$1 $2"`)
			got, err := ghToken(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "auth token", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("gh の失敗を認証の失敗として返す", func(t *testing.T) {
			fakeGH(t, "exit 1")
			_, err := ghToken(t.Context())
			require.ErrorIs(t, err, errToken)
		})
	})
}

func Test_openLine(t *testing.T) {
	t.Parallel()

	open := func(t *testing.T, git fakeLine, token tokenSource) (*line, error) {
		t.Helper()
		fake := &fakeClock{current: testStart}
		return openLine(t.Context(), git.run, token, fake.clock(), "https://api.example.com")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先端の宣言と、origin のリポジトリと、認証をそろえる", func(t *testing.T) {
			t.Parallel()
			got, err := open(t, syncedLine(), fixedToken)
			require.NoError(t, err)
			assert.Equal(t, mainLine, got.branch)
			assert.Equal(t, headSHA, got.sha)
			assert.Equal(t, []string{"go.yaml", "docs.yaml", "sql.yaml"}, got.decls.names)
			assert.Equal(t, testRepository, got.client.repository)
			assert.Equal(t, testToken, got.client.token)
			assert.Equal(t, testStart.Add(lineLimit), got.client.deadline)
		})

		t.Run("https の URL からもリポジトリ名を読む", func(t *testing.T) {
			t.Parallel()
			for _, remote := range []string{"https://github.com/owner/repo", "https://github.com/owner/repo.git"} {
				git := syncedLine()
				git.remote = remote
				got, err := open(t, git, fixedToken)
				require.NoError(t, err)
				assert.Equal(t, testRepository, got.client.repository)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先端に宣言が無ければ弾く", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.declaration = ""
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errNoDeclaration)
		})

		t.Run("リポジトリ名を読めない URL を弾く", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "repo"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errRepository)
		})

		t.Run("git と認証の失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			for _, command := range []string{"ls-remote", "ls-tree", "remote"} {
				git := syncedLine()
				git.failOn = command
				_, err := open(t, git, fixedToken)
				require.ErrorIs(t, err, errFakeGit, command)
			}
			_, err := open(t, syncedLine(), func(context.Context) (string, error) { return "", errFakeToken })
			require.ErrorIs(t, err, errFakeToken)
		})
	})
}

func Test_lineTip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブランチと、origin と一致した先端を返す", func(t *testing.T) {
			t.Parallel()
			branch, sha, err := lineTip(t.Context(), syncedLine().run)
			require.NoError(t, err)
			assert.Equal(t, mainLine, branch)
			assert.Equal(t, headSHA, sha)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("origin の先端が違うか、ブランチが無ければ弾く", func(t *testing.T) {
			t.Parallel()
			for _, tip := range []string{otherSHA, ""} {
				git := syncedLine()
				git.tip = tip
				_, _, err := lineTip(t.Context(), git.run)
				require.ErrorIs(t, err, errNotAtTip)
				assert.Contains(t, err.Error(), mainLine)
			}
		})

		t.Run("git の失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			for _, command := range []string{"symbolic-ref", "rev-parse", "ls-remote"} {
				git := syncedLine()
				git.failOn = command
				_, _, err := lineTip(t.Context(), git.run)
				require.ErrorIs(t, err, errFakeGit, command)
			}
		})
	})
}

func Test_line_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外す検査を除き、まだ起こしていない検査をブランチで起こす", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{}
			l, fake := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
			assert.Equal(t, []string{mainLine, mainLine}, server.refs)
			assert.Equal(t, []time.Duration{dispatchInterval, dispatchInterval}, fake.slept)
		})

		t.Run("成功した検査と実行中の検査は起こさない", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{runs: []workflowRun{passed("go.yaml"), testRun("sql.yaml", "in_progress", "")}}
			l, _ := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Empty(t, server.dispatched)
		})

		t.Run("失敗した検査だけをもう一度起こす", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{runs: []workflowRun{passed("go.yaml"), testRun("sql.yaml", statusCompleted, "failure")}}
			l, _ := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Equal(t, []string{"sql.yaml"}, server.dispatched)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起こせなかった検査を名指しし、残りは起こす", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{refuse: "go.yaml"}
			l, _ := newTestLine(t, server)
			err := l.start(t.Context())
			require.ErrorIs(t, err, errAPI)
			assert.Contains(t, err.Error(), "Go")
			assert.NotContains(t, err.Error(), "SQL")
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
		})

		t.Run("一覧を読めなければ何も起こさない", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{}
			l, _ := newTestLine(t, server)
			l.sha = otherSHA
			require.ErrorIs(t, l.start(t.Context()), errAPI)
			assert.Empty(t, server.dispatched)
		})
	})
}

func Test_line_status(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象がすべて成功していれば通す", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{passed("go.yaml"), passed("sql.yaml")}})
			require.NoError(t, l.status(t.Context()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗、実行中、未起動のどれかがあれば、その検査を名指しする", func(t *testing.T) {
			t.Parallel()
			for _, runs := range [][]workflowRun{
				{passed("go.yaml")},
				{passed("go.yaml"), testRun("sql.yaml", "in_progress", "")},
				{passed("go.yaml"), testRun("sql.yaml", statusCompleted, "cancelled")},
			} {
				l, _ := newTestLine(t, &lineServer{runs: runs})
				err := l.status(t.Context())
				require.ErrorIs(t, err, errLineNotReady)
				assert.Contains(t, err.Error(), "SQL")
				assert.NotContains(t, err.Error(), "Go")
			}
		})

		t.Run("一覧を読めなければ失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{})
			l.sha = otherSHA
			require.ErrorIs(t, l.status(t.Context()), errAPI)
		})
	})
}

func Test_line_checks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外す検査を除き、宣言の順に、いちばん新しい run を添える", func(t *testing.T) {
			t.Parallel()
			older := numbered(testRun("go.yaml", statusCompleted, "failure"), 1)
			newer := numbered(passed("go.yaml"), 2)
			for _, runs := range [][]workflowRun{{older, newer}, {newer, older}} {
				l, _ := newTestLine(t, &lineServer{runs: runs})
				got, err := l.checks(t.Context())
				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, "Go", got[0].name)
				assert.Equal(t, int64(2), got[0].run.ID)
				assert.Equal(t, lineCheck{file: "sql.yaml", name: "SQL"}, got[1])
			}
		})
	})
}

func Test_lineCheck_succeeded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わって success の run だけを成功とする", func(t *testing.T) {
			t.Parallel()
			success, skipped := passed("go.yaml"), testRun("go.yaml", statusCompleted, "skipped")
			running := testRun("go.yaml", "in_progress", conclusionSuccess)
			assert.True(t, lineCheck{run: &success}.succeeded())
			assert.False(t, lineCheck{run: &skipped}.succeeded())
			assert.False(t, lineCheck{run: &running}.succeeded())
			assert.False(t, lineCheck{}.succeeded())
		})
	})
}

func Test_lineCheck_settled(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功と実行中は起こし直さず、失敗と未起動は起こす", func(t *testing.T) {
			t.Parallel()
			success, queued := passed("go.yaml"), testRun("go.yaml", "queued", "")
			failed := testRun("go.yaml", statusCompleted, "failure")
			assert.True(t, lineCheck{run: &success}.settled())
			assert.True(t, lineCheck{run: &queued}.settled())
			assert.False(t, lineCheck{run: &failed}.settled())
			assert.False(t, lineCheck{}.settled())
		})
	})
}

func Test_lineCheck_row(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("状態ごとに違う行を、run があれば URL つきで返す", func(t *testing.T) {
			t.Parallel()
			success, running := passed("go.yaml"), testRun("go.yaml", "in_progress", "")
			failed := testRun("go.yaml", statusCompleted, "failure")
			assert.Equal(t, "➖ Go: まだ起こしていません", lineCheck{name: "Go"}.row())
			assert.Equal(t, "✅ Go: 成功 https://example.com/go.yaml", lineCheck{name: "Go", run: &success}.row())
			assert.Equal(t, "⏳ Go: 終わっていません https://example.com/go.yaml", lineCheck{name: "Go", run: &running}.row())
			assert.Equal(t, "❌ Go: failure https://example.com/go.yaml", lineCheck{name: "Go", run: &failed}.row())
		})
	})
}

func Test_declarations_undispatchable(t *testing.T) {
	t.Parallel()

	manual := newWorkflow("go.yaml", "on:\n  pull_request:\n  workflow_dispatch:\n")
	prOnly := newWorkflow("go.yaml", "on:\n  pull_request:\n")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手動で起こせる検査と、外す検査と、宣言の無い workflow は通す", func(t *testing.T) {
			t.Parallel()
			docs := newWorkflow("docs.yaml", "on:\n  pull_request:\n")
			other := newWorkflow("other.yaml", "on:\n  push:\n")
			assert.Empty(t, mustParse(t, goOnly, docsSkipped).undispatchable([]workflow{manual, docs, other}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外す理由も手動の起動口も無い検査を名指しする", func(t *testing.T) {
			t.Parallel()
			problems := mustParse(t, goOnly).undispatchable([]workflow{prOnly})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errNotDispatchable)
			assert.Contains(t, problems[0].Error(), "go.yaml")
		})
	})
}

func Test_workflow_dispatchable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("on の直下の workflow_dispatch だけを起動口と見る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "on:\n  workflow_dispatch: # note\n").dispatchable())
			assert.True(t, newWorkflow("a.yaml", "on:\n  workflow_dispatch:\n    inputs:\n").dispatchable())
			assert.False(t, newWorkflow("a.yaml", "on:\n  # workflow_dispatch:\n  push:\n").dispatchable())
			assert.False(t, newWorkflow("a.yaml", "on:\n  push:\njobs:\n  workflow_dispatch:\n").dispatchable())
			assert.False(t, newWorkflow("a.yaml", "jobs:\n").dispatchable())
		})
	})
}

func Test_client_dispatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow の起動の口へ、ブランチを渡す", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/repos/owner/repo/actions/workflows/go.yaml/dispatches", r.URL.Path)
				var body map[string]string
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, map[string]string{"ref": mainLine}, body)
				writeJSON(w, map[string]int64{"workflow_run_id": 1})
			})
			require.NoError(t, c.dispatch(t.Context(), "go.yaml", mainLine))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗してもやり直さない", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, fake := newTestClient(t, failFirst(1, http.StatusBadGateway, &calls))
			require.ErrorIs(t, c.dispatch(t.Context(), "go.yaml", mainLine), errAPI)
			assert.Equal(t, 1, calls)
			assert.Empty(t, fake.slept)
		})
	})
}

func Test_client_dispatchedRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手動の run だけを、先端で絞って問い合わせる", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{runs: []workflowRun{passed("go.yaml")}}
			c, _ := newTestClient(t, server.serve)
			got, err := c.dispatchedRuns(t.Context(), headSHA)
			require.NoError(t, err)
			assert.Equal(t, server.runs, got)
		})
	})
}

func Test_client_settledRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したイベントで問い合わせる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "push", r.URL.Query().Get("event"))
				pagedRuns(1)(w, r)
			})
			got, err := c.settledRuns(t.Context(), "push", headSHA)
			require.NoError(t, err)
			assert.Len(t, got, 1)
		})
	})
}
