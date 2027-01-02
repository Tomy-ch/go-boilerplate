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
	errFakeLogin checkError = "fake token failed"

	conclusionStopped = "cancelled" //nolint:misspell // GitHub API の値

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

// lineServer は、手動の run の一覧を返し、起動の要求を記録する GitHub の代わりです。
type lineServer struct {
	runs       []workflowRun
	refuse     string
	limit      string
	drained    string
	dispatched []string
	refs       []string
}

func (f fakeLine) run(_ context.Context, args ...string) (string, error) {
	command := strings.Join(args, " ")
	if f.failOn != "" && strings.HasPrefix(command, f.failOn) {
		return "", errFakeGit
	}
	switch args[0] {
	case "symbolic-ref":
		return "refs/heads/" + mainLine + "\n", nil
	case "rev-parse":
		return headSHA + "\n", nil
	case "ls-remote":
		if command != "ls-remote origin refs/heads/"+mainLine {
			return "", errFakeGit
		}
		listed := otherSHA + "\trefs/copy/refs/heads/" + mainLine + "\n"
		if f.tip == "" {
			return listed, nil
		}
		return listed + f.tip + "\trefs/heads/" + mainLine + "\n", nil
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

func (s *lineServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("event") != "workflow_dispatch" || r.URL.Query().Get("head_sha") != headSHA {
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
	if file == s.limit {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if file == s.drained {
		w.Header().Set("Retry-After", "60")
	}
	w.WriteHeader(http.StatusNoContent)
}

func newTestLine(t *testing.T, server *lineServer) (*line, *fakeClock) {
	t.Helper()
	c, fake := newTestClient(t, server.serve)
	return &line{client: c, branch: mainLine, sha: headSHA, decls: mustParse(t, goOnly, docsSkipped, sqlOnly)}, fake
}

func numbered(run workflowRun, id, number int64) workflowRun {
	run.ID, run.RunNumber = id, number
	return run
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_runLine(t *testing.T) {
	execute := func(t *testing.T, command string, git fakeLine, server *lineServer) error {
		t.Helper()
		captureLog(t)
		c, fake := newTestClient(t, server.serve)
		return runLine(t.Context(), command, git.run, fixedToken, fake.clock(), c.apiURL)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("line-start は検査を起こす", func(t *testing.T) {
			server := &lineServer{}
			require.NoError(t, execute(t, "line-start", syncedLine(), server))
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("line-status は何も起こさず、成功していない検査を返す", func(t *testing.T) {
			server := &lineServer{}
			require.ErrorIs(t, execute(t, "line-status", syncedLine(), server), errLineNotReady)
			assert.Empty(t, server.dispatched)
		})

		t.Run("先端が違えば何も起こさない", func(t *testing.T) {
			server := &lineServer{}
			git := syncedLine()
			git.tip = otherSHA
			require.ErrorIs(t, execute(t, "line-start", git, server), errNotAtTip)
			assert.Empty(t, server.dispatched)
		})
	})
}

//nolint:paralleltest // t.Setenv で PATH を差し替えるため並列化できない
func Test_ghToken(t *testing.T) {
	fakeGH := func(t *testing.T, script string) {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o700)) //nolint:gosec // 実行する偽の gh
		t.Setenv("PATH", dir)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("gh が github.com に持つ認証を、改行を落として返す", func(t *testing.T) {
			fakeGH(t, `echo "$*"`)
			got, err := ghToken(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "auth token --hostname github.com", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("gh の失敗を認証の失敗として返す", func(t *testing.T) {
			fakeGH(t, "exit 1")
			_, err := ghToken(t.Context())
			require.ErrorIs(t, err, errLogin)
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
			assert.Equal(t, "https://api.example.com", got.client.apiURL)
			assert.Equal(t, testStart.Add(lineLimit), got.client.deadline)
		})

		t.Run("https の URL からリポジトリ名を読む", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "https://github.com/owner/repo"
			got, err := open(t, git, fixedToken)
			require.NoError(t, err)
			assert.Equal(t, testRepository, got.client.repository)
		})

		t.Run("認証情報と .git の付いた URL からリポジトリ名を読む", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "https://user:secret@github.com/owner/repo.git"
			got, err := open(t, git, fixedToken)
			require.NoError(t, err)
			assert.Equal(t, testRepository, got.client.repository)
		})

		t.Run("443 番の ssh の URL からリポジトリ名を読む", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "ssh://git@ssh.github.com:443/owner/repo.git"
			got, err := open(t, git, fixedToken)
			require.NoError(t, err)
			assert.Equal(t, testRepository, got.client.repository)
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

		t.Run("github.com でない origin を弾く", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "https://example.com/owner/repo.git"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errRepository)
		})

		t.Run("読めない URL の認証情報を文面に出さない", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.remote = "https://user:secret@github.com/owner"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errRepository)
			assert.NotContains(t, err.Error(), "secret")
		})

		t.Run("先端を読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "ls-remote"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("宣言を読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "ls-tree"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("origin の URL を読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "remote"
			_, err := open(t, git, fixedToken)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("認証の失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			_, err := open(t, syncedLine(), func(context.Context) (string, error) { return "", errFakeLogin })
			require.ErrorIs(t, err, errFakeLogin)
		})
	})
}

func Test_openClient(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("REST と GraphQL の宛先を同じ API にそろえる", func(t *testing.T) {
			t.Parallel()
			fake := &fakeClock{current: testStart}
			got, err := openClient(t.Context(), syncedLine().run, fixedToken, fake.clock(), defaultAPIURL)
			require.NoError(t, err)
			assert.Equal(t, "https://api.github.com", got.apiURL)
			assert.Equal(t, "https://api.github.com/graphql", got.graphqlURL)
			assert.Equal(t, testRepository, got.repository)
		})
	})
}

