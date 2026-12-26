package send

import (
	"encoding/json"
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type row = map[string]any

func Test_parseCandidates(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ページをまたいで、窓のIDごとに集め、PRと窓のIDの無いIssueを除く", func(t *testing.T) {
			t.Parallel()

			got, err := parseCandidates(pagesOf(t, []row{feedbackRow(23, "w1")}, []row{
				feedbackRow(24, "w2"), {"number": 5, "pull_request": row{}}, {"number": 6, "title": "無関係", "body": nil, "labels": []row{}},
			}))

			require.NoError(t, err)
			assert.Equal(t, candidates{"w1": {{number: 23, observation: feedbackOf("w1")}}, "w2": {{number: 24, observation: feedbackOf("w2")}}}, got)
		})

		t.Run("空のページを、Issueが無いと読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseCandidates("[[]]")

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧の形でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			for _, output := range []string{"", "null", "[]", "[null]", "[{}]", "[[null]]", "[[{}]]", "[[]"} {
				_, err := parseCandidates(output)
				require.ErrorIs(t, err, errIssueList, output)
			}
		})

		t.Run("壊れたものがいくつもあれば、先に書かれたほうの理由で失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseCandidates(`[[{"number":1,"title":"t","body":"","labels":[null]}],null]`)

			require.ErrorIs(t, err, errIssueList)
			assert.ErrorContains(t, err, "ラベルが不正です")
		})

		t.Run("同じ番号が2度あれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseCandidates(pagesOf(t, []row{feedbackRow(23, "w1")}, []row{feedbackRow(23, "w1")}))
			require.ErrorIs(t, err, errIssueList)
		})
	})
}

func Test_candidates_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Issueを窓のIDごとに加え、番号を覚える", func(t *testing.T) {
			t.Parallel()

			c, seen := candidates{}, map[int]bool{}

			require.NoError(t, c.add(rawRow(t, feedbackRow(23, "w1")), seen))
			assert.Equal(t, candidates{"w1": {{number: 23, observation: feedbackOf("w1")}}}, c)
			assert.Equal(t, map[int]bool{23: true}, seen)
		})

		t.Run("PRは加えず、番号も覚えない", func(t *testing.T) {
			t.Parallel()

			c, seen := candidates{}, map[int]bool{}

			require.NoError(t, c.add(rawRow(t, row{"number": 5, "pull_request": row{}}), seen))
			assert.Empty(t, c)
			assert.Empty(t, seen)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("覚えた番号なら、加えずに失敗する", func(t *testing.T) {
			t.Parallel()

			c := candidates{}

			require.ErrorIs(t, c.add(rawRow(t, feedbackRow(23, "w1")), map[int]bool{23: true}), errIssueList)
			assert.Empty(t, c)
		})

		t.Run("読めない行なら失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, candidates{}.add(json.RawMessage(`{}`), map[int]bool{}), errIssueList)
		})
	})
}

func Test_parseListed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Issueの欄を読み、Feedback Issueのラベルを見分ける", func(t *testing.T) {
			t.Parallel()

			got, isIssue, err := parseListed(json.RawMessage(`{"number":23,"title":"t","body":"b","labels":[{"name":"other"},{"name":"feedback"}]}`))

			require.NoError(t, err)
			assert.True(t, isIssue)
			assert.Equal(t, listed{number: 23, title: "t", body: "b", feedback: true}, got)
		})

		t.Run("本文がnullなら空とし、別のラベルだけならFeedback Issueとしない", func(t *testing.T) {
			t.Parallel()

			got, _, err := parseListed(json.RawMessage(`{"number":23,"title":"t","body":null,"labels":[{"name":"other"}]}`))

			require.NoError(t, err)
			assert.Equal(t, listed{number: 23, title: "t"}, got)
		})

		t.Run("PRは、Issueでないと示す", func(t *testing.T) {
			t.Parallel()

			_, isIssue, err := parseListed(json.RawMessage(`{"number":23,"pull_request":{}}`))

			require.NoError(t, err)
			assert.False(t, isIssue)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欄の不足か型の違いがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{
				`{"number":0,"title":"t","body":"","labels":[]}`, `{"number":"1","title":"t","body":"","labels":[]}`,
				`{"number":1,"title":null,"body":"","labels":[]}`, `{"number":1,"title":"t","labels":[]}`,
				`{"number":1,"title":"t","body":0,"labels":[]}`, `{"number":1,"title":"t","body":"","labels":null}`,
				`{"number":1,"title":"t","body":"","labels":[null]}`, `{"number":1,"title":"t","body":"","labels":[{}]}`,
				`{"number":1,"title":"t","body":"","labels":[{"name":5}]}`,
			} {
				_, _, err := parseListed(json.RawMessage(content))
				require.ErrorIs(t, err, errIssueList, content)
			}
		})
	})
}

