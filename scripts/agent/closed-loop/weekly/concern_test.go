package weekly

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasFinding(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("内容のある節を所見とみなす", func(t *testing.T) {
			t.Parallel()
			assert.True(t, HasFinding("手順を文書へ移す"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の節は所見とみなさない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, HasFinding(""))
		})

		t.Run("該当なしで始まる節は所見とみなさない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, HasFinding("該当なし（候補なし）"))
		})
	})
}

func TestSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改善案のある開いたIssueを、分類の有無で分ける", func(t *testing.T) {
			t.Parallel()

			targets, unclassified := Sources([]Issue{improvable(t, 1, "feedback/skill"), improvable(t, 2)})

			require.Len(t, targets, 1)
			assert.Equal(t, 1, targets[0].Number)
			assert.Equal(t, []issue.Kind{issue.KindSkill}, targets[0].Kinds)
			assert.Equal(t, "手順を直す", targets[0].Sections[issue.Improvement])
			require.Len(t, unclassified, 1)
			assert.Equal(t, 2, unclassified[0].Number)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じたIssue、観測を読めないIssue、改善案の無いIssueを材料にしない", func(t *testing.T) {
			t.Parallel()

			closed, broken, none := improvable(t, 1, "feedback/skill"), improvable(t, 2, "feedback/skill"), improvable(t, 3, "feedback/skill")
			closed.State = "closed"
			broken.Body = "## Suggested Improvement\n手順を直す"
			none.Body = strings.Replace(none.Body, "手順を直す", "該当なし。根拠となる候補が無い", 1)

			targets, unclassified := Sources([]Issue{closed, broken, none})

			assert.Empty(t, targets)
			assert.Empty(t, unclassified)
		})
	})
}

func TestPrompt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("まとめる軸がブランチではなく関心だと示し、無理にまとめさせない", func(t *testing.T) {
			t.Parallel()

			p := Prompt([]Source{material(1)})

			assert.Contains(t, p, "「どのブランチで起きたか」ではなく「何が問題か」")
			assert.Contains(t, p, "無理にまとめない")
		})

		t.Run("番号、分類、ブランチ、節の中身を渡す", func(t *testing.T) {
			t.Parallel()

			p := Prompt([]Source{{
				Number: 7, Kinds: []issue.Kind{issue.KindSkill, issue.KindCI}, Branch: "feature/y",
				Sections: map[string]string{issue.Improvement: "直す", "Friction": "遅かった"},
			}})

			assert.Contains(t, p, "## Feedback #7\n分類: skill, ci\nブランチ: feature/y\n### Friction\n遅かった\n### Suggested Improvement\n直す\n\n## 出力\n")
			assert.Contains(t, p, "\nkinds: <")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("該当なしの節と、分からないブランチは渡さない", func(t *testing.T) {
			t.Parallel()

			p := Prompt([]Source{{Number: 1, Sections: map[string]string{"Friction": "該当なし", issue.Improvement: "直す"}}})

			assert.NotContains(t, p, "### Friction")
			assert.NotContains(t, p, "ブランチ: ")
		})
	})
}