func Test_remoteTip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前がすべて一致する ref の先端だけを返す", func(t *testing.T) {
			t.Parallel()
			tip, err := remoteTip(t.Context(), syncedLine().run, branchRefPrefix+mainLine)
			require.NoError(t, err)
			assert.Equal(t, headSHA, tip)
		})

		t.Run("ref が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.tip = ""
			tip, err := remoteTip(t.Context(), git.run, branchRefPrefix+mainLine)
			require.NoError(t, err)
			assert.Empty(t, tip)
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

		t.Run("origin の先端が違えば弾く", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.tip = otherSHA
			_, _, err := lineTip(t.Context(), git.run)
			require.ErrorIs(t, err, errNotAtTip)
			assert.Contains(t, err.Error(), mainLine)
		})

		t.Run("末尾だけが同じ ref しか無ければ弾く", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.tip = ""
			_, _, err := lineTip(t.Context(), git.run)
			require.ErrorIs(t, err, errNotAtTip)
			assert.Contains(t, err.Error(), mainLine)
		})

		t.Run("ブランチを読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "symbolic-ref"
			_, _, err := lineTip(t.Context(), git.run)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("HEAD を読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "rev-parse"
			_, _, err := lineTip(t.Context(), git.run)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("origin を読めない失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			git := syncedLine()
			git.failOn = "ls-remote"
			_, _, err := lineTip(t.Context(), git.run)
			require.ErrorIs(t, err, errFakeGit)
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_line_start(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("外す検査を除き、まだ起こしていない検査をブランチで起こす", func(t *testing.T) {
			logged := captureLog(t)
			server := &lineServer{}
			l, _ := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
			assert.Equal(t, []string{mainLine, mainLine}, server.refs)
			assert.Contains(t, logged.String(), "2 本を起こしました")
		})

		t.Run("成功した検査と実行中の検査は、起こさず待たずに状態を出す", func(t *testing.T) {
			logged := captureLog(t)
			server := &lineServer{runs: []workflowRun{passed("go.yaml"), testRun("sql.yaml", "in_progress", "")}}
			l, fake := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Empty(t, server.dispatched)
			assert.Empty(t, fake.slept)
			assert.Contains(t, logged.String(), "✅ Go: 成功")
			assert.Contains(t, logged.String(), "⏳ SQL: 終わっていません")
		})

		t.Run("失敗した検査だけをもう一度起こす", func(t *testing.T) {
			captureLog(t)
			server := &lineServer{runs: []workflowRun{passed("go.yaml"), testRun("sql.yaml", statusCompleted, "failure")}}
			l, _ := newTestLine(t, server)
			require.NoError(t, l.start(t.Context()))
			assert.Equal(t, []string{"sql.yaml"}, server.dispatched)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("起こせなかった検査を数えずに失敗を返す", func(t *testing.T) {
			logged := captureLog(t)
			l, _ := newTestLine(t, &lineServer{refuse: "go.yaml"})
			require.ErrorIs(t, l.start(t.Context()), errAPI)
			assert.Contains(t, logged.String(), "1 本を起こしました")
		})

		t.Run("一覧を読めなければ何も起こさない", func(t *testing.T) {
			captureLog(t)
			server := &lineServer{}
			l, _ := newTestLine(t, server)
			l.sha = otherSHA
			require.ErrorIs(t, l.start(t.Context()), errAPI)
			assert.Empty(t, server.dispatched)
		})
	})
}

func Test_line_dispatch(t *testing.T) {
	t.Parallel()

	pending := []lineCheck{{file: "go.yaml", name: "Go"}, {file: "sql.yaml", name: "SQL"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("間を空けて順に起こす", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{}
			l, fake := newTestLine(t, server)
			started, problems := l.dispatch(t.Context(), pending)
			assert.Empty(t, problems)
			assert.Equal(t, 2, started)
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
			assert.Equal(t, []time.Duration{dispatchInterval, dispatchInterval}, fake.slept)
		})

		t.Run("最後の検査を起こした後の待ち時間では失敗しない", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{drained: "sql.yaml"})
			l.client.deadline = testStart.Add(30 * time.Second)
			started, problems := l.dispatch(t.Context(), pending)
			assert.Empty(t, problems)
			assert.Equal(t, 2, started)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("やり直しても変わらない失敗は名指しし、残りは起こす", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{refuse: "go.yaml"}
			l, _ := newTestLine(t, server)
			started, problems := l.dispatch(t.Context(), pending)
			assert.Equal(t, 1, started)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems, errAPI)
			assert.Contains(t, problems.Error(), "Go")
			assert.Equal(t, []string{"go.yaml", "sql.yaml"}, server.dispatched)
		})

		t.Run("回数の制限に当たれば止め、起こしていない検査を名指しする", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{limit: "go.yaml"}
			l, _ := newTestLine(t, server)
			started, problems := l.dispatch(t.Context(), pending)
			assert.Zero(t, started)
			require.ErrorIs(t, problems, errAPI)
			require.ErrorIs(t, problems, errNotStarted)
			assert.Contains(t, problems.Error(), "SQL")
			assert.Equal(t, []string{"go.yaml"}, server.dispatched)
		})

		t.Run("次を起こすまで待つと期限を過ぎるなら、理由を添えて止める", func(t *testing.T) {
			t.Parallel()
			server := &lineServer{drained: "go.yaml"}
			l, _ := newTestLine(t, server)
			l.client.deadline = testStart.Add(30 * time.Second)
			started, problems := l.dispatch(t.Context(), pending)
			assert.Equal(t, 1, started)
			require.ErrorIs(t, problems, errRateLimit)
			require.ErrorIs(t, problems, errNotStarted)
			assert.Equal(t, []string{"go.yaml"}, server.dispatched)
		})
	})
}