func Test_identify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改行がCRLFでも、送出が書いた観測を読み返す", func(t *testing.T) {
			t.Parallel()

			ids, observation := identify(listed{
				title: "改題", body: strings.ReplaceAll(feedbackOf("w1").Body(nil), "\n", "\r\n"), feedback: true,
			})

			assert.Equal(t, []string{"w1"}, ids)
			assert.Equal(t, feedbackOf("w1"), observation)
		})

		t.Run("件名がFeedback Issueのものなら、ラベルが無くても読み返す", func(t *testing.T) {
			t.Parallel()

			_, observation := identify(listed{title: feedbackOf("w1").Title(), body: feedbackOf("w1").Block()})
			assert.Equal(t, feedbackOf("w1"), observation)
		})

		t.Run("窓のIDがどこにも無ければ、何も返さない", func(t *testing.T) {
			t.Parallel()

			ids, observation := identify(listed{title: "通常", body: "本文", feedback: true})

			assert.Empty(t, ids)
			assert.Nil(t, observation)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件名と本文のIDが違えば、両方を返し、観測は返さない", func(t *testing.T) {
			t.Parallel()

			ids, observation := identify(listed{title: "[feedback] a (w2)", body: feedbackOf("w1").Block()})

			assert.Equal(t, []string{"w2", "w1"}, ids)
			assert.Nil(t, observation)
		})

		t.Run("ラベルも件名も違うIssueの観測は返さない", func(t *testing.T) {
			t.Parallel()

			ids, observation := identify(listed{title: "通常", body: feedbackOf("w1").Block()})

			assert.Equal(t, []string{"w1"}, ids)
			assert.Nil(t, observation)
		})

		t.Run("語が2つある行は、窓のIDとみなさない", func(t *testing.T) {
			t.Parallel()

			ids, _ := identify(listed{body: strings.Replace(feedbackOf("w1").Block(), "window_id: w1", "window_id: w1 x", 1)})
			assert.Empty(t, ids)
		})
	})
}

func Test_recordedIDs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのブロックから書かれた順に集め、複数の語からなる値は除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"w1", "w2", "w1"}, recordedIDs([][]string{
				{"window_id: w1", "client: claude", "window_id: w 3"}, {"window_id:  w2 ", "window_id: w1", "window_id: "},
			}))
		})
	})
}

func Test_observationBlocks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲みを含めて、すべてのブロックを返す", func(t *testing.T) {
			t.Parallel()

			got := observationBlocks("前\n" + issue.BlockStart + "\na: 1\n" + issue.Fence + "\n中\n" + issue.BlockStart + "\nb: 2\n" + issue.Fence)

			assert.Equal(t, [][]string{{issue.BlockStart, "a: 1", issue.Fence}, {issue.BlockStart, "b: 2", issue.Fence}}, got)
		})

		t.Run("閉じていないブロックは、本文の終わりまでとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, [][]string{{issue.BlockStart, "a: 1", "後"}}, observationBlocks(issue.BlockStart+"\na: 1\n後"))
		})

		t.Run("ブロックが無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, observationBlocks("本文\n```yaml\n```"))
		})
	})
}

