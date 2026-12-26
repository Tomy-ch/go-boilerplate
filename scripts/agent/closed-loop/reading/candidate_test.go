package reading

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/stretchr/testify/assert"
)

func Test_selectMaterial(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキルの呼び出しの前後とそれ以外の発話を、時刻順に返す", func(t *testing.T) {
			t.Parallel()

			got := selectMaterial([]event.Event{said(400, "ありがとう"), said(100, "調べて"), said(200, "直して"), invoked(250), said(300, "次へ")}, 10)

			assert.Equal(t, []candidate{
				{at: 100, reason: reasonConversation, text: "調べて"},
				{at: 200, reason: reasonAroundSkill, text: "直して"},
				{at: 300, reason: reasonAroundSkill, text: "次へ"},
				{at: 400, reason: reasonConversation, text: "ありがとう"},
			}, got)
		})

		t.Run("摩擦の兆候に経緯の発話を添え、同じ発話は1度だけ返す", func(t *testing.T) {
			t.Parallel()

			got := selectMaterial([]event.Event{
				said(100, "調べて"), invoked(150), said(200, "それは違う"), returned(250, false), said(300, "次へ"),
			}, 10)

			assert.Equal(t, []candidate{
				{at: 100, reason: reasonAroundSkill, text: "調べて"},
				{at: 200, reason: reasonCorrective, text: "それは違う"},
				{at: 300, reason: reasonAfterFailure, text: "次へ"},
			}, got)
		})

		t.Run("上限を超えたら、摩擦の兆候、スキルの前後、通常の発話の順に残す", func(t *testing.T) {
			t.Parallel()

			events := []event.Event{said(100, "調べて"), said(200, "直して"), invoked(250), said(300, "次へ"), said(400, "それは違う")}

			assert.Equal(t, []int64{400}, times(selectMaterial(events, 1)))
			assert.Equal(t, []int64{200, 300, 400}, times(selectMaterial(events, 3)))
		})

		t.Run("発話が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, selectMaterial([]event.Event{invoked(100), returned(200, false)}, 10))
		})
	})
}

func Test_readable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("人の発話だけを、本文のまま返す", func(t *testing.T) {
			t.Parallel()

			got := readable([]event.Event{said(100, "調べて"), {Client: event.Claude, Kind: event.KindInterrupt, At: 150}, said(200, "次へ")})

			assert.Equal(t, []utterance{{at: 100, text: "調べて"}, {at: 200, text: "次へ"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文が無いか空の発話を除く", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, readable([]event.Event{{Client: event.Claude, Kind: event.KindPrompt, At: 100}, said(200, "")}))
		})

		t.Run("注入された文と、人の入力でないと記録された文を除く", func(t *testing.T) {
			t.Parallel()

			other := said(100, "違う、付随の文です")
			other.Human = new(false)

			assert.Empty(t, readable([]event.Event{other, said(200, "<task-notification> done")}))
		})

		t.Run("秘密情報らしき形を含む発話を除く", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, readable([]event.Event{said(100, "なんで ghp_0123456789abcdefghij が通らないの")}))
		})
	})
}

func Test_friction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("是正、中断の直前、失敗の直後の順に返す", func(t *testing.T) {
			t.Parallel()

			got := frictionOf(returned(5, false), said(10, "失敗の後"), said(20, "中断の前"), interrupted(25), said(30, "それは違う"))

			assert.Equal(t, []candidate{
				{at: 30, reason: reasonCorrective, text: "それは違う"},
				{at: 20, reason: reasonBeforeInterrupt, text: "中断の前"},
				{at: 10, reason: reasonAfterFailure, text: "失敗の後"},
			}, got)
		})

		t.Run("同じ発話は、先に当たった理由で1度だけ返す", func(t *testing.T) {
			t.Parallel()

			got := frictionOf(returned(10, false), said(20, "ふつうの発話"), interrupted(30), said(40, "それは違う"), interrupted(50))

			assert.Equal(t, []candidate{
				{at: 40, reason: reasonCorrective, text: "それは違う"},
				{at: 20, reason: reasonBeforeInterrupt, text: "ふつうの発話"},
			}, got)
		})

		t.Run("中断と同じ秒の発話は中断の直前、失敗と同じ秒の発話は失敗の直後とする", func(t *testing.T) {
			t.Parallel()

			got := frictionOf(said(10, "止める前"), interrupted(10), returned(20, false), said(20, "失敗の後"))

			assert.Equal(t, []candidate{
				{at: 10, reason: reasonBeforeInterrupt, text: "止める前"},
				{at: 20, reason: reasonAfterFailure, text: "失敗の後"},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中断の前と失敗の後に発話が無ければ選ばない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, frictionOf(interrupted(10), said(20, "つづけて"), returned(30, false)))
		})

		t.Run("成功した呼び出しと、成否の分からない呼び出しでは選ばない", func(t *testing.T) {
			t.Parallel()

			unknown := event.Event{Client: event.Codex, Kind: event.KindToolResult, At: 15}
			assert.Empty(t, frictionOf(returned(10, true), unknown, said(20, "つづけて")))
		})
	})
}

