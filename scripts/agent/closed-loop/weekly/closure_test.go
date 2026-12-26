package weekly

import (
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIssue_closure(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じたIssueの時刻と理由を返す", func(t *testing.T) {
			t.Parallel()

			got := Issue{State: "closed", StateReason: "completed", ClosedAt: new(time.Unix(100, 0))}.closure()

			assert.Equal(t, closure{at: new(int64(100)), reason: "completed"}, got)
		})

		t.Run("開き直したIssueは、前に閉じた時刻と理由が残っていても、閉じたものにしない", func(t *testing.T) {
			t.Parallel()

			got := Issue{State: "open", StateReason: "reopened", ClosedAt: new(time.Unix(100, 0))}.closure()

			assert.Equal(t, closure{}, got)
		})
	})
}

func Test_closure_by(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ちょうどの時刻に閉じたものを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, closedAt(200, "duplicate").by(200))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後に閉じたものを含まない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, closedAt(201, "duplicate").by(200))
		})

		t.Run("開いているものを含まない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, closure{}.by(200))
		})
	})
}

func Test_requireReasons(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("開いているIssueと、理由のある閉じたIssueを通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, requireReasons([]Issue{{Number: 1, State: "open"}, {Number: 2, State: "closed", StateReason: "duplicate"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("理由の無い閉じたIssueを、すべて番号で挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			err := requireReasons([]Issue{{Number: 3, State: "closed"}, {Number: 4, State: "open"}, {Number: 5, State: "closed"}})

			require.ErrorIs(t, err, errNoReason)
			assert.Contains(t, err.Error(), "#3 #5")
		})
	})
}

func Test_completions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完了した観測と統合を並べる", func(t *testing.T) {
			t.Parallel()

			got := completions([]feedback{observed(2, 10, closedAt(60, "completed"), issue.KindCI), observed(1, 10, closure{}, issue.KindSkill)},
				[]integration{integrated()}, 200)

			assert.Equal(t, []completion{
				{number: 2, at: 60, kinds: []issue.Kind{issue.KindCI}},
				{number: 100, at: 100, kinds: []issue.Kind{issue.KindSkill}},
			}, got)
		})

		t.Run("統合の分類は、完了までに作られた元の観測が裏付けるものだけを残す", func(t *testing.T) {
			t.Parallel()

			item := integrated()
			item.sources, item.kinds = []int{1, 8, 999}, []issue.Kind{issue.KindSkill, issue.KindCI, issue.KindTooling}

			got := completions(
				[]feedback{observed(1, 100, closure{}, issue.KindSkill), observed(8, 101, closure{}, issue.KindCI)},
				[]integration{item},
				200,
			)

			require.Len(t, got, 1)
			assert.Equal(t, []issue.Kind{issue.KindSkill}, got[0].kinds)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完了のほかの理由と、終わりより後の完了を除く", func(t *testing.T) {
			t.Parallel()

			folded, late := integrated(), integrated()
			folded.reason, late.closure = "duplicate", closedAt(201, "completed")

			assert.Empty(t, completions([]feedback{
				observed(1, 10, closedAt(50, "duplicate"), issue.KindSkill), observed(2, 10, closedAt(201, "completed"), issue.KindSkill),
			}, []integration{folded, late}, 200))
		})
	})
}

