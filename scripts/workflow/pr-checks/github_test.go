package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRepository = "owner/repo"
	testToken      = "test-token"

	errFakeNetwork checkError = "fake network failed"
)

var testStart = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// fakeClock は、待った分だけ時刻が進む時計です。
type fakeClock struct {
	current time.Time
	slept   []time.Duration
}

type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, errFakeNetwork }

func (f *fakeClock) clock() clock {
	return clock{
		now: func() time.Time { return f.current },
		sleep: func(d time.Duration) {
			f.current = f.current.Add(d)
			f.slept = append(f.slept, d)
		},
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc) (*client, *fakeClock) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	fake := &fakeClock{current: testStart}
	return &client{
		http: server.Client(), clock: fake.clock(), deadline: testStart.Add(completionLimit),
		apiURL: server.URL, graphqlURL: server.URL + "/graphql", repository: testRepository, token: testToken,
	}, fake
}

func writeJSON(w http.ResponseWriter, value any) {
	if err := json.NewEncoder(w).Encode(value); err != nil {
		panic(err)
	}
}

func pagedRuns(total int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil {
			panic(err)
		}
		runs := []workflowRun{}
		for i := (page - 1) * pageSize; i < min(page*pageSize, total); i++ {
			run := passed("a.yaml")
			run.ID = int64(i + 1)
			runs = append(runs, run)
		}
		writeJSON(w, map[string]any{"total_count": total, "workflow_runs": runs})
	}
}

func Test_client_workflowRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PR のイベントと head で絞って問い合わせる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/repos/owner/repo/actions/runs", r.URL.Path)
				assert.Equal(t, "pull_request", r.URL.Query().Get("event"))
				assert.Equal(t, headSHA, r.URL.Query().Get("head_sha"))
				assert.Equal(t, "Bearer "+testToken, r.Header.Get("Authorization"))
				pagedRuns(1)(w, r)
			})
			got, err := c.workflowRuns(t.Context(), headSHA)
			require.NoError(t, err)
			assert.Len(t, got, 1)
		})
	})
}

