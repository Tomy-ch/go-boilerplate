package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sometimes = "    if: github.actor == 'x'\n"
	scheduled = "    if: github.event_name == 'schedule'\n"
	callsB    = "  scan:\n    uses: ./.github/workflows/b.yaml\n"
	withMise  = "  deep:\n    steps:\n      - uses: ./.github/actions/setup-mise\n"
)

func withJobs(name, jobs string) workflow {
	return newWorkflow(name, "on:\n  pull_request:\n\njobs:\n"+jobs)
}

func setOf(all ...workflow) workflowSet {
	set := workflowSet{}
	for _, w := range all {
		set[w.name] = w
	}
	return set
}

func Test_declarations_inspectJobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無い workflow と、workflow の無い宣言は見ない", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, alwaysA)
			assert.Empty(t, decls.inspectJobs([]workflow{withJobs("other.yaml", "  scan:\n"+sometimes)}))
		})

		t.Run("宣言に理由のある job を通す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, `{"name": "a", "workflow": "a.yaml", "always": "x", "skippableJobs": {"scan": "資格情報が要る"}}`)
			assert.Empty(t, decls.inspectJobs([]workflow{withJobs("a.yaml", "  scan:\n"+sometimes)}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言した workflow の飛ばされうる job を返す", func(t *testing.T) {
			t.Parallel()
			problems := mustParse(t, alwaysA).inspectJobs([]workflow{withJobs("a.yaml", "  scan:\n"+sometimes)})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobSkipped)
		})

		t.Run("宣言した workflow の、mise の設定に当たらない paths を返す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, `{"name": "a", "workflow": "a.yaml", "paths": [".github/workflows/a.yaml"]}`)
			problems := decls.inspectJobs([]workflow{withJobs("a.yaml", callsB), withJobs("b.yaml", withMise)})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errMiseUnwatched)
		})
	})
}

func Test_workflowSet_inspectMise(t *testing.T) {
	t.Parallel()

	const self = ".github/workflows/a.yaml"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mise の設定のどちらかに当たる paths を通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", withMise)
			assert.Empty(t, setOf(w).inspectMise(w, newCheck(t, self, "mise.toml")))
			assert.Empty(t, setOf(w).inspectMise(w, newCheck(t, self, ".github/actions/setup-mise/**")))
		})

		t.Run("paths の無い検査と、setup-mise を使わない検査には、mise の設定を求めない", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", withMise)
			assert.Empty(t, setOf(w).inspectMise(w, &prCheck{always: "x"}))
			w = withJobs("a.yaml", callsB)
			assert.Empty(t, setOf(w, withJobs("b.yaml", "  deep:\n    runs-on: x\n")).inspectMise(w, newCheck(t, self)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("setup-mise を使うのに mise の設定に当たらない paths を報告する", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", withMise)
			problems := setOf(w).inspectMise(w, newCheck(t, self))
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errMiseUnwatched)
			assert.Contains(t, problems[0].Error(), "a.yaml")
			assert.NotContains(t, problems[0].Error(), "呼び出し")
		})

		t.Run("呼び出す workflow が setup-mise を使うときは、呼び出す側を、使っている workflow の名前を添えて報告する", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", callsB)
			problems := setOf(w, withJobs("b.yaml", withMise)).inspectMise(w, newCheck(t, self))
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errMiseUnwatched)
			assert.Contains(t, problems[0].Error(), "a.yaml（呼び出しの先の b.yaml が使っています）")
		})
	})
}

