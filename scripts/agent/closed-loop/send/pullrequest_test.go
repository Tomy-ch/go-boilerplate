package send

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/origin"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

var errCommand = xerrors.New("exit status 1")

func Test_attribute(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業中に開いていた、同じリポジトリの同じブランチのPRに決める", func(t *testing.T) {
			t.Parallel()

			number, state := attribute(worked(), 200, answering(t, pulls(
				pullRow(7, 160, 0), with(pullRow(8, 160, 0), "isCrossRepository", true), with(pullRow(9, 160, 0), "headRefName", "feature/b"),
				pullRow(10, 10, 149),
			)))

			assert.Equal(t, new(7), number)
			assert.Empty(t, state)
		})

		t.Run("窓が閉じた後のPRは、窓のコミットを含めば結び付ける", func(t *testing.T) {
			t.Parallel()

			number, _ := attribute(worked(), 200, answering(t, pulls(pullRow(7, 250, 0)), row{"commits": []row{{"oid": sha}}}))
			assert.Equal(t, new(7), number)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブランチか作業の打刻が無ければ、問い合わせずに無いとする", func(t *testing.T) {
			t.Parallel()

			unbranched, unstarted, late := worked(), worked(), worked()
			unbranched.Branch = ""
			unstarted.Marks = map[string][]int64{window.Opened: {100}, window.Closed: {200}}
			late.Marks = map[string][]int64{"implStartedAt": {201}}

			assert.Equal(t, issue.Missing, attributed(t, unbranched))
			assert.Equal(t, issue.Missing, attributed(t, unstarted))
			assert.Equal(t, issue.Missing, attributed(t, late))
		})

		t.Run("当てはまるPRが2つあれば決めない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.Ambiguous, attributed(t, worked(), pulls(pullRow(7, 160, 0), pullRow(9, 160, 190))))
		})

		t.Run("当てはまるPRが無ければ、無いとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.Missing, attributed(t, worked(), pulls()))
		})

		t.Run("一覧を得られなければ、無いとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, issue.Missing, attributed(t, worked(), nil))
		})

		t.Run("後のPRのコミットが窓のものでないか、確かめられなければ結び付けない", func(t *testing.T) {
			t.Parallel()

			later := pulls(pullRow(7, 250, 0))

			assert.Equal(t, issue.Missing, attributed(t, worked(), later, row{"commits": []row{{"oid": "other"}}}))
			assert.Equal(t, issue.Missing, attributed(t, worked(), later, nil))
		})
	})
}

func Test_pullRequest_belongs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業の間に開いていたPRは、コミットを調べずに窓のものとする", func(t *testing.T) {
			t.Parallel()

			p := pullRequest{number: 7, createdAt: time.Unix(50, 0), closedAt: new(time.Unix(100, 0))}

			got, err := p.belongs(time.Unix(100, 0), time.Unix(200, 0), []string{sha}, answering(t))

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("作業の前に閉じたPRは、窓のものとしない", func(t *testing.T) {
			t.Parallel()

			p := pullRequest{number: 7, createdAt: time.Unix(50, 0), closedAt: new(time.Unix(99, 0))}

			got, err := p.belongs(time.Unix(100, 0), time.Unix(200, 0), []string{sha}, answering(t))

			require.NoError(t, err)
			assert.False(t, got)
		})

		t.Run("閉じた後に作られたPRは、窓のコミットを含めば窓のものとする", func(t *testing.T) {
			t.Parallel()

			p := pullRequest{number: 7, createdAt: time.Unix(201, 0)}

			got, err := p.belongs(time.Unix(100, 0), time.Unix(200, 0), []string{sha}, answering(t, row{"commits": []row{{"oid": sha}}}))

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("閉じた後に作られたPRは、窓のコミットを含まなければ窓のものとしない", func(t *testing.T) {
			t.Parallel()

			p := pullRequest{number: 7, createdAt: time.Unix(201, 0)}

			got, err := p.belongs(time.Unix(100, 0), time.Unix(200, 0), []string{sha}, answering(t, row{"commits": []row{{"oid": "other"}}}))

			require.NoError(t, err)
			assert.False(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コミットを照会できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			p := pullRequest{number: 7, createdAt: time.Unix(201, 0)}

			got, err := p.belongs(time.Unix(100, 0), time.Unix(200, 0), []string{sha}, answering(t, nil))

			require.ErrorIs(t, err, errCommand)
			assert.False(t, got)
		})
	})
}

