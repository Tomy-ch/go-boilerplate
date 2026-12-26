package issue

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseObservation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた項目をすべて読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(block("branch: feature/x", "pr: 1234", "tool_calls: 320", "tool_failures: 7", "interrupts: 2",
				"phases:", "  - {from: openedAt, to: commitAt, sec: 120}"))

			assert.Equal(t, &Observation{
				Branch: "feature/x", PR: new(1234), ToolCalls: new(320), ToolFailures: new(7), Interrupts: new(2),
				Phases: []Phase{{From: "openedAt", To: "commitAt", Sec: 120}},
			}, got)
		})

		t.Run("書かれていない項目は空のままにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, &Observation{Phases: []Phase{}}, ParseObservation(block()))
		})

		t.Run("0は観測された値として読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(block("tool_failures: 0"))

			require.NotNil(t, got)
			assert.Equal(t, new(0), got.ToolFailures)
		})

		t.Run("ブロックの前後に文があっても読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation("前の文\n" + block("tool_calls: 5") + "\n## Friction\nここに書く\n")

			require.NotNil(t, got)
			assert.Equal(t, new(5), got.ToolCalls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブロックが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation("## Outcome\n\nふつうの issue"))
		})

		t.Run("ブロックが閉じていなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation(strings.TrimSuffix(block(), fence)))
		})

		t.Run("window_idが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation("```yaml closed-loop\nclient: claude\n```"))
		})

		t.Run("clientが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation("```yaml closed-loop\nwindow_id: w1\n```"))
		})

		t.Run("数値でない値の項目だけを落とす", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(block("pr: 未定", "tool_calls: 5"))

			require.NotNil(t, got)
			assert.Nil(t, got.PR)
			assert.Equal(t, new(5), got.ToolCalls)
		})
	})
}

func Test_readBlock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値とフェーズを分ける", func(t *testing.T) {
			t.Parallel()

			scalars, phases := readBlock("a: 1\nphases:\n  - {from: x, to: y, sec: 1}\nb: 2\r\n")

			assert.Equal(t, map[string]string{"a": "1", "b": "2"}, scalars)
			assert.Equal(t, []Phase{{From: "x", To: "y", Sec: 1}}, phases)
		})

		t.Run("スキルの節の行は、値にもフェーズにも入れない", func(t *testing.T) {
			t.Parallel()

			scalars, phases := readBlock("phases:\nskills:\n  commit: 2\n  - {from: x, to: y, sec: 1}")

			assert.Empty(t, scalars)
			assert.Empty(t, phases)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の合わない行と空行を飛ばして読み進める", func(t *testing.T) {
			t.Parallel()

			scalars, phases := readBlock("これは何でもない行\n\nphases:\n  - 壊れた行\na: 1")

			assert.Equal(t, map[string]string{"a": "1"}, scalars)
			assert.Empty(t, phases)
		})
	})
}

func Test_parsePhase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負の秒も読む", func(t *testing.T) {
			t.Parallel()

			got, ok := parsePhase("  - {from: commitAt, to: closedAt, sec: -66}")

			assert.True(t, ok)
			assert.Equal(t, Phase{From: "commitAt", To: "closedAt", Sec: -66}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形が合わなければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := parsePhase("  - 壊れた行")

			assert.False(t, ok)
		})

		t.Run("秒が整数に収まらなければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := parsePhase("  - {from: a, to: b, sec: 99999999999999999999}")

			assert.False(t, ok)
		})
	})
}

func Test_integer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("10進の整数を読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(12), integer("12"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整数でなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, integer("1.5"))
		})

		t.Run("空文字はnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, integer(""))
		})
	})
}

// block は、必須の項目に lines を足した観測ブロックです。
func block(lines ...string) string {
	return blockStart + "\nwindow_id: w1\nclient: claude\n" + strings.Join(append(lines, fence), "\n")
}