func Test_workflowSet_miseUser(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("何段先の呼び出しでも、呼び出しの前に別の job があっても、setup-mise を使う workflow の名前を返す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  first:\n    runs-on: x\n"+callsB)
			b := withJobs("b.yaml", "  next:\n    uses: ./.github/workflows/c.yaml\n")
			user, found := setOf(w, b, withJobs("c.yaml", withMise)).miseUser(w, nil)
			assert.True(t, found)
			assert.Equal(t, "c.yaml", user)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("job を読めない workflow でも、setup-mise を使っていれば見つける", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "      - uses: ./.github/actions/setup-mise")
			user, found := setOf(w).miseUser(w, nil)
			assert.True(t, found)
			assert.Equal(t, "a.yaml", user)
		})

		t.Run("job を読めないか、無いか循環している呼び出しは、使っていないものとして終わる", func(t *testing.T) {
			t.Parallel()
			unread := newWorkflow("a.yaml", "on:\n  pull_request:\n")
			_, found := setOf(unread).miseUser(unread, nil)
			assert.False(t, found)

			w := withJobs("a.yaml", callsB)
			_, found = setOf(w).miseUser(w, nil)
			assert.False(t, found)

			_, found = setOf(w, withJobs("b.yaml", "  back:\n    uses: ./.github/workflows/a.yaml\n")).miseUser(w, nil)
			assert.False(t, found)
		})
	})
}

func Test_workflowSet_inspect(t *testing.T) {
	t.Parallel()

	reason := map[string]string{"scan": "資格情報が要る"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必ず走る job だけの workflow を通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    runs-on: x\n")
			assert.Empty(t, setOf(w).inspect(w, nil))
		})

		t.Run("呼び出す workflow の飛ばされうる job は、呼び出す側の job の理由で通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    uses: ./.github/workflows/b.yaml\n")
			assert.Empty(t, setOf(w, withJobs("b.yaml", "  deep:\n"+sometimes)).inspect(w, reason))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("飛ばされうる job を、原因と理由を書く場所を添えて返す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n"+sometimes)
			problems := setOf(w).inspect(w, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobSkipped)
			assert.Contains(t, problems[0].Error(), "a.yaml: scan: if: github.actor == 'x'")
			assert.Contains(t, problems[0].Error(), "a.yaml の skippableJobs に scan の理由")
		})

		t.Run("失敗しても成功になる job は、呼び出し先にあっても、理由では通さない", func(t *testing.T) {
			t.Parallel()
			tolerant := "  scan:\n    continue-on-error: true\n" + sometimes
			w := withJobs("a.yaml", tolerant)
			problems := setOf(w).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobTolerant)
			w = withJobs("a.yaml", "  scan:\n    uses: ./.github/workflows/b.yaml\n")
			problems = setOf(w, withJobs("b.yaml", tolerant)).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobTolerant)
			assert.Contains(t, problems[0].Error(), "b.yaml: scan")
		})

		t.Run("何も待たずに pull request の外でだけ動く job は、呼び出し先にあっても、理由では通さない", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n"+scheduled)
			problems := setOf(w).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobElsewhere)
			assert.Contains(t, problems[0].Error(), "a.yaml: scan")
			w = withJobs("a.yaml", "  scan:\n    uses: ./.github/workflows/b.yaml\n")
			problems = setOf(w, withJobs("b.yaml", "  deep:\n"+scheduled)).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobElsewhere)
			assert.Contains(t, problems[0].Error(), "b.yaml: deep")
		})

		t.Run("別のリポジトリの workflow の呼び出しは、理由では通さない", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    uses: o/r/.github/workflows/b.yaml@v1\n")
			problems := setOf(w).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobUnread)
		})

		t.Run("必ず走る job と無い job に書いた理由を、名前の順に弾く", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    runs-on: x\n")
			problems := setOf(w).inspect(w, map[string]string{"scan": "x", "gone": "x"})
			require.Len(t, problems, 2)
			require.ErrorIs(t, problems[0], errSkipUnused)
			assert.Contains(t, problems[0].Error(), "a.yaml: gone")
			assert.Contains(t, problems[1].Error(), "a.yaml: scan")
		})

		t.Run("読めない workflow か、それを呼び出す workflow では、理由が余っているとは言わない", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "on:\n  pull_request:\n")
			problems := setOf(w).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
			w = withJobs("a.yaml", "  scan:\n    uses: ./.github/workflows/b.yaml\n")
			problems = setOf(w, newWorkflow("b.yaml", "on:\n  workflow_call:\n")).inspect(w, reason)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
		})
	})
}