func Test_client_dispatchedRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手動の run を head で絞って問い合わせる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "workflow_dispatch", r.URL.Query().Get("event"))
				assert.Equal(t, headSHA, r.URL.Query().Get("head_sha"))
				pagedRuns(1)(w, r)
			})
			got, err := c.dispatchedRuns(t.Context(), headSHA)
			require.NoError(t, err)
			assert.Len(t, got, 1)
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

		t.Run("GitHub が返す項目名で読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pullsHandler(`{"total_count":1,"workflow_runs":[{"id":11,"run_number":3,"run_attempt":2,
				"display_title":"pr=7 base=release/v1.0.0 action=opened","path":".github/workflows/go.yaml","status":"completed","conclusion":"success",
				"html_url":"https://example.com/go.yaml","head_branch":"feature",
				"created_at":"2026-01-01T00:00:00Z","head_repository":{"id":42}}]}`))
			want := passed("go.yaml")
			want.ID = 11
			got, err := c.settledRuns(t.Context(), "push", headSHA)
			require.NoError(t, err)
			assert.Equal(t, []workflowRun{want}, got)
		})

		t.Run("1 ページちょうどの件数を取りこぼさない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pagedRuns(pageSize))
			got, err := c.settledRuns(t.Context(), "push", headSHA)
			require.NoError(t, err)
			assert.Len(t, got, pageSize)
		})

		t.Run("ページの間に run がずれて重なれば読み直す", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, fake := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 2 {
					repeated := passed("a.yaml")
					repeated.ID = pageSize
					writeJSON(w, map[string]any{"total_count": pageSize + 1, "workflow_runs": []workflowRun{repeated}})
					return
				}
				pagedRuns(pageSize+1)(w, r)
			})
			got, err := c.settledRuns(t.Context(), "push", headSHA)
			require.NoError(t, err)
			assert.Len(t, got, pageSize+1)
			assert.Equal(t, []time.Duration{retryDelay}, fake.slept)
		})

		t.Run("2 ページ目まで読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pagedRuns(pageSize+1))
			got, err := c.settledRuns(t.Context(), "push", headSHA)
			require.NoError(t, err)
			require.Len(t, got, pageSize+1)
			assert.Equal(t, int64(pageSize+1), got[pageSize].ID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得の失敗を空の一覧と扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			})
			_, err := c.settledRuns(t.Context(), "push", headSHA)
			require.ErrorIs(t, err, errAPI)
		})

		t.Run("読み直しても一覧がそろわなければ落ちる", func(t *testing.T) {
			t.Parallel()
			c, fake := newTestClient(t, pullsHandler(`{"total_count":1,"workflow_runs":[]}`))
			_, err := c.settledRuns(t.Context(), "push", headSHA)
			require.ErrorIs(t, err, errRunList)
			assert.Equal(t, []time.Duration{retryDelay, retryDelay}, fake.slept)
		})

		t.Run("読み直しを待つと期限を過ぎるなら落ちる", func(t *testing.T) {
			t.Parallel()
			c, fake := newTestClient(t, pullsHandler(`{"total_count":1,"workflow_runs":[]}`))
			c.deadline = testStart.Add(retryDelay - time.Second)
			_, err := c.settledRuns(t.Context(), "push", headSHA)
			require.ErrorIs(t, err, errRateLimit)
			assert.Empty(t, fake.slept)
		})
	})
}

func Test_client_listRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めた run と GitHub の言う総数を返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pullsHandler(`{"total_count":5,"workflow_runs":[{"id":11}]}`))
			runs, total, err := c.listRuns(t.Context(), "pull_request", headSHA)
			require.NoError(t, err)
			assert.Len(t, runs, 1)
			assert.Equal(t, 5, total)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 ページ目の失敗を途中までの一覧と扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") == "2" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				pagedRuns(pageSize+1)(w, r)
			})
			_, _, err := c.listRuns(t.Context(), "pull_request", headSHA)
			require.ErrorIs(t, err, errAPI)
		})
	})
}

func Test_inspectRuns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("総数と合い重複も無い", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, inspectRuns([]workflowRun{passed("a.yaml"), passed("b.yaml")}, 2))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("総数より少ない", func(t *testing.T) {
			t.Parallel()
			err := inspectRuns([]workflowRun{passed("a.yaml")}, 2)
			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "総数 2、読めた件数 1")
		})

		t.Run("総数は合うが同じ run が重なっている", func(t *testing.T) {
			t.Parallel()
			err := inspectRuns([]workflowRun{passed("a.yaml"), passed("a.yaml")}, 2)
			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "重複")
		})

		t.Run("ID が無い", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			run.ID = 0
			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("path が無い", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			run.Path = ""
			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("status が無い", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			run.Status = ""
			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("作成時刻が無い", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			run.CreatedAt = time.Time{}
			require.ErrorIs(t, inspectRuns([]workflowRun{run}, 1), errRunList)
		})

		t.Run("総数より多い", func(t *testing.T) {
			t.Parallel()
			err := inspectRuns([]workflowRun{passed("a.yaml"), passed("b.yaml")}, 1)
			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "総数 1、読めた件数 2")
		})
	})
}

func Test_client_jobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定した attempt のジョブと step を読む", func(t *testing.T) {
			t.Parallel()
			run := passed("a.yaml")
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/repos/owner/repo/actions/runs/"+strconv.FormatInt(run.ID, 10)+"/attempts/2/jobs", r.URL.Path)
				pullsHandler(`{"jobs":[{"name":"test","conclusion":"failure",
					"steps":[{"name":"run","conclusion":"failure"}]}]}`)(w, r)
			})
			got, err := c.jobs(t.Context(), run)
			require.NoError(t, err)
			assert.Equal(t, []workflowJob{{
				Name: "test", Conclusion: "failure", Steps: []workflowStep{{Name: "run", Conclusion: "failure"}},
			}}, got)
		})

		t.Run("2 ページ目まで読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				count := pageSize
				if r.URL.Query().Get("page") == "2" {
					count = 1
				}
				writeJSON(w, map[string]any{"jobs": make([]workflowJob, count)})
			})
			got, err := c.jobs(t.Context(), passed("a.yaml"))
			require.NoError(t, err)
			assert.Len(t, got, pageSize+1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得の失敗を空の一覧と扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			})
			_, err := c.jobs(t.Context(), passed("a.yaml"))
			require.ErrorIs(t, err, errAPI)
		})
	})
}

func pullsHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }
}

func Test_client_pullRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手動と自動の base の変更をどちらも読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				var sent struct {
					Query     string         `json:"query"`
					Variables map[string]any `json:"variables"`
				}
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					panic(err)
				}
				assert.Contains(t, sent.Query, "[BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT]")
				assert.Contains(t, sent.Query, "on BaseRefChangedEvent { createdAt from: previousRefName to: currentRefName }")
				assert.Contains(t, sent.Query, "on AutomaticBaseChangeSucceededEvent { createdAt from: oldBase to: newBase }")
				assert.Equal(t, map[string]any{"owner": "owner", "name": "repo", "number": 7.0}, sent.Variables)
				_, _ = fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"headRefOid":"`+headSHA+`",
					"createdAt":"2026-01-01T00:00:00Z","timelineItems":{"nodes":[
					{"createdAt":"2026-01-01T00:01:00Z","from":"a","to":"b"},
					{"createdAt":"2026-01-01T00:02:00Z","from":"b","to":"c"}
					]}}}}}`)
			})
			got, err := c.pullRequest(t.Context(), "owner", "repo", 7)
			require.NoError(t, err)
			assert.Equal(t, headSHA, got.HeadSHA)
			assert.Equal(t, testStart, got.CreatedAt)
			assert.Equal(t, []baseChange{
				{CreatedAt: testStart.Add(time.Minute), From: "a", To: "b"},
				{CreatedAt: testStart.Add(2 * time.Minute), From: "b", To: "c"},
			}, got.Timeline.Changes)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("200 で返るエラーを見落とさない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pullsHandler(`{"errors":[{"message":"rate limited"}]}`))
			_, err := c.pullRequest(t.Context(), "owner", "repo", 7)
			require.ErrorIs(t, err, errAPI)
			require.ErrorContains(t, err, "rate limited")
		})

		t.Run("PR が無い", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pullsHandler(`{"data":{"repository":{"pullRequest":null}}}`))
			_, err := c.pullRequest(t.Context(), "owner", "repo", 7)
			require.ErrorIs(t, err, errAPI)
		})

		t.Run("時刻を読めない base の変更を見落とさない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, pullsHandler(`{"data":{"repository":{"pullRequest":{"headRefOid":"`+headSHA+`",
				"createdAt":"2026-01-01T00:00:00Z","timelineItems":{"nodes":[{}]}}}}}`))
			_, err := c.pullRequest(t.Context(), "owner", "repo", 7)
			require.ErrorIs(t, err, errAPI)
			require.ErrorContains(t, err, "base の変更の時刻がありません")
		})

		t.Run("取得に失敗する", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			})
			_, err := c.pullRequest(t.Context(), "owner", "repo", 7)
			require.ErrorIs(t, err, errAPI)
		})
	})
}

func failFirst(failures, status int, calls *int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		*calls++
		if *calls <= failures {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, map[string]int{"value": 1})
	}
}

func Test_client_call(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一時的な失敗は間を空けてやり直す", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, fake := newTestClient(t, failFirst(maxAttempts-1, http.StatusBadGateway, &calls))
			var got map[string]int
			require.NoError(t, c.call(t.Context(), http.MethodGet, c.apiURL, nil, &got))
			assert.Equal(t, 1, got["value"])
			assert.Equal(t, []time.Duration{retryDelay, retryDelay}, fake.slept)
		})

		t.Run("成功した応答が求める待ち時間も守る", func(t *testing.T) {
			t.Parallel()
			c, fake := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "5")
				writeJSON(w, map[string]int{"value": 1})
			})
			require.NoError(t, c.call(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{}))
			assert.Equal(t, []time.Duration{5 * time.Second}, fake.slept)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた回数で諦める", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, _ := newTestClient(t, failFirst(maxAttempts, http.StatusBadGateway, &calls))
			err := c.call(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
			assert.Equal(t, maxAttempts, calls)
		})

		t.Run("やり直しても変わらない失敗は 1 回で返す", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, _ := newTestClient(t, failFirst(1, http.StatusNotFound, &calls))
			err := c.call(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
			assert.Equal(t, 1, calls)
		})

		t.Run("待つと期限を過ぎるならやり直さない", func(t *testing.T) {
			t.Parallel()
			calls := 0
			c, _ := newTestClient(t, failFirst(1, http.StatusBadGateway, &calls))
			c.deadline = testStart
			err := c.call(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errRateLimit)
			assert.Equal(t, 1, calls)
		})
	})
}

func Test_client_attempt(t *testing.T) {
	t.Parallel()

	respond := func(status int, body string, header map[string]string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for key, value := range header {
				w.Header().Set(key, value)
			}
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答を読み取り待ち時間を返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusOK, `{"value":1}`, map[string]string{"Retry-After": "3"}))
			var got map[string]int
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &got)
			require.NoError(t, err)
			assert.Equal(t, 3*time.Second, wait)
			assert.Equal(t, 1, got["value"])
		})

		t.Run("本文の無い成功を失敗と扱わない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusNoContent, "", nil))
			wait, err := c.attempt(t.Context(), http.MethodPost, c.apiURL, nil, nil)
			require.NoError(t, err)
			assert.Zero(t, wait)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文を求めた呼び出しは、本文の無い成功を受け入れない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusNoContent, "", nil))
			_, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
		})

		t.Run("Retry-After のある失敗はその時間を返す", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusForbidden, "", map[string]string{"Retry-After": "7"}))
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
			assert.Equal(t, 7*time.Second, wait)
		})

		t.Run("429 は既定の間隔でやり直せる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusTooManyRequests, "", nil))
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
			assert.Equal(t, retryDelay, wait)
		})

		t.Run("権限の失敗はやり直さない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusForbidden, "", nil))
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errAPI)
			assert.Negative(t, wait)
		})

		t.Run("JSON でない応答はやり直さない", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusOK, "<html>", nil))
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
			assert.Negative(t, wait)
		})

		t.Run("接続できないときはやり直せる", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, respond(http.StatusOK, "{}", nil))
			c.http = &http.Client{Transport: refusingTransport{}}
			wait, err := c.attempt(t.Context(), http.MethodGet, c.apiURL, nil, &struct{}{})
			require.ErrorIs(t, err, errFakeNetwork)
			assert.Equal(t, retryDelay, wait)
		})
	})
}

func Test_client_requiredWait(t *testing.T) {
	t.Parallel()

	reset := strconv.FormatInt(testStart.Add(time.Minute).Unix(), 10)
	c := &client{clock: (&fakeClock{current: testStart}).clock()}
	headers := func(remaining, resetAt string) http.Header {
		h := http.Header{}
		h.Set("X-Ratelimit-Remaining", remaining)
		h.Set("X-Ratelimit-Reset", resetAt)
		return h
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残りが下限ちょうどなら待たない", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, c.requiredWait(headers("100", reset)))
		})

		t.Run("残りが下限を切ると回復まで待つ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, time.Minute, c.requiredWait(headers("99", reset)))
		})

		t.Run("回復の時刻を過ぎていれば待たない", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, c.requiredWait(headers("0", strconv.FormatInt(testStart.Add(-time.Minute).Unix(), 10))))
		})

		t.Run("Retry-After を優先する", func(t *testing.T) {
			t.Parallel()
			h := headers("99", reset)
			h.Set("Retry-After", "5")
			assert.Equal(t, 5*time.Second, c.requiredWait(h))
		})

		t.Run("ヘッダーが無ければ待たない", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, c.requiredWait(http.Header{}))
		})

		t.Run("回復の時刻が読めなければ待たない", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, c.requiredWait(headers("0", "soon")))
		})
	})
}

func Test_client_pause(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限ちょうどまでは待つ", func(t *testing.T) {
			t.Parallel()
			fake := &fakeClock{current: testStart}
			c := &client{clock: fake.clock(), deadline: testStart.Add(time.Minute)}
			require.NoError(t, c.pause(time.Minute))
			assert.Equal(t, []time.Duration{time.Minute}, fake.slept)
		})

		t.Run("0 なら時計を動かさない", func(t *testing.T) {
			t.Parallel()
			fake := &fakeClock{current: testStart}
			c := &client{clock: fake.clock(), deadline: testStart.Add(-time.Minute)}
			require.NoError(t, c.pause(0))
			assert.Empty(t, fake.slept)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限を過ぎる待ちは待たずに落ちる", func(t *testing.T) {
			t.Parallel()
			fake := &fakeClock{current: testStart}
			c := &client{clock: fake.clock(), deadline: testStart.Add(time.Minute)}
			require.ErrorIs(t, c.pause(time.Minute+time.Second), errRateLimit)
			assert.Empty(t, fake.slept)
		})
	})
}

func Test_client_queryPullRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した問い合わせで、開き直しも読む", func(t *testing.T) {
			t.Parallel()
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				var sent struct {
					Query string `json:"query"`
				}
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					panic(err)
				}
				assert.Equal(t, pullRequestHistoryQuery, sent.Query)
				assert.Contains(t, sent.Query, "REOPENED_EVENT]")
				_, _ = fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"headRefOid":"`+headSHA+`",
					"createdAt":"2026-01-01T00:00:00Z","timelineItems":{"nodes":[{"createdAt":"2026-01-01T00:01:00Z"}]}}}}}`)
			})
			got, err := c.queryPullRequest(t.Context(), pullRequestHistoryQuery, "owner", "repo", testNumber)
			require.NoError(t, err)
			assert.Equal(t, []baseChange{{CreatedAt: testStart.Add(time.Minute)}}, got.Timeline.Changes)
		})
	})
}