//nolint:paralleltest // 標準ロガーを捕まえるため並列化できない
func Test_line_status(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("対象がすべて成功していれば、外した検査の理由と結果を出して通す", func(t *testing.T) {
			logged := captureLog(t)
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{passed("go.yaml"), passed("sql.yaml")}})
			require.NoError(t, l.status(t.Context()))
			assert.Equal(t, mainLine+" の "+headSHA+"\n"+
				"⏭️ Docs: 対象外（理由）\n"+
				"✅ Go: 成功 https://example.com/go.yaml\n"+
				"✅ SQL: 成功 https://example.com/sql.yaml\n"+
				"✅ 検査 2 本の成功を確認しました\n", logged.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("成功していない検査をすべて名指しする", func(t *testing.T) {
			captureLog(t)
			l, _ := newTestLine(t, &lineServer{})
			err := l.status(t.Context())
			require.ErrorIs(t, err, errLineNotReady)
			assert.Contains(t, err.Error(), "Go, SQL")
		})

		t.Run("実行中の検査を成功と数えない", func(t *testing.T) {
			captureLog(t)
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{passed("go.yaml"), testRun("sql.yaml", "in_progress", "")}})
			err := l.status(t.Context())
			require.ErrorIs(t, err, errLineNotReady)
			assert.NotContains(t, err.Error(), "Go")
		})

		t.Run("取り消された検査を成功と数えない", func(t *testing.T) {
			captureLog(t)
			stopped := testRun("sql.yaml", statusCompleted, conclusionStopped)
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{passed("go.yaml"), stopped}})
			require.ErrorIs(t, l.status(t.Context()), errLineNotReady)
		})

		t.Run("一覧を読めなければ失敗を伝播する", func(t *testing.T) {
			captureLog(t)
			l, _ := newTestLine(t, &lineServer{})
			l.sha = otherSHA
			require.ErrorIs(t, l.status(t.Context()), errAPI)
		})
	})
}