func Test_workflowSet_examine(t *testing.T) {
	t.Parallel()

	const callB = "    uses: ./.github/workflows/b.yaml\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("飛ばされうる job だけを、原因とともに返す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  build:\n    runs-on: x\n  scan:\n"+sometimes)
			skippable, problems := setOf(w).examine(w, nil)
			assert.Empty(t, problems)
			assert.Equal(t, []skippableJob{{job: "scan", cause: "if: github.actor == 'x'"}}, skippable)
		})

		t.Run("pull request の外でだけ動く job は、呼び出し先も見ない", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    runs-on: x\n  notify:\n    needs: scan\n"+scheduled+callB)
			skippable, problems := setOf(w, withJobs("b.yaml", "  deep:\n"+sometimes)).examine(w, nil)
			assert.Empty(t, problems)
			assert.Empty(t, skippable)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("飛ばされうる job の呼び出し先も調べ、両方の原因を返す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  call:\n"+sometimes+callB)
			b := withJobs("b.yaml", "  deep:\n    continue-on-error: true\n"+sometimes)
			skippable, problems := setOf(w, b).examine(w, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobTolerant)
			require.Len(t, skippable, 2)
			assert.Equal(t, "call", skippable[0].job)
			assert.Equal(t, "call", skippable[1].job)
			assert.Contains(t, skippable[1].cause, "b.yaml の deep")
		})

		t.Run("2 段先の飛ばされうる job を、呼び出しの順に並べて返す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  call:\n"+callB)
			b := withJobs("b.yaml", "  middle:\n    uses: ./.github/workflows/c.yaml\n")
			skippable, problems := setOf(w, b, withJobs("c.yaml", "  deep:\n"+sometimes)).examine(w, nil)
			assert.Empty(t, problems)
			require.Len(t, skippable, 1)
			assert.Equal(t, "call", skippable[0].job)
			assert.Contains(t, skippable[0].cause, "b.yaml の middle: 呼び出す c.yaml の deep: if:")
		})

		t.Run("互いに呼び出す workflow と、自分を呼び出す workflow を弾く", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  call:\n"+callB)
			b := withJobs("b.yaml", "  back:\n    uses: ./.github/workflows/a.yaml\n")
			_, problems := setOf(w, b).examine(w, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
			assert.Contains(t, problems[0].Error(), "b.yaml: back")
			self := withJobs("b.yaml", "  call:\n"+callB)
			_, problems = setOf(self).examine(self, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
		})
	})
}

func Test_workflowSet_examineCall(t *testing.T) {
	t.Parallel()

	w := workflow{name: "a.yaml"}
	callB := job{name: "call", calls: "./.github/workflows/b.yaml"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出し先の job が必ず走るなら、何も返さない", func(t *testing.T) {
			t.Parallel()
			skippable, problems := setOf(withJobs("b.yaml", "  deep:\n    runs-on: x\n")).examineCall(w, callB, nil)
			assert.Empty(t, problems)
			assert.Empty(t, skippable)
		})

		t.Run("呼び出し先の飛ばされうる job を、呼び出す側の job の名前で返す", func(t *testing.T) {
			t.Parallel()
			skippable, problems := setOf(withJobs("b.yaml", "  deep:\n"+sometimes)).examineCall(w, callB, nil)
			assert.Empty(t, problems)
			require.Len(t, skippable, 1)
			assert.Equal(t, "call", skippable[0].job)
			assert.Contains(t, skippable[0].cause, "b.yaml の deep: if:")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリの workflow の呼び出しを弾く", func(t *testing.T) {
			t.Parallel()
			call := job{name: "call", calls: "o/r/.github/workflows/b.yaml@v1"}
			skippable, problems := setOf().examineCall(w, call, nil)
			assert.Empty(t, skippable)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobUnread)
			assert.Contains(t, problems[0].Error(), "a.yaml: call: o/r/")
		})

		t.Run("無い workflow の呼び出しを弾く", func(t *testing.T) {
			t.Parallel()
			_, problems := setOf().examineCall(w, callB, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
			assert.Contains(t, problems[0].Error(), "a.yaml: call")
		})

		t.Run("呼び出しの途中にある workflow へ戻る呼び出しを弾く", func(t *testing.T) {
			t.Parallel()
			set := setOf(withJobs("b.yaml", "  deep:\n    runs-on: x\n"))
			_, problems := set.examineCall(w, callB, []string{"b.yaml", "a.yaml"})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
		})
	})
}