func TestParseConcerns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出し、根拠、分類、本文を読む", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("前置き\n## skill が足りない\nsources: 1, #2\nkinds: skill\n本文\n### 補足\n続き\n", []Source{material(1), material(2)})

			require.NoError(t, err)
			assert.Equal(t, []Concern{{
				Title: "skill が足りない", Body: "本文\n### 補足\n続き", Sources: []int{1, 2}, Kinds: []issue.Kind{issue.KindSkill},
			}}, got)
		})

		t.Run("複数の関心を順に読む", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns(
				"## A\nsources: 1\nkinds: skill\naaa\n## B\nsources: 2\nkinds: skill\nbbb\n",
				[]Source{material(1), material(2)},
			)

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, []string{"A", "B"}, []string{got[0].Title, got[1].Title})
		})

		t.Run("根拠のどれかが持つ分類だけを残す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns(
				"## A\nsources: 1, 2\nkinds: tooling, ci, architecture\n本文\n",
				[]Source{{Number: 1, Kinds: []issue.Kind{issue.KindSkill, issue.KindCI}}, {Number: 2, Kinds: []issue.Kind{issue.KindTooling}}},
			)

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, []issue.Kind{issue.KindCI, issue.KindTooling}, got[0].Kinds)
		})

		t.Run("材料に無い番号は根拠に数えない", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## A\nsources: 1, 999\nkinds: skill\n本文\n", []Source{material(1), material(2)})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, []int{1}, got[0].Sources)
		})

		t.Run("題と説明を、公開できる形に直す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## @someone の手順\nsources: 1\nkinds: skill\nteam/app#4 と /tmp/work/a.md を見る\n", []Source{material(1)})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "＠someone の手順", got[0].Title)
			assert.Equal(t, "https://redirect.github.com/team/app/issues/4 と （パス省略） を見る", got[0].Body)
		})

		t.Run("材料にある根拠の無い関心だけを落とす", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns(
				"## B\nsources: 999\nkinds: skill\n## C\nsources: 1\nkinds: skill\n本文\n",
				[]Source{material(1), material(2)},
			)

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "C", got[0].Title)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根拠が裏付ける分類の無い関心があれば、全体を失敗させる", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns(
				"## B\nsources: 2\nkinds: tooling\n本文\n## A\nsources: 1\nkinds: tooling\n本文\n",
				[]Source{{Number: 1, Kinds: []issue.Kind{issue.KindSkill, issue.KindCI}}, {Number: 2, Kinds: []issue.Kind{issue.KindTooling}}},
			)

			require.ErrorIs(t, err, errUnsupported)
			require.ErrorContains(t, err, "関心 2 (元 Issue #1)")
			assert.Nil(t, got)
		})

		t.Run("分類の失敗にも、題と説明を含めない", func(t *testing.T) {
			t.Parallel()

			_, err := ParseConcerns("## 公開できる題\nsources: 1\nkinds: tooling\n公開できる説明\n", []Source{material(1)})

			require.ErrorIs(t, err, errUnsupported)
			assert.NotContains(t, err.Error(), "公開できる")
		})

		t.Run("分類の失敗と公開できない文が両方あれば、両方を示す", func(t *testing.T) {
			t.Parallel()

			_, err := ParseConcerns(
				"## A\nsources: 1\nkinds: skill\nDB_PASS=hunter2secret\n## B\nsources: 2\nkinds: tooling\n本文\n",
				[]Source{material(1), material(2)},
			)

			require.ErrorIs(t, err, errRefused)
			require.ErrorIs(t, err, errUnsupported)
			require.ErrorContains(t, err, "関心 1 (元 Issue #1) 説明: 秘密に見える")
			require.ErrorContains(t, err, "関心 2 (元 Issue #2)")
		})

		t.Run("題の無い見出しも関心に数え、前の関心の根拠を変えない", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## A\nsources: 1\nkinds: skill\n本文\n## \nsources: 2\nkinds: skill\n本文\n", []Source{material(1), material(2)})

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "関心 2 (元 Issue #2) 題: 空")
			assert.NotContains(t, err.Error(), "関心 1")
			assert.Nil(t, got)
		})

		t.Run("根拠が無くて落とした関心も、順番に数える", func(t *testing.T) {
			t.Parallel()

			_, err := ParseConcerns("## A\nsources: 999\n本文だけ\n## B\nsources: 1\nkinds: skill\nDB_PASS=hunter2secret\n", []Source{material(1)})

			require.ErrorContains(t, err, "関心 2 (元 Issue #1) 説明: 秘密に見える")
		})

		t.Run("分類の行が無い関心も、全体を失敗させる", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## A\nsources: 1\n本文\n", []Source{material(1), material(2)})

			require.ErrorIs(t, err, errUnsupported)
			assert.Nil(t, got)
		})

		t.Run("公開できない文が1つでもあれば全体を失敗させ、文は出さずに、場所と理由をすべて示す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## 公開できる題\nsources: 1\nkinds: skill\n公開できる説明\n"+
				"## pwd: hunter2secret\nsources: 1, 2\nkinds: skill\n"+
				"## C\nsources: 2\nkinds: skill\n```\n```\n", []Source{material(1), material(2)})

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "関心 2 (元 Issue #1 #2) 題: 秘密に見える、説明: 空 / 関心 3 (元 Issue #2) 説明: 公開できる形に直すと空になる")
			assert.NotContains(t, err.Error(), "hunter2secret")
			assert.NotContains(t, err.Error(), "公開できる説明")
			assert.Nil(t, got)
		})

		t.Run("読み取れない引数を含む説明でも全体を失敗させ、直す番号と理由を示す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns(
				"## A\nsources: 1\nkinds: skill\n本文\n## B\nsources: 2\nkinds: skill\ngit push -u \"origin\"で送る\n",
				[]Source{material(1), material(2)},
			)

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "関心 2 (元 Issue #2) 説明: 秘密に見える")
			assert.NotContains(t, err.Error(), "関心 1")
			assert.Nil(t, got)
		})

		t.Run("根拠の行が無い見出しがあれば全体を失敗させ、文は出さずに番号と理由を示す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("## A\nsources: 1\nkinds: skill\n本文\n## まとめ\n公開できる説明\n", []Source{material(1)})

			require.ErrorIs(t, err, errMisread)
			require.ErrorContains(t, err, "関心 2: sources: の行が無い")
			assert.NotContains(t, err.Error(), "まとめ")
			assert.NotContains(t, err.Error(), "公開できる説明")
			assert.Nil(t, got)
		})

		t.Run("説明の中の例が見出しか根拠の行に見えれば、関心を落とさずに全体を失敗させる", func(t *testing.T) {
			t.Parallel()

			_, err := ParseConcerns("## A\nsources: 1\nkinds: skill\n```md\n## 例\n```\n", []Source{material(1)})
			require.ErrorIs(t, err, errMisread)

			_, err = ParseConcerns("## A\nsources: 1\nkinds: skill\n~~~\nsources: 99\n~~~\n", []Source{material(1)})
			require.ErrorIs(t, err, errMisread)
			require.ErrorContains(t, err, "関心 1: sources: か kinds: の行が 2 つ以上ある")
		})

		t.Run("関心が1つも残らなければ失敗する", func(t *testing.T) {
			t.Parallel()

			got, err := ParseConcerns("", []Source{material(1), material(2)})

			require.ErrorIs(t, err, errNoConcern)
			assert.Nil(t, got)
		})
	})
}