func Test_workStarted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開始と終了を除いた、最も早い打刻を返す", func(t *testing.T) {
			t.Parallel()

			at, ok := workStarted(window.Window{Marks: map[string][]int64{
				window.Opened: {1}, "commitAt": {150, 170}, "implStartedAt": {160}, window.Closed: {2},
			}})

			assert.True(t, ok)
			assert.Equal(t, int64(150), at)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの打刻が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := workStarted(window.Window{Marks: map[string][]int64{window.Opened: {1}, window.Closed: {2}}})
			assert.False(t, ok)
		})
	})
}

func Test_pullRequests(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブランチを指定して、開いているPRも閉じたPRも読む", func(t *testing.T) {
			t.Parallel()

			var asked []string

			got, err := pullRequests("-a", func(args ...string) (string, error) {
				asked = args

				return `[{"number":7,"headRefName":"-a","isCrossRepository":false,"createdAt":"1970-01-01T00:01:00Z","closedAt":"1970-01-01T00:02:00Z"}]`, nil
			})

			require.NoError(t, err)
			assert.Equal(t, []pullRequest{{number: 7, createdAt: time.Unix(60, 0).UTC(), closedAt: new(time.Unix(120, 0).UTC())}}, got)
			assert.Equal(t, "pr list --head=-a --state all --limit 100 --json number,headRefName,isCrossRepository,createdAt,closedAt",
				strings.Join(asked, " "))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限に達した一覧は失敗とする", func(t *testing.T) {
			t.Parallel()

			rows := make([]row, pullRequestLimit)
			for i := range rows {
				rows[i] = pullRow(i+1, 160, 0)
			}

			require.ErrorIs(t, listError(t, rows...), errTooMany)
		})

		t.Run("一覧がnullなら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequests("a", func(...string) (string, error) { return "null", nil })
			require.ErrorIs(t, err, errPullRequests)
		})

		t.Run("閉じた時刻の欄が無ければ、開いているとみなさずに失敗する", func(t *testing.T) {
			t.Parallel()

			broken := pullRow(7, 160, 0)
			delete(broken, "closedAt")

			require.ErrorIs(t, listError(t, broken), errPullRequests)
		})

		t.Run("必要な欄が無いか、値が正しくなければ失敗する", func(t *testing.T) {
			t.Parallel()

			for _, broken := range []row{
				{},
				with(pullRow(7, 160, 0), "headRefName", 1), with(pullRow(7, 160, 0), "isCrossRepository", nil),
				with(pullRow(7, 160, 0), "number", "7"), pullRow(-1, 160, 0), with(pullRow(7, 160, 0), "number", 3.3),
				with(pullRow(7, 160, 0), "createdAt", "不明"), with(pullRow(7, 160, 0), "createdAt", nil),
				with(pullRow(7, 160, 0), "closedAt", "不明"), pullRow(7, 160, 140),
			} {
				require.ErrorIs(t, listError(t, broken), errPullRequests)
			}
		})

		t.Run("問い合わせに失敗すれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequests("a", answering(t, nil))
			require.ErrorIs(t, err, errCommand)
		})
	})
}