func Test_summarizeClosures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完了と、ほかの理由で閉じたものを分けて数える", func(t *testing.T) {
			t.Parallel()

			rejected := integrated()
			rejected.reason = "not_planned"

			got := summarizeClosures([]feedback{
				observed(1, 10, closedAt(50, "duplicate"), issue.KindSkill), observed(2, 10, closedAt(60, "completed"), issue.KindCI),
				observed(3, 10, closedAt(60, "duplicate"), issue.KindCI), observed(4, 10, closure{}, issue.KindCI),
			}, []integration{integrated(), rejected}, 200)

			assert.Equal(t, Closures{Completed: 2, Incomparable: []int{}, Otherwise: map[string]int{"duplicate": 2, "not_planned": 1}}, got)
		})

		t.Run("終わりの秒に閉じたものは含め、それより後は数えない", func(t *testing.T) {
			t.Parallel()

			got := summarizeClosures([]feedback{
				observed(1, 10, closedAt(200, "completed"), issue.KindSkill), observed(2, 10, closedAt(201, "completed"), issue.KindSkill),
				observed(3, 10, closedAt(200, "duplicate"), issue.KindSkill), observed(4, 10, closedAt(201, "duplicate"), issue.KindSkill),
			}, nil, 200)

			assert.Equal(t, Closures{Completed: 1, Incomparable: []int{}, Otherwise: map[string]int{"duplicate": 1}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類が無いか、元の観測が裏付けない完了を、番号の順に挙げる", func(t *testing.T) {
			t.Parallel()

			unbacked, late, missing, bare := integrated(), integrated(), integrated(), integrated()
			unbacked.number, unbacked.kinds = 104, []issue.Kind{issue.KindCI}
			late.number, late.sources, late.kinds = 103, []int{8}, []issue.Kind{issue.KindCI}
			missing.number, missing.sources = 102, []int{999}
			bare.number, bare.kinds = 101, nil

			got := summarizeClosures([]feedback{
				observed(1, 10, closure{}, issue.KindSkill), observed(9, 10, closedAt(50, "completed")), observed(8, 101, closure{}, issue.KindCI),
			}, []integration{integrated(), unbacked, late, missing, bare}, 200)

			assert.Equal(t, Closures{Completed: 6, Incomparable: []int{9, 101, 102, 103, 104}, Otherwise: map[string]int{}}, got)
		})
	})
}

