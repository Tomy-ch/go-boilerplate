package weekly

import (
	"encoding/json"
	"testing"
	"time"

	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var errGH = xerrors.New("exit status 1")

// row は、GitHub の API が返す Issue です。
type row map[string]any

func TestConnect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originのリポジトリにつなぎ、ghを根で実行する", func(t *testing.T) {
			t.Parallel()

			runner := mock_exec.NewMockRunner(gomock.NewController(t))
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{"repo", "view", "github.com/example/feedback", "--json", "url"}).
				Return([]byte(`{"url":"https://github.com/example/feedback"}`), nil)

			got, err := Connect(t.Context(), func(args ...string) (string, error) {
				assert.Equal(t, []string{"config", "--local", "--get-all", "remote.origin.url"}, args)

				return "git@github.com:example/feedback.git\n", nil
			}, runner, "/clone")

			require.NoError(t, err)
			assert.Equal(t, GitHub{
				runner: runner, dir: "/clone", host: "github.com", slug: "example/feedback", url: "https://github.com/example/feedback",
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("originから宛先を決められなければ、ghを呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Connect(t.Context(), func(...string) (string, error) {
				return "git@github-work:example/feedback.git", nil
			}, mock_exec.NewMockRunner(gomock.NewController(t)), "/clone")

			require.ErrorContains(t, err, "SSH の別名")
		})
	})
}

func TestGitHub_Feedback(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルで絞り、閉じたものも含めて全ページを求める", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"api",
				"--hostname",
				"github.com",
				"--paginate",
				"--slurp",
				"repos/example/feedback/issues?state=all&labels=feedback&sort=created&direction=asc&per_page=100",
			}).Return([]byte(pagesJSON(t, []row{newRow(1)})), nil)

			got, err := github.Feedback(t.Context())

			require.NoError(t, err)
			assert.Equal(t, []int{1}, numbersOf(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.Feedback(t.Context())

			require.ErrorIs(t, err, errGH)
		})
	})
}

func TestGitHub_Integrations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルで絞り、閉じたものも含めて全ページを求める", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"api",
				"--hostname",
				"github.com",
				"--paginate",
				"--slurp",
				"repos/example/feedback/issues?state=all&labels=feedback-integration&per_page=100",
			}).Return([]byte(pagesJSON(t, []row{newRow(1)})), nil)

			got, err := github.Integrations(t.Context())

			require.NoError(t, err)
			assert.Equal(t, []int{1}, numbersOf(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.Integrations(t.Context())

			require.ErrorIs(t, err, errGH)
		})
	})
}

func TestGitHub_WorkerObservations(t *testing.T) {
	t.Parallel()
	github, runner := newGitHub(t)
	runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
		"api", "--hostname", "github.com", "--paginate", "--slurp",
		"repos/example/feedback/issues?state=open&labels=feedback-worker-observations&per_page=100",
	}).Return([]byte("[[]]"), nil)

	got, err := github.WorkerObservations(t.Context())
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestGitHub_PullRequests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号から時刻を引けるようにする", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"api", "--hostname", "github.com", "--paginate",
				"--jq", ".[] | {number, created_at, merged_at}", "repos/example/feedback/pulls?state=all&per_page=100",
			}).Return([]byte(`{"number":11,"created_at":"1970-01-01T00:01:40Z","merged_at":"1970-01-01T01:01:40Z"}
{"number":12,"created_at":"1970-01-01T00:01:40Z","merged_at":null}`), nil)

			got, err := github.PullRequests(t.Context())

			require.NoError(t, err)
			assert.Equal(t, map[int]PullRequest{11: {CreatedAt: 100, MergedAt: new(int64(3700))}, 12: {CreatedAt: 100}}, got)
		})

		t.Run("PRが無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(""), nil)

			got, err := github.PullRequests(t.Context())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.PullRequests(t.Context())

			require.ErrorIs(t, err, errGH)
		})

		t.Run("壊れた行があれば失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`{"number":11,`), nil)

			_, err := github.PullRequests(t.Context())

			require.ErrorIs(t, err, errPullRequest)
		})

		t.Run("作成時刻が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"number":11,"created_at":null,"merged_at":null}`), nil)

			_, err := github.PullRequests(t.Context())

			require.ErrorIs(t, err, errPullRequest)
		})
	})
}