func Test_candidates_match(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1つに決まる窓のIssueを返す", func(t *testing.T) {
			t.Parallel()

			kind, got := listing(t, feedbackRow(23, "w1")).match("w1", nil)

			assert.Equal(t, found, kind)
			assert.Equal(t, existing{number: 23, observation: feedbackOf("w1")}, got)
		})

		t.Run("窓のIDを書いたIssueが無ければ、無いと示す", func(t *testing.T) {
			t.Parallel()

			kind, _ := listing(t, feedbackRow(23, "w1")).match("w2", nil)
			assert.Equal(t, absent, kind)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの窓に結び付いた番号なら決めない", func(t *testing.T) {
			t.Parallel()

			kind, _ := listing(t, feedbackRow(23, "w1")).match("w1", map[int]bool{23: true})
			assert.Equal(t, conflict, kind)
		})

		t.Run("同じ窓のIssueが2つあれば、片方が壊れていても決めない", func(t *testing.T) {
			t.Parallel()

			broken := feedbackRow(24, "w1")
			broken["body"] = "破損"

			assert.Equal(t, conflict, matched(t, feedbackRow(23, "w1"), feedbackRow(24, "w1")))
			assert.Equal(t, conflict, matched(t, feedbackRow(23, "w1"), broken))
		})

		t.Run("本文が送出の書いた形のままでなければ決めない", func(t *testing.T) {
			t.Parallel()

			block := feedbackOf("w1").Block()

			assert.Equal(t, conflict, matched(t, edited("")))
			assert.Equal(t, conflict, matched(t, edited(block[:len(block)-3])))
			assert.Equal(t, conflict, matched(t, edited(block+"\n"+block)))
			assert.Equal(t, conflict, matched(t, edited(strings.Replace(block, "client:", "window_id: w1\nclient:", 1))))
			assert.Equal(t, conflict, matched(t, edited(strings.Replace(block, "parent_issue: 4", "parent_issue: 1.5", 1))))
			assert.Equal(t, conflict, matched(t, edited(strings.Replace(block, "parent_issue: 4", "parent_issue: 0", 1))))
			assert.Equal(t, conflict, matched(t, edited(strings.Replace(block, "client: claude\n", "", 1))))
			assert.Equal(t, conflict, matched(t, edited(strings.Replace(block, "window_id: w1", "window_id: a_!", 1))))
		})
	})
}

func feedbackOf(windowID string) *issue.Observation {
	return &issue.Observation{WindowID: windowID, Client: "claude", Branch: "feature/original", ParentIssue: new(4), Phases: []issue.Phase{}}
}

// feedbackRow は、窓 windowID の Feedback Issue の、一覧の 1 件です。
func feedbackRow(number int, windowID string) row {
	o := feedbackOf(windowID)

	return row{"number": number, "title": o.Title(), "body": o.Body(nil), "labels": []row{{"name": "feedback"}}}
}

// edited は、本文を body に書き換えた、窓 w1 の Feedback Issue です。
func edited(body string) row {
	r := feedbackRow(23, "w1")
	r["body"] = body

	return r
}

func pagesOf(t *testing.T, pages ...[]row) string {
	t.Helper()

	out, err := json.Marshal(pages)
	require.NoError(t, err)

	return string(out)
}

func listing(t *testing.T, rows ...row) candidates {
	t.Helper()

	c, err := parseCandidates(pagesOf(t, rows))
	require.NoError(t, err)

	return c
}

func matched(t *testing.T, rows ...row) matchKind {
	t.Helper()

	kind, _ := listing(t, rows...).match("w1", nil)

	return kind
}

// rawRow は、r を JSON にした一覧の 1 行です。
func rawRow(t *testing.T, r row) json.RawMessage {
	t.Helper()

	raw, err := json.Marshal(r)
	require.NoError(t, err)

	return raw
}
