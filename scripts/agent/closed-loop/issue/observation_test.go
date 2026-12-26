package issue

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseObservation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書かれた項目をすべて読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(blockOf("branch: feature/x", "pr: 1234", "parent_issue: 1204", "kind: implementation",
				"opened_at: 100", "closed_at: 500", "sessions: 3", "prompts: 45", "tool_calls: 320", "tool_failures: 7", "interrupts: 2",
				"summary_state: failed", "model_kinds: skill,ai-misread", "dropped_sections: 2",
				"phases:", "  - {from: openedAt, to: commitAt, sec: 120}", "skills:", "  commit: 1", "  impl-review: 2"))

			assert.Equal(t, &Observation{
				WindowID: "w1", Client: "claude", Branch: "feature/x", PR: new(1234), ParentIssue: new(1204), Kind: "implementation",
				OpenedAt: new(int64(100)), ClosedAt: new(int64(500)), Sessions: new(3), Prompts: new(45), ToolCalls: new(320), ToolFailures: new(7),
				Interrupts: new(2), SummaryState: SummaryFailed, ModelKinds: []Kind{KindSkill, "ai-misread"}, DroppedSections: new(2),
				Phases: []Phase{{From: "openedAt", To: "commitAt", Sec: 120}},
				Skills: event.SkillCalls{{Name: "commit", Count: 1}, {Name: "impl-review", Count: 2}},
			}, got)
		})

		t.Run("帰属先が定まらない理由を読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(blockOf("branch_state: ambiguous", "pr_state: missing"))

			require.NotNil(t, got)
			assert.Equal(t, Ambiguous, got.BranchState)
			assert.Equal(t, Missing, got.PRState)
		})

		t.Run("書かれていない項目は空のままにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, &Observation{WindowID: "w1", Client: "claude", Phases: []Phase{}}, ParseObservation(blockOf()))
		})

		t.Run("0は観測された値として読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(blockOf("tool_failures: 0"))

			require.NotNil(t, got)
			assert.Equal(t, new(0), got.ToolFailures)
		})

		t.Run("ブロックの前後に文があっても読む", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation("前の文\n" + blockOf("tool_calls: 5") + "\n## Friction\nここに書く\n")

			require.NotNil(t, got)
			assert.Equal(t, new(5), got.ToolCalls)
		})

		t.Run("数値でない値の項目だけを落とす", func(t *testing.T) {
			t.Parallel()

			got := ParseObservation(blockOf("pr: 未定", "tool_calls: 5"))

			require.NotNil(t, got)
			assert.Nil(t, got.PR)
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
			assert.Nil(t, ParseObservation(strings.TrimSuffix(blockOf(), Fence)))
		})

		t.Run("window_idが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation("```yaml closed-loop\nclient: claude\n```"))
		})

		t.Run("clientが無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, ParseObservation("```yaml closed-loop\nwindow_id: w1\n```"))
		})
	})
}

func TestObservation_Title(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブランチと窓のIDを示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "[feedback] feature/x (w1)", Observation{WindowID: "w1", Client: "claude", Branch: "feature/x"}.Title())
		})

		t.Run("ブランチが無ければクライアントの名前で代える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "[feedback] codex (w1)", Observation{WindowID: "w1", Client: "codex"}.Title())
		})
	})
}

func TestObservation_Block(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての項目を決まった順に書き、そのまま読み返せる", func(t *testing.T) {
			t.Parallel()

			want := strings.Join([]string{
				"```yaml closed-loop", "window_id: w1", "client: claude", "branch: feature/x", "branch_state: ambiguous", "pr: 1234",
				"pr_state: missing", "parent_issue: 1204", "kind: implementation", "opened_at: 100", "closed_at: 500", "sessions: 3",
				"prompts: 45", "tool_calls: 320", "tool_failures: 0", "interrupts: 2", "summary_state: failed",
				"model_kinds: skill,ai-misread", "dropped_sections: 2", "phases:", "  - {from: commitAt, to: closedAt, sec: -66}",
				"skills:", "  commit: 1", "```",
			}, "\n")

			got := ParseObservation(want)

			require.NotNil(t, got)
			assert.Equal(t, want, got.Block())
		})

		t.Run("観測できなかった項目は行ごと書かない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "```yaml closed-loop\nwindow_id: w1\nclient: claude\n```", Observation{WindowID: "w1", Client: "claude"}.Block())
		})

		t.Run("スキルの呼び出しが無くても、観測できていれば節を書く", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, Observation{WindowID: "w1", Client: "claude", Skills: event.SkillCalls{}}.Block(), "\nskills:\n```")
		})

		t.Run("当てはまる分類が無いことと、分類していないことを分ける", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, Observation{ModelKinds: []Kind{}}.Block(), "\nmodel_kinds: none\n")
			assert.NotContains(t, Observation{}.Block(), "model_kinds")
		})
	})
}