func Test_newJobGraph(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("job を名前で引けるようにする", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{{name: "a"}, {name: "b", calls: "x"}})
			assert.Equal(t, map[string]job{"a": {name: "a"}, "b": {name: "b", calls: "x"}}, graph.jobs)
		})
	})
}

func Test_jobGraph_skip(t *testing.T) {
	t.Parallel()

	const (
		pullRequestOnly = "github.event_name == 'pull_request'"
		scheduleOnly    = "github.event_name == 'schedule'"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必ず走る job だけを待つ job は飛ばされない", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{{name: "a"}, {name: "b", needs: []string{"a"}, condition: pullRequestOnly}})
			assert.Equal(t, jobSkip{}, graph.skip("b"))
		})

		t.Run("ほかの job を待つ定期実行の job は、pull request の外でだけ動く", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{{name: "a"}, {name: "b", needs: []string{"a"}, condition: scheduleOnly}})
			assert.True(t, graph.skip("b").elsewhere)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("飛ばされうる job を間接に待つ job も、飛ばされうると数える", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{
				{name: "c", needs: []string{"b"}, condition: pullRequestOnly},
				{name: "b", needs: []string{"a"}},
				{name: "a", condition: "github.actor == 'x'"},
			})
			assert.Contains(t, graph.skip("c").cause, "needs の b")
			assert.False(t, graph.skip("c").elsewhere)
		})

		t.Run("pull request で走らない job を待つ job も、飛ばされうると数える", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{
				{name: "a"},
				{name: "b", needs: []string{"a"}, condition: scheduleOnly},
				{name: "c", needs: []string{"b"}},
			})
			assert.Contains(t, graph.skip("c").cause, "needs の b")
			assert.False(t, graph.skip("c").elsewhere)
		})

		t.Run("無い job を待つ job と、互いに待つ job を飛ばされうると数える", func(t *testing.T) {
			t.Parallel()
			graph := newJobGraph([]job{
				{name: "a", needs: []string{"gone"}},
				{name: "b", needs: []string{"c"}},
				{name: "c", needs: []string{"b"}},
			})
			assert.NotEmpty(t, graph.skip("a").cause)
			assert.NotEmpty(t, graph.skip("b").cause)
		})
	})
}

func Test_classify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件が無いか、pull request だけを求めるなら必ず走る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, jobSkip{}, classify(""))
			assert.Equal(t, jobSkip{}, classify("github.event_name == 'pull_request'"))
			assert.Equal(t, jobSkip{}, classify("${{ github.event_name == 'pull_request' }}"))
		})

		t.Run("ほかの event を必ず求めるなら、pull request の外でだけ動く", func(t *testing.T) {
			t.Parallel()
			assert.True(t, classify("github.event_name == 'push'").elsewhere)
			assert.True(t, classify("github.event_name != 'pull_request' && github.ref_name == 'x'").elsewhere)
			assert.True(t, classify("${{ always() && github.event_name == 'schedule' && (a || b) }}").elsewhere)
			assert.True(t, classify("github.event_name == 'pull_request_target'").elsewhere)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pull request でも走りうる条件を、外でだけ動くと数えない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, classify("github.event_name == 'schedule' || github.actor == 'x'").elsewhere)
			assert.False(t, classify("github.event_name != 'schedule'").elsewhere)
			assert.False(t, classify("!(github.event_name == 'schedule')").elsewhere)
			assert.False(t, classify("github.event_name == 'pull_request' && github.actor == 'x'").elsewhere)
			assert.False(t, classify("github.event_name == 'push' && ${{ x }}").elsewhere)
		})

		t.Run("必ず走るとは言えない条件を、原因として返す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, classify("github.event_name == 'pull_request' && github.actor == 'x'").cause, "github.actor")
			assert.Contains(t, classify("github.event_name != 'schedule'").cause, "schedule")
		})
	})
}