func TestConcern_publishable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直した題と説明を返し、根拠と分類は変えない", func(t *testing.T) {
			t.Parallel()

			c := about("@someone", 1)
			got, reasons := c.publishable()

			assert.Empty(t, reasons)
			assert.Equal(t, Concern{Title: "＠someone", Body: "＠someone の説明", Sources: c.Sources, Kinds: c.Kinds}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("題と説明のそれぞれの理由を返す", func(t *testing.T) {
			t.Parallel()

			_, reasons := Concern{Title: "pwd: hunter2secret"}.publishable()
			assert.Equal(t, []string{"題: 秘密に見える", "説明: 空"}, reasons)
		})
	})
}

func Test_concernBlock_defect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根拠の行が1つで、分類の行が多くても1つなら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, concernBlock{sourcesLines: 1, kindsLines: 1}.defect())
			assert.Empty(t, concernBlock{sourcesLines: 1}.defect())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根拠の行が無いか、どちらかの行が2つ以上あれば理由を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "sources: の行が無い", concernBlock{kindsLines: 2}.defect())
			assert.Equal(t, "sources: か kinds: の行が 2 つ以上ある", concernBlock{sourcesLines: 2}.defect())
			assert.Equal(t, "sources: か kinds: の行が 2 つ以上ある", concernBlock{sourcesLines: 1, kindsLines: 2}.defect())
		})
	})
}

func Test_splitConcerns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しごとに、根拠、分類、本文の行を分ける", func(t *testing.T) {
			t.Parallel()

			got := splitConcerns("## A\n  sources: 1\nkinds: ci, skill\n本文  \n##B")

			assert.Equal(
				t,
				[]concernBlock{
					{title: "A", sources: []int{1}, kinds: []string{"ci", "skill"}, lines: []string{"本文"}, sourcesLines: 1, kindsLines: 1},
					{title: "B"},
				},
				got,
			)
		})

		t.Run("根拠と分類の行を数え、後の行で上書きする", func(t *testing.T) {
			t.Parallel()

			got := splitConcerns("## A\nsources: 1\nkinds: ci\nsources: 2\nkinds: skill")

			assert.Equal(t, []concernBlock{{title: "A", sources: []int{2}, kinds: []string{"skill"}, sourcesLines: 2, kindsLines: 2}}, got)
		})

		t.Run("答えの全体が囲まれていても、見出しで分ける", func(t *testing.T) {
			t.Parallel()
			assert.Len(t, splitConcerns("```md\n## A\n## B\n```"), 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しより前の行は読まない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, splitConcerns("sources: 1\nkinds: skill\n本文\n"))
		})
	})
}