func TestObservation_Body(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注意書きと観測ブロックの後に、すべての節を順に置く", func(t *testing.T) {
			t.Parallel()

			o := Observation{WindowID: "w1", Client: "claude"}

			got := o.Body(map[string]string{"Friction": "遅かった"})

			assert.Equal(t, "<!-- このブロックは機械が書き換えます。手で編集すると集計から外れます -->\n"+o.Block()+"\n\n"+
				"## Outcome\n\n\n## Friction\n遅かった\n\n## AI Misunderstanding\n\n\n## Skill / Rule Gap\n\n\n## Tooling Gap\n\n\n"+
				"## Human Intervention\n\n\n## Suggested Improvement\n\n\n## Evidence\n\n", got)
			assert.Equal(t, map[string]string{"Friction": "遅かった"}, ParseSections(got))
		})
	})
}

func Test_readBlock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値とフェーズとスキルに分ける", func(t *testing.T) {
			t.Parallel()

			got := readBlock("a: 1\nphases:\n  - {from: x, to: y, sec: 1}\nskills:\n  commit: 2\nb: 2\r\n")

			assert.Equal(t, block{
				scalars: map[string]string{"a": "1", "b": "2"},
				phases:  []Phase{{From: "x", To: "y", Sec: 1}},
				skills:  event.SkillCalls{{Name: "commit", Count: 2}},
			}, got)
		})

		t.Run("スキルの節に続くフェーズの形の行は、フェーズにしない", func(t *testing.T) {
			t.Parallel()

			got := readBlock("phases:\nskills:\n  - {from: x, to: y, sec: 1}")

			assert.Empty(t, got.phases)
			assert.Equal(t, event.SkillCalls{}, got.skills)
		})

		t.Run("スキルの節が無ければ、観測していないものとする", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, readBlock("a: 1").skills)
		})

		t.Run("スキルの節が2度あっても、先に読んだ回数を残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, event.SkillCalls{{Name: "a", Count: 1}, {Name: "b", Count: 2}}, readBlock("skills:\n  a: 1\nskills:\n  b: 2").skills)
		})

		t.Run("形の合わない行と空行を飛ばして読み進める", func(t *testing.T) {
			t.Parallel()

			got := readBlock("これは何でもない行\n\nphases:\n  - 壊れた行\na: 1")

			assert.Equal(t, map[string]string{"a": "1"}, got.scalars)
			assert.Empty(t, got.phases)
		})
	})
}

func Test_block_readSkill(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前と回数を足す", func(t *testing.T) {
			t.Parallel()

			b := block{}
			b.readSkill("  commit: 2")
			b.readSkill("  submit-pr: 1")
			assert.Equal(t, event.SkillCalls{{Name: "commit", Count: 2}, {Name: "submit-pr", Count: 1}}, b.skills)
		})

		t.Run("同じ名前なら、後の回数で置き換える", func(t *testing.T) {
			t.Parallel()

			b := block{skills: event.SkillCalls{{Name: "commit", Count: 2}}}
			b.readSkill("  commit: 5")
			assert.Equal(t, event.SkillCalls{{Name: "commit", Count: 5}}, b.skills)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形の合わない行と、整数に収まらない回数を飛ばす", func(t *testing.T) {
			t.Parallel()

			b := block{}
			b.readSkill("  壊れた")
			b.readSkill("  commit: 99999999999999999999")
			assert.Empty(t, b.skills)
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

func Test_epoch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("32ビットに収まらない秒数も読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(int64(4294967296)), epoch("4294967296"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整数でなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, epoch("1.5"))
		})
	})
}

func Test_attribution(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた理由を読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Attribution{Missing, Ambiguous}, []Attribution{attribution("missing"), attribution("ambiguous")})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない理由は読まない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, attribution("不明"))
		})
	})
}

func Test_summaryState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた理由をすべて読む", func(t *testing.T) {
			t.Parallel()

			got := make([]SummaryState, 0, len(SummaryStates))
			for _, name := range []string{"disabled", "unsupported", "missing", "no-candidates", "failed"} {
				got = append(got, summaryState(name))
			}

			assert.Equal(t, SummaryStates, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない理由は読まない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, summaryState("不明"))
		})
	})
}

func Test_kindsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンマで区切って並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "skill,ci", kindsText([]Kind{KindSkill, KindCI}))
		})

		t.Run("当てはまる分類が無ければnoneとする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "none", kindsText([]Kind{}))
		})

		t.Run("分類していなければ空にする", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, kindsText(nil))
		})
	})
}

func Test_modelKinds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コンマで区切られた分類を読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Kind{KindSkill, KindCI}, modelKinds("skill,ci"))
		})

		t.Run("noneは、当てはまる分類が無かったと読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Kind{}, modelKinds("none"))
		})

		t.Run("空なら、分類していないと読む", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, modelKinds(""))
		})
	})
}

// blockOf は、必須の項目に lines を足した観測ブロックです。
func blockOf(lines ...string) string {
	return BlockStart + "\nwindow_id: w1\nclient: claude\n" + strings.Join(append(lines, Fence), "\n")
}