func Test_unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全体を包む ${{ }} だけを外す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a && b", unwrap("${{ a && b }}"))
			assert.Equal(t, "a && b", unwrap("a && b"))
			assert.Equal(t, "a && ${{ b }}", unwrap("a && ${{ b }}"))
			assert.Equal(t, "${{ a }} && b", unwrap("${{ a }} && b"))
		})
	})
}

func Test_conjuncts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("括弧と引用符の外の && で分ける", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a", "(b && c)", "d == '&& ('", "e"}, conjuncts("a && (b && c) && d == '&& (' && e"))
			assert.Equal(t, []string{"(a || b)", "c"}, conjuncts("(a || b) && c"))
			assert.Equal(t, []string{"a"}, conjuncts("a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("括弧の外に || があるか、一部だけを ${{ }} で包んだ式からは何も返さない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, conjuncts("a && b || c"))
			assert.Empty(t, conjuncts("a && ${{ b }}"))
			assert.Empty(t, conjuncts("a }} && ${{ b"))
		})
	})
}

func Test_workflow_jobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("job を書いた順に読む", func(t *testing.T) {
			t.Parallel()
			got, err := withJobs("a.yaml", "  b:\n    runs-on: x\n  a:\n    needs: b\n"+scheduled).jobs()
			require.NoError(t, err)
			assert.Equal(t, []job{{name: "b"}, {name: "a", needs: []string{"b"}, condition: "github.event_name == 'schedule'"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない job を名指しする", func(t *testing.T) {
			t.Parallel()
			_, err := withJobs("a.yaml", "  scan:\n    if: >-\n      true\n").jobs()
			require.ErrorIs(t, err, errJobForm)
			assert.Contains(t, err.Error(), "a.yaml: scan")
		})

		t.Run("jobs の無い workflow を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := newWorkflow("a.yaml", "on:\n  push:\n").jobs()
			require.ErrorIs(t, err, errJobForm)
		})
	})
}

func Test_workflow_jobFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントと空行を除き、キーごとに値の行を集める", func(t *testing.T) {
			t.Parallel()
			names, fields, err := withJobs("a.yaml",
				"  # 説明\n  scan: # 主の検査\n\n    needs:\n    - a\n      # 説明\n      - b\n"+
					"    if: x # 説明\n    steps:\n      - run: |\n          if: y\n").jobFields()
			require.NoError(t, err)
			assert.Equal(t, []string{"scan"}, names)
			assert.Equal(t, []jobFields{{"needs": {"", "- a", "- b"}, "if": {"x"}, "steps": {"", "- run: |", "if: y"}}}, fields)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行にまとめた jobs と job を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "jobs: {scan: {if: false}}\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
			_, _, err = withJobs("a.yaml", "  scan: {if: false}\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
		})

		t.Run("想定と違う字下げと、引用符で囲んだキーを弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := withJobs("a.yaml", "    scan:\n        if: false\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
			_, _, err = withJobs("a.yaml", "  scan:\n      if: false\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
			_, _, err = withJobs("a.yaml", "  scan:\n    runs-on: x\n    \"if\": false\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
			_, _, err = withJobs("a.yaml", "  build:\n    runs-on: x\n  scan:\n      if: false\n").jobFields()
			require.ErrorIs(t, err, errJobForm)
		})

		t.Run("job の無い jobs を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := withJobs("a.yaml", "").jobFields()
			require.ErrorIs(t, err, errJobForm)
		})
	})
}