func Test_reevaluate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("着地から14日ちょうどまでと、それより後の再発を分ける", func(t *testing.T) {
			t.Parallel()

			end := int64(100 + ReevaluationDays*daySec)

			got := reevaluate([]feedback{
				observed(1, 10, closedAt(100, "completed"), issue.KindSkill), observed(2, end, closure{}, issue.KindSkill),
				observed(3, end+1, closure{}, issue.KindSkill), observed(4, end+3, closure{}, issue.KindSkill),
			}, nil, end+2)

			assert.Equal(t, []Reevaluation{
				{Kind: issue.KindSkill, LandedIssue: 1, LandedAt: 100, Recurred: []int{2}, RecurredLater: []int{3}, Due: true},
			}, got)
		})

		t.Run("14日ちょうどで判定の時期になる", func(t *testing.T) {
			t.Parallel()

			landed := []feedback{observed(1, 10, closedAt(100, "completed"), issue.KindSkill)}
			end := int64(100 + ReevaluationDays*daySec)

			before, at := reevaluate(landed, nil, end-1), reevaluate(landed, nil, end)

			require.Len(t, before, 1)
			require.Len(t, at, 1)
			assert.False(t, before[0].Due)
			assert.True(t, at[0].Due)
		})

		t.Run("統合の完了を、元の観測が裏付ける分類ごとの着地にする", func(t *testing.T) {
			t.Parallel()

			item := integrated()
			item.kinds = []issue.Kind{issue.KindSkill, issue.KindCI, issue.KindTooling}

			got := reevaluate([]feedback{
				observed(1, 10, closure{}, issue.KindSkill, issue.KindCI), observed(2, 150, closure{}, issue.KindCI),
			}, []integration{item}, 200)

			assert.Equal(t, []Reevaluation{
				{Kind: issue.KindCI, LandedIssue: 100, LandedAt: 100, Recurred: []int{2}, RecurredLater: []int{}},
				{Kind: issue.KindSkill, LandedIssue: 100, LandedAt: 100, Recurred: []int{}, RecurredLater: []int{}},
			}, got)
		})

		t.Run("分類ごとに最新の完了を着地にする", func(t *testing.T) {
			t.Parallel()

			got := reevaluate([]feedback{
				observed(1, 10, closedAt(300, "completed"), issue.KindSkill), observed(2, 50, closedAt(100, "completed"), issue.KindSkill),
			}, nil, 1000)

			require.Len(t, got, 1)
			assert.Equal(t, 1, got[0].LandedIssue)
		})

		t.Run("同じ時刻の完了は、若い番号を着地にする", func(t *testing.T) {
			t.Parallel()

			older, younger := integrated(), integrated()
			older.number = 101

			got := reevaluate([]feedback{observed(1, 10, closure{}, issue.KindSkill)}, []integration{older, younger}, 200)

			require.Len(t, got, 1)
			assert.Equal(t, 100, got[0].LandedIssue)
		})

		t.Run("重複で閉じた観測も再発に数える", func(t *testing.T) {
			t.Parallel()

			got := reevaluate([]feedback{
				observed(1, 10, closedAt(100, "completed"), issue.KindSkill), observed(2, 150, closedAt(160, "duplicate"), issue.KindSkill),
			}, nil, 200)

			require.Len(t, got, 1)
			assert.Equal(t, []int{2}, got[0].Recurred)
		})

		t.Run("再発の多い順、同じなら分類の名前の順に並べる", func(t *testing.T) {
			t.Parallel()

			got := reevaluate([]feedback{
				observed(1, 10, closedAt(100, "completed"), issue.KindArchitecture, issue.KindTooling, issue.KindSkill),
				observed(2, 150, closure{}, issue.KindTooling),
			}, nil, 200)

			require.Len(t, got, 3)
			assert.Equal(
				t,
				[]issue.Kind{issue.KindTooling, issue.KindArchitecture, issue.KindSkill},
				[]issue.Kind{got[0].Kind, got[1].Kind, got[2].Kind},
			)
		})

		t.Run("後から現れた完了の方が新しければ、着地を更新する", func(t *testing.T) {
			t.Parallel()

			got := reevaluate([]feedback{
				observed(1, 10, closedAt(100, "completed"), issue.KindSkill), observed(2, 50, closedAt(300, "completed"), issue.KindSkill),
				observed(3, 200, closure{}, issue.KindSkill), observed(4, 400, closure{}, issue.KindSkill),
			}, nil, 1000)

			assert.Equal(t, []Reevaluation{
				{Kind: issue.KindSkill, LandedIssue: 2, LandedAt: 300, Recurred: []int{4}, RecurredLater: []int{}},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("着地が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Reevaluation{}, reevaluate([]feedback{observed(1, 10, closure{}, issue.KindSkill)}, nil, 200))
		})

		t.Run("分類の無い完了は測り直しの対象にしない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, reevaluate([]feedback{observed(1, 10, closedAt(100, "completed"))}, nil, 200))
		})
	})
}

func Test_createdWithin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始まりの秒を含まず、終わりの秒を含めて、番号の順に返す", func(t *testing.T) {
			t.Parallel()

			got := createdWithin([]feedback{
				observed(9, 200, closure{}, issue.KindSkill), observed(1, 100, closure{}, issue.KindSkill),
				observed(3, 101, closure{}, issue.KindSkill), observed(4, 201, closure{}, issue.KindSkill),
			}, issue.KindSkill, 100, 200)

			assert.Equal(t, []int{3, 9}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の分類は数えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{}, createdWithin([]feedback{observed(1, 150, closure{}, issue.KindCI)}, issue.KindSkill, 100, 200))
		})
	})
}

func TestReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号を空白で区切って並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "#1 #22", References([]int{1, 22}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号が無ければ空文字を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, References(nil))
		})
	})
}

func closedAt(at int64, reason string) closure {
	return closure{at: &at, reason: reason}
}

func observed(number int, createdAt int64, c closure, kinds ...issue.Kind) feedback {
	return feedback{closure: c, number: number, createdAt: createdAt, kinds: kinds}
}

// integrated は、観測 1 を根拠に、時刻 100 に完了した統合です。
func integrated() integration {
	return integration{closure: closedAt(100, "completed"), number: 100, sources: []int{1}, kinds: []issue.Kind{issue.KindSkill}}
}