func Test_pullRequestRow_pullRequest(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いたPRのclosedAtはnilにする", func(t *testing.T) {
			t.Parallel()

			got, err := pullRequestRow{Number: 7, CreatedAt: new(time.Unix(50, 0)), ClosedAt: []byte("null")}.pullRequest()

			require.NoError(t, err)
			assert.Equal(t, pullRequest{number: 7, createdAt: time.Unix(50, 0)}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequestRow{CreatedAt: new(time.Unix(50, 0)), ClosedAt: []byte("null")}.pullRequest()

			require.ErrorIs(t, err, errPullRequests)
		})

		t.Run("作成時刻が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequestRow{Number: 7, ClosedAt: []byte("null")}.pullRequest()

			require.ErrorIs(t, err, errPullRequests)
		})

		t.Run("終了時刻の欄が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequestRow{Number: 7, CreatedAt: new(time.Unix(50, 0))}.pullRequest()

			require.ErrorIs(t, err, errPullRequests)
		})

		t.Run("作成より前に閉じていれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := pullRequestRow{Number: 7, CreatedAt: new(time.Unix(50, 0)), ClosedAt: []byte(`"1970-01-01T00:00:49Z"`)}.pullRequest()

			require.ErrorIs(t, err, errPullRequests)
		})
	})
}

func Test_includesAny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PRのコミットに窓のコミットがあれば真を返す", func(t *testing.T) {
			t.Parallel()

			got, err := includesAny(7, []string{"other", sha}, answering(t, row{"commits": []row{{}, {"oid": sha}}}))

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("読めないコミットが混ざっていても、窓のコミットがあれば真を返す", func(t *testing.T) {
			t.Parallel()

			mixed := row{"commits": []any{nil, row{}, row{"oid": 7}, "x", row{"oid": "other"}, row{"oid": sha}}}

			got, err := includesAny(7, []string{sha}, answering(t, mixed))

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			got, err := includesAny(7, []string{"other"}, answering(t, row{"commits": []row{{"oid": sha}}}))

			require.NoError(t, err)
			assert.False(t, got)
		})

		t.Run("窓のコミットが無ければ、問い合わせずに偽を返す", func(t *testing.T) {
			t.Parallel()

			got, err := includesAny(7, nil, answering(t))

			require.NoError(t, err)
			assert.False(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせに失敗すれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := includesAny(7, []string{sha}, answering(t, nil))
			require.ErrorIs(t, err, errCommand)
		})

		t.Run("答えの形が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := includesAny(7, []string{sha}, answering(t, row{"commits": "不明"}))
			require.ErrorIs(t, err, errPullRequests)
		})
	})
}

// worked は、150 に作業を始めて 200 に閉じた窓です。
func worked() window.Window {
	return window.Window{
		ID: "w1", Branch: "feature/a", WorkCommits: []string{sha},
		Marks: map[string][]int64{window.Opened: {100}, "implStartedAt": {150}, window.Closed: {200}},
	}
}

// pullRow は、PR の一覧の 1 件です。closedAt が 0 なら開いています。
func pullRow(number int, createdAt, closedAt int64) row {
	r := row{"number": number, "headRefName": "feature/a", "isCrossRepository": false, "createdAt": stamp(createdAt), "closedAt": nil}
	if closedAt != 0 {
		r["closedAt"] = stamp(closedAt)
	}

	return r
}

func with(r row, name string, value any) row {
	r[name] = value

	return r
}

func pulls(rows ...row) []row { return append([]row{}, rows...) }

func stamp(at int64) string { return time.Unix(at, 0).UTC().Format(time.RFC3339) }

// answering は、answers を順に JSON で返します。nil の番では失敗し、answers より多く呼ばれればテストを失敗させます。
func answering(t *testing.T, answers ...any) origin.Command {
	t.Helper()

	return func(args ...string) (string, error) {
		if len(answers) == 0 {
			assert.Fail(t, "余分な問い合わせ", args)

			return "", errCommand
		}

		answer := answers[0]
		answers = answers[1:]

		if answer == nil {
			return "", errCommand
		}

		out, err := json.Marshal(answer)

		return string(out), err
	}
}

// attributed は、answers を順に返す GitHub で、PR を決められなかった理由です。
func attributed(t *testing.T, w window.Window, answers ...any) issue.Attribution {
	t.Helper()

	number, state := attribute(w, 200, answering(t, answers...))
	assert.Nil(t, number)

	return state
}

func listError(t *testing.T, rows ...row) error {
	t.Helper()

	_, err := pullRequests("feature/a", answering(t, rows))

	return err
}