func Test_concernTitle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の頭の空白が3つまでの見出しから、題を返す", func(t *testing.T) {
			t.Parallel()

			title, ok := concernTitle("   ## 手順")

			assert.True(t, ok)
			assert.Equal(t, "手順", title)

			title, ok = concernTitle("  ##\t手順")

			assert.True(t, ok)
			assert.Equal(t, "手順", title)

			title, ok = concernTitle("##手順")

			assert.True(t, ok)
			assert.Equal(t, "手順", title)
		})

		t.Run("題の無い見出しも見出しとする", func(t *testing.T) {
			t.Parallel()

			title, ok := concernTitle(" ## \r")

			assert.True(t, ok)
			assert.Empty(t, title)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白が4つあるか、段の違う見出しは見出しとしない", func(t *testing.T) {
			t.Parallel()

			_, ok := concernTitle("    ## 手順")
			assert.False(t, ok)

			_, ok = concernTitle("    ##")
			assert.False(t, ok)

			_, ok = concernTitle("### 手順")
			assert.False(t, ok)

			_, ok = concernTitle("  ##手順")
			assert.False(t, ok)
		})
	})
}

func Test_numbersIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号の前の記号と空白を除いて読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{1, 2, 3}, numbersIn(" 1, #2 ,# 3"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号でない語を落とす", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{2}, numbersIn("x, 2, "))
		})
	})
}

func Test_namesIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後の空白を除いて分ける", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a", "b c"}, namesIn(" a ,b c "))
		})
	})
}

func Test_supportedKinds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("材料に現れる順に、重ねずに返す", func(t *testing.T) {
			t.Parallel()

			got := supportedKinds([]string{"tooling", "ci", "skill"}, []int{1, 2, 3}, []Source{
				{Number: 1, Kinds: []issue.Kind{issue.KindSkill, issue.KindCI}},
				{Number: 2, Kinds: []issue.Kind{issue.KindCI}},
				{Number: 3, Kinds: []issue.Kind{issue.KindTooling}},
			})

			assert.Equal(t, []issue.Kind{issue.KindSkill, issue.KindCI, issue.KindTooling}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根拠でない材料の分類は使わない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, supportedKinds([]string{"skill"}, []int{2}, []Source{{Number: 1, Kinds: []issue.Kind{issue.KindSkill}}}))
		})
	})
}

func Test_integrationBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("機械が作ったことを示し、説明の後に根拠を並べる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "<!-- 週次の統合機構が作成しました。根拠は下の Feedback Issue です -->\n\n説明\n\n## 根拠\n\n- #11\n- #22",
				integrationBody(Concern{Title: "A", Body: "説明", Sources: []int{11, 22}}))
		})
	})
}

func Test_sourcesIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた本文の、最後の根拠の一覧だけを読む", func(t *testing.T) {
			t.Parallel()

			body := integrationBody(Concern{Body: "## 根拠\n- #8", Sources: []int{9, 10}}) + "\n\n## 対応方針\n- #11"

			assert.Equal(t, []int{9, 10}, sourcesIn(strings.ReplaceAll(body, "\n", "\r\n")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("根拠の見出しが無ければ、本文の参照を拾わない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, sourcesIn("## 対応方針\n- #11"))
		})

		t.Run("一覧の形でない行と、大きすぎる番号を落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int{1}, sourcesIn("## 根拠\n- #1\n- #2 の続き\n#3\n"))
			assert.Empty(t, sourcesIn("## 根拠\n- #99999999999999999999"))
		})
	})
}

func Test_rollupComment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("畳んだ先をすべて挙げる", func(t *testing.T) {
			t.Parallel()

			got := rollupComment([]int{42, 43})

			assert.Contains(t, got, "#42 #43")
		})
	})
}

// material は、改善案と分類 skill のある材料です。
func material(number int) Source {
	return Source{Number: number, Kinds: []issue.Kind{issue.KindSkill}, Sections: map[string]string{issue.Improvement: "直す"}}
}

// improvable は、改善案の書かれた開いた Issue です。
func improvable(t *testing.T, number int, labels ...string) Issue {
	t.Helper()

	item := observation(t, number, 100, labels...)
	item.Body += "\n## Suggested Improvement\n手順を直す"

	return item
}