func Test_jobFields_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーごとの欄へ載せる", func(t *testing.T) {
			t.Parallel()
			got, err := jobFields{"if": {"x"}, "uses": {"./b.yaml"}, "needs": {"a"}, "continue-on-error": {"true"}}.read("scan")
			require.NoError(t, err)
			assert.Equal(t, job{name: "scan", condition: "x", needs: []string{"a"}, calls: "./b.yaml", tolerates: true}, got)
		})

		t.Run("continue-on-error は false だけを、失敗を隠さないものと数える", func(t *testing.T) {
			t.Parallel()
			got, err := jobFields{"continue-on-error": {"false"}}.read("scan")
			require.NoError(t, err)
			assert.False(t, got.tolerates)
			got, err = jobFields{"continue-on-error": {"${{ matrix.experimental }}"}}.read("scan")
			require.NoError(t, err)
			assert.True(t, got.tolerates)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない値をどのキーでも弾く", func(t *testing.T) {
			t.Parallel()
			_, err := jobFields{"if": {">-", "true"}}.read("scan")
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"uses": {""}}.read("scan")
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"continue-on-error": {">-", "true"}}.read("scan")
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"needs": {""}}.read("scan")
			require.ErrorIs(t, err, errJobForm)
		})
	})
}

func Test_jobFields_scalar(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符を外して返し、キーが無ければ空にする", func(t *testing.T) {
			t.Parallel()
			got, err := jobFields{"if": {`"x"`}}.scalar("if")
			require.NoError(t, err)
			assert.Equal(t, "x", got)
			got, err = jobFields{}.scalar("if")
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の値と複数行の値を、キーの名前つきで弾く", func(t *testing.T) {
			t.Parallel()
			_, err := jobFields{"if": {""}}.scalar("if")
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"if": {"a &&", "b"}}.scalar("if")
			require.ErrorIs(t, err, errJobForm)
			assert.Contains(t, err.Error(), "if")
		})
	})
}

func Test_jobFields_needs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーが無ければ何も待たない", func(t *testing.T) {
			t.Parallel()
			got, err := jobFields{}.needs()
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("1 つの名前と 2 通りの一覧を読む", func(t *testing.T) {
			t.Parallel()
			got, err := jobFields{"needs": {"a"}}.needs()
			require.NoError(t, err)
			assert.Equal(t, []string{"a"}, got)
			got, err = jobFields{"needs": {"[a, 'b-c']"}}.needs()
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b-c"}, got)
			got, err = jobFields{"needs": {"", "- a", "- b"}}.needs()
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の値と、閉じていない一覧と、名前でない値を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := jobFields{"needs": {""}}.needs()
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"needs": {"[a,", "b]"}}.needs()
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"needs": {"[a"}}.needs()
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"needs": {"[]"}}.needs()
			require.ErrorIs(t, err, errJobForm)
			_, err = jobFields{"needs": {"*anchor"}}.needs()
			require.ErrorIs(t, err, errJobForm)
		})
	})
}

func Test_unquote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全体を囲む引用符を外す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a == 'b'", unquote("'a == ''b'''"))
			assert.Equal(t, "a == 'b'", unquote(`"a == 'b'"`))
		})

		t.Run("囲まれていない値と、逆斜線を含む値はそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a == 'b'", unquote("a == 'b'"))
			assert.Equal(t, `"a`, unquote(`"a`))
			assert.Equal(t, "'", unquote("'"))
			assert.Equal(t, `"a\n"`, unquote(`"a\n"`))
			assert.Empty(t, unquote(""))
		})
	})
}
