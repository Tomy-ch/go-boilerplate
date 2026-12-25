package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sometimes = "    if: github.actor == 'x'\n"
	scheduled = "    if: github.event_name == 'schedule'\n"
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
	})
}

func Test_workflowSet_inspect(t *testing.T) {
	t.Parallel()

	reason := map[string]string{"scan": "資格情報が要る"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必ず走る job と、ほかの job の後にだけ動く定期実行の job を通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    runs-on: x\n  notify:\n    needs: scan\n"+scheduled)
			assert.Empty(t, setOf(w).inspect(w, nil, nil))
		})

		t.Run("必ず走る job だけの workflow の呼び出しを通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  call:\n    uses: ./.github/workflows/b.yaml\n")
			assert.Empty(t, setOf(w, withJobs("b.yaml", "  scan:\n    runs-on: x\n")).inspect(w, nil, nil))
		})

		t.Run("呼び出す workflow の飛ばされうる job は、呼び出す側の理由で通す", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    uses: ./.github/workflows/b.yaml\n")
			assert.Empty(t, setOf(w, withJobs("b.yaml", "  deep:\n"+sometimes)).inspect(w, reason, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない workflow を弾く", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "on:\n  pull_request:\n")
			problems := setOf(w).inspect(w, nil, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
		})

		t.Run("失敗しても成功になる job は、skippableJobs に理由があっても弾く", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    continue-on-error: true\n"+sometimes)
			problems := setOf(w).inspect(w, reason, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobTolerant)
			assert.Contains(t, problems[0].Error(), "a.yaml: scan")
		})

		t.Run("必ず走る job に残った skippableJobs を弾く", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  scan:\n    runs-on: x\n")
			problems := setOf(w).inspect(w, reason, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errSkipUnused)
		})

		t.Run("無い job を指す skippableJobs を弾く", func(t *testing.T) {
			t.Parallel()
			w := withJobs("a.yaml", "  build:\n    runs-on: x\n")
			problems := setOf(w).inspect(w, reason, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errSkipUnused)
			assert.Contains(t, problems[0].Error(), "scan")
		})
	})
}

func Test_workflowSet_skipProblems(t *testing.T) {
	t.Parallel()

	w := withJobs("a.yaml", "")
	callB := job{name: "call", calls: "./.github/workflows/b.yaml"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pull request の外でだけ動く job は、呼び出し先も見ない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, setOf(w).skipProblems(w, callB, jobSkip{cause: "x", elsewhere: true}, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("飛ばされうる job を、原因と直し方を添えて返す", func(t *testing.T) {
			t.Parallel()
			problems := setOf(w).skipProblems(w, job{name: "scan"}, jobSkip{cause: "原因"}, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobSkipped)
			assert.Contains(t, problems[0].Error(), "a.yaml: scan: 原因")
			assert.Contains(t, problems[0].Error(), "skippableJobs")
		})

		t.Run("呼び出し先の問題を、呼び出し先の名前で返す", func(t *testing.T) {
			t.Parallel()
			b := withJobs("b.yaml", "  deep:\n"+sometimes)
			problems := setOf(w, b).skipProblems(w, callB, jobSkip{}, []string{"a.yaml"})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobSkipped)
			assert.Contains(t, problems[0].Error(), "b.yaml: deep")
		})

		t.Run("別のリポジトリの workflow の呼び出しには理由を求める", func(t *testing.T) {
			t.Parallel()
			problems := setOf(w).skipProblems(w, job{name: "call", calls: "o/r/.github/workflows/b.yaml@v1"}, jobSkip{}, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobSkipped)
		})

		t.Run("無い workflow の呼び出しと、呼び出しの循環を弾く", func(t *testing.T) {
			t.Parallel()
			problems := setOf(w).skipProblems(w, callB, jobSkip{}, nil)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
			problems = setOf(w, withJobs("b.yaml", "")).skipProblems(w, callB, jobSkip{}, []string{"b.yaml", "a.yaml"})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errJobForm)
		})
	})
}

func Test_skippedJob(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow と job と原因、理由を書く場所を伝える", func(t *testing.T) {
			t.Parallel()
			err := skippedJob(workflow{name: "a.yaml"}, job{name: "scan"}, "原因")
			require.ErrorIs(t, err, errJobSkipped)
			assert.Contains(t, err.Error(), "a.yaml: scan: 原因")
			assert.Contains(t, err.Error(), declarationFile)
		})
	})
}

func Test_unusedSkip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow と job と原因、消す場所を伝える", func(t *testing.T) {
			t.Parallel()
			err := unusedSkip(workflow{name: "a.yaml"}, "scan", "原因")
			require.ErrorIs(t, err, errSkipUnused)
			assert.Contains(t, err.Error(), "a.yaml: scan: 原因")
			assert.Contains(t, err.Error(), declarationFile)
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

		t.Run("何も待たない定期実行の job は、主の検査が飛ばされたものと数える", func(t *testing.T) {
			t.Parallel()
			skip := newJobGraph([]job{{name: "a", condition: scheduleOnly}}).skip("a")
			assert.False(t, skip.elsewhere)
			assert.NotEmpty(t, skip.cause)
		})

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