func TestGitHub_issues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのページをつなぎ、PRを除く", func(t *testing.T) {
			t.Parallel()

			pull := newRow(3)
			pull["pull_request"] = map[string]any{}

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(pagesJSON(t, []row{newRow(1), newRow(2)}, []row{pull, newRow(4)})), nil)

			got, err := github.issues(t.Context(), "labels=feedback")

			require.NoError(t, err)
			assert.Equal(t, []int{1, 2, 4}, numbersOf(got))
		})

		t.Run("ページの間で重なったIssueは、位置を変えずに後のものを残す", func(t *testing.T) {
			t.Parallel()

			later := newRow(1)
			later["title"] = "後の件名"

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(pagesJSON(t, []row{newRow(1), newRow(2)}, []row{later})), nil)

			got, err := github.issues(t.Context(), "labels=feedback")

			require.NoError(t, err)
			require.Equal(t, []int{1, 2}, numbersOf(got))
			assert.Equal(t, "後の件名", got[0].Title)
		})

		t.Run("本文と理由がnullなら空文字にする", func(t *testing.T) {
			t.Parallel()

			bare := newRow(1)
			bare["body"], bare["state_reason"], bare["closed_at"] = nil, nil, nil

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(pagesJSON(t, []row{bare})), nil)

			got, err := github.issues(t.Context(), "labels=feedback")

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Empty(t, got[0].Body)
			assert.Empty(t, got[0].StateReason)
			assert.Nil(t, got[0].ClosedAt)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中のページで失敗したら、読めた分を返さない", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(pagesJSON(t, []row{newRow(1)})), errGH)

			got, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errGH)
			assert.Nil(t, got)
		})

		t.Run("途中で切れたJSONは失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`[[{"number":1,`), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("空の答えは失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(""), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("一覧でなく誤りの答えなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"message":"Not Found"}`), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("ページの一覧がnullなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("null"), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("ページがnullなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte("[null]"), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("ページに分かれていなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`[{"number":1}]`), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("番号の無いIssueがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`[[{"created_at":"2026-01-01T00:00:00Z"}]]`), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})

		t.Run("作成時刻の無いIssueがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`[[{"number":1}]]`), nil)

			_, err := github.issues(t.Context(), "labels=feedback")

			require.ErrorIs(t, err, errIssueList)
		})
	})
}

func Test_parseRows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PRも含めて、すべてのページの行を順に返す", func(t *testing.T) {
			t.Parallel()

			pull := newRow(3)
			pull["pull_request"] = map[string]any{}

			got, err := parseRows(pagesJSON(t, []row{newRow(1), pull}, []row{newRow(1)}))

			require.NoError(t, err)
			assert.Equal(t, []int{1, 3, 1}, numbersOf(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の無いPRの行も失敗とする", func(t *testing.T) {
			t.Parallel()

			pull := newRow(0)
			pull["pull_request"] = map[string]any{}

			_, err := parseRows(pagesJSON(t, []row{newRow(1), pull}))

			require.ErrorIs(t, err, errIssueList)
		})
	})
}

func TestGitHub_create(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類をラベルに付けて作り、番号を返す", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{
				"issue", "create", "--repo", "github.com/example/feedback", "--title", "件名", "--body", "本文",
				"--label", "feedback-integration", "--label", "feedback/skill", "--label", "feedback/ci",
			}).Return([]byte("https://github.com/example/feedback/issues/900\n"), nil)

			got, err := github.create(t.Context(), "件名", "本文", []issue.Kind{issue.KindSkill, issue.KindCI})

			require.NoError(t, err)
			assert.Equal(t, 900, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.create(t.Context(), "件名", "本文", nil)

			require.ErrorIs(t, err, errGH)
		})

		t.Run("別のリポジトリのURLなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte("https://github.com/example/other/issues/900"), nil)

			_, err := github.create(t.Context(), "件名", "本文", nil)

			require.ErrorIs(t, err, errCreatedURL)
		})

		t.Run("URLに番号が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte("https://github.com/example/feedback/issues/x"), nil)

			_, err := github.create(t.Context(), "件名", "本文", nil)

			require.ErrorIs(t, err, errCreatedURL)
		})

		t.Run("番号が正でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte("https://github.com/example/feedback/issues/0"), nil)

			_, err := github.create(t.Context(), "件名", "本文", nil)

			require.ErrorIs(t, err, errCreatedURL)
		})
	})
}