func Test_joinNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("制御文字を落として並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "A B, C", joinNames([]lineCheck{{name: "A\nB"}, {name: "C"}}))
		})
	})
}

func Test_line_checks(t *testing.T) {
	t.Parallel()

	older := numbered(testRun("go.yaml", statusCompleted, "failure"), 20, 1)
	newer := numbered(passed("go.yaml"), 10, 2)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外す検査を除き、宣言の順に返す", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{})
			l.decls = mustParse(t, sqlOnly, docsSkipped, goOnly)
			got, err := l.checks(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []lineCheck{{file: "sql.yaml", name: "SQL"}, {file: "go.yaml", name: "Go"}}, got)
		})

		t.Run("一覧で後にある新しい番号の run を選ぶ", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{older, newer}})
			got, err := l.checks(t.Context())
			require.NoError(t, err)
			require.NotEmpty(t, got)
			assert.Equal(t, &newer, got[0].run)
		})

		t.Run("一覧で先にある新しい番号の run を選ぶ", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{runs: []workflowRun{newer, older}})
			got, err := l.checks(t.Context())
			require.NoError(t, err)
			require.NotEmpty(t, got)
			assert.Equal(t, &newer, got[0].run)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象が 1 本も無い宣言を成功と扱わない", func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLine(t, &lineServer{})
			l.decls = mustParse(t, docsSkipped)
			_, err := l.checks(t.Context())
			require.ErrorIs(t, err, errNoLineCheck)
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
			assert.False(t, newWorkflow("a.yaml", "on:\n  push:\n    workflow_dispatch:\n").dispatchable())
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
			wait, err := c.dispatch(t.Context(), "go.yaml", mainLine)
			require.NoError(t, err)
			assert.Zero(t, wait)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗してもやり直さず、待ち時間を返す", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, fake := newTestClient(t, failFirst(1, http.StatusBadGateway, &calls))
			wait, err := c.dispatch(t.Context(), "go.yaml", mainLine)
			require.ErrorIs(t, err, errAPI)
			assert.Equal(t, retryDelay, wait)
			assert.Equal(t, 1, calls)
			assert.Empty(t, fake.slept)
		})
	})
}