func Test_surroundings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しの直前と直後、それ以外の発話の順に返す", func(t *testing.T) {
			t.Parallel()

			ordered := []event.Event{said(100, "調べて"), said(200, "直して"), invoked(250), said(300, "次へ"), invoked(310), said(400, "終わり")}

			got := surroundings(ordered, readable(ordered))

			assert.Equal(t, []candidate{
				{at: 200, reason: reasonAroundSkill, text: "直して"},
				{at: 300, reason: reasonAroundSkill, text: "次へ"},
				{at: 400, reason: reasonAroundSkill, text: "終わり"},
				{at: 100, reason: reasonConversation, text: "調べて"},
			}, got)
		})

		t.Run("呼び出しの前にも後にも発話が無ければ、ある側だけを返す", func(t *testing.T) {
			t.Parallel()

			ordered := []event.Event{invoked(50), said(100, "調べて"), invoked(150)}

			assert.Equal(t, []candidate{{at: 100, reason: reasonAroundSkill, text: "調べて"}}, surroundings(ordered, readable(ordered)))
		})
	})
}

func Test_firstAfter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ時刻は含めず、より後の最初の位置を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 1, firstAfter([]utterance{{at: 10}, {at: 20}}, 10))
		})

		t.Run("より後が無ければ長さを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, 2, firstAfter([]utterance{{at: 10}, {at: 20}}, 20))
		})
	})
}

func Test_isCorrective(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("是正の語を含めば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isCorrective("それは違う"))
			assert.True(t, isCorrective("A ではなく B"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("是正の語が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isCorrective("次へ進めて"))
			assert.False(t, isCorrective(""))
		})

		t.Run("注入された文は、是正の語を含んでも偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isCorrective("<task-notification> それは違う"))
		})
	})
}

func Test_excerpt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白の並びを1つにまとめ、両端を除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "あ い う", excerpt("\u3000あ\n\nい  う\n"))
		})

		t.Run("上限の長さまではそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, strings.Repeat("あ", 600), excerpt(strings.Repeat("あ", 600)))
		})

		t.Run("上限を超えたら、先頭を残して切り、印を付ける", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, strings.Repeat("あ", 600)+"…", excerpt(strings.Repeat("あ", 601)))
		})

		t.Run("BMPの外の文字は、2つに数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, strings.Repeat("😀", 300)+"…", excerpt(strings.Repeat("😀", 301)))
		})
	})
}

func said(at int64, text string) event.Event {
	return event.Event{Client: event.Claude, Kind: event.KindPrompt, At: at, Text: &text}
}

func interrupted(at int64) event.Event {
	return event.Event{Client: event.Claude, Kind: event.KindInterrupt, At: at}
}

func invoked(at int64) event.Event {
	return event.Event{Client: event.Claude, Kind: event.KindSkillInvoke, At: at, Skill: new("known")}
}

func returned(at int64, ok bool) event.Event {
	return event.Event{Client: event.Claude, Kind: event.KindToolResult, At: at, OK: &ok}
}

func frictionOf(ordered ...event.Event) []candidate {
	return friction(ordered, readable(ordered))
}

func times(candidates []candidate) []int64 {
	at := make([]int64, 0, len(candidates))
	for _, c := range candidates {
		at = append(at, c.at)
	}

	return at
}