func TestGitHub_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じたかどうかとコメントを返す", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(t.Context(), "/clone", nil, "gh", []string{"issue", "view", "--repo", "github.com/example/feedback", "7", "--json", "state,comments"}).
				Return([]byte(`{"state":"CLOSED","comments":[{"body":"a"},{"body":"b"}]}`), nil)

			got, err := github.read(t.Context(), 7)

			require.NoError(t, err)
			assert.Equal(t, remoteSource{closed: true, comments: []string{"a", "b"}}, got)
		})

		t.Run("開いているIssueは閉じていないとする", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"state":"OPEN","comments":[]}`), nil)

			got, err := github.read(t.Context(), 7)

			require.NoError(t, err)
			assert.Equal(t, remoteSource{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errGH)
		})

		t.Run("壊れたJSONなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`{`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})

		t.Run("状態が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`{}`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})

		t.Run("知らない状態なら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"state":"MERGED","comments":[]}`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})

		t.Run("コメントの一覧が無ければ、コメントが無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(`{"state":"OPEN"}`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})

		t.Run("コメントの一覧がnullなら失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"state":"OPEN","comments":null}`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})

		t.Run("本文の無いコメントがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]byte(`{"state":"OPEN","comments":[{}]}`), nil)

			_, err := github.read(t.Context(), 7)

			require.ErrorIs(t, err, errSource)
		})
	})
}

func TestGitHub_comment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元Issueにコメントを付ける", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(t.Context(), "/clone", nil, "gh", []string{"issue", "comment", "--repo", "github.com/example/feedback", "7", "--body", "本文"}).
				Return(nil, nil)

			require.NoError(t, github.comment(t.Context(), 7, "本文"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("付けられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			err := github.comment(t.Context(), 7, "本文")

			require.ErrorIs(t, err, errGH)
		})
	})
}

func TestGitHub_close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("着地と区別できる理由で閉じる", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(t.Context(), "/clone", nil, "gh", []string{"issue", "close", "--repo", "github.com/example/feedback", "7", "--reason", "duplicate"}).
				Return(nil, nil)

			require.NoError(t, github.close(t.Context(), 7))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			err := github.close(t.Context(), 7)

			require.ErrorIs(t, err, errGH)
		})
	})
}

func TestGitHub_api(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホストを明示し、すべてのページを求める", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(t.Context(), "/clone", nil, "gh", []string{"api", "--hostname", "github.com", "--paginate", "x"}).
				Return([]byte("答え"), nil)

			got, err := github.api(t.Context(), "x")

			require.NoError(t, err)
			assert.Equal(t, "答え", got)
		})
	})
}

func TestGitHub_issue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリを明示する", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().
				Output(t.Context(), "/clone", nil, "gh", []string{"issue", "view", "--repo", "github.com/example/feedback", "7"}).
				Return([]byte("答え"), nil)

			got, err := github.issue(t.Context(), "view", "7")

			require.NoError(t, err)
			assert.Equal(t, "答え", got)
		})
	})
}

func TestGitHub_gh(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どの呼び出しが失敗したかを、本文を含めずに示す", func(t *testing.T) {
			t.Parallel()

			github, runner := newGitHub(t)
			runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errGH)

			_, err := github.gh(t.Context(), []string{"issue", "comment", "--body", "本文"})

			require.ErrorIs(t, err, errGH)
			assert.Contains(t, err.Error(), "gh issue ")
			assert.NotContains(t, err.Error(), "本文")
		})
	})
}

func TestIssue_kinds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ラベルから分類を取り出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []issue.Kind{issue.KindSkill}, issueOf(t, newRow(1, "feedback", "feedback/skill")).kinds())
		})
	})
}

func Test_epoch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("epoch秒にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(int64(100)), epoch(new(time.Unix(100, 0))))
		})

		t.Run("時刻が無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, epoch(nil))
		})
	})
}

func newRow(number int, labels ...string) row {
	names := make([]row, 0, len(labels))
	for _, label := range labels {
		names = append(names, row{"name": label})
	}

	return row{
		"number": number, "title": "feedback", "body": "", "state": "open", "state_reason": nil,
		"created_at": "2026-01-01T00:00:00Z", "closed_at": nil, "labels": names,
	}
}

func pagesJSON(t *testing.T, pages ...[]row) string {
	t.Helper()

	out, err := json.Marshal(pages)
	require.NoError(t, err)

	return string(out)
}

func issueOf(t *testing.T, r row) Issue {
	t.Helper()

	raw, err := json.Marshal(r)
	require.NoError(t, err)

	var out Issue
	require.NoError(t, json.Unmarshal(raw, &out))

	return out
}

func numbersOf(issues []Issue) []int {
	numbers := make([]int, 0, len(issues))
	for _, item := range issues {
		numbers = append(numbers, item.Number)
	}

	return numbers
}

func newGitHub(t *testing.T) (GitHub, *mock_exec.MockRunner) {
	t.Helper()

	runner := mock_exec.NewMockRunner(gomock.NewController(t))

	return GitHub{
		runner: runner, dir: "/clone", host: "github.com", slug: "example/feedback", url: "https://github.com/example/feedback",
	}, runner
}
