package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testConcurrency = "concurrency:\n  group: ${{ github.workflow }}-${{ github.ref }}\n  cancel-in-progress: true\n"

func newWorkflow(name, body string) workflow {
	return workflow{name: name, path: name, lines: strings.Split(body, "\n")}
}

func triggeredBy(events string) workflow {
	return newWorkflow("a.yaml", "name: A\n"+runNameLine+"\n\non:\n"+events+"\n"+testConcurrency)
}

func aWorkflow(paths ...string) workflow {
	return triggeredBy("  pull_request:\n    paths:\n" + strings.Join(paths, "") + "  workflow_dispatch:\n")
}

func newCheck(t *testing.T, paths ...string) *prCheck {
	t.Helper()
	c := &prCheck{paths: paths}
	require.NoError(t, c.validate())
	return c
}

func Test_declarations_plan(t *testing.T) {
	t.Parallel()

	const (
		declared = `{"name": "a", "workflow": "a.yaml", "paths": [".github/workflows/a.yaml", "go.mod"]}`
		alwaysB  = `{"name": "b", "workflow": "b.yaml", "always": "x"}`
	)
	inSync := aWorkflow("      - '.github/workflows/a.yaml'\n", "      - 'go.mod'\n")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言どおりなら変更も違反も無い", func(t *testing.T) {
			t.Parallel()
			changed, problems := mustParse(t, declared).plan([]workflow{inSync})
			assert.Empty(t, changed)
			assert.Empty(t, problems)
		})

		t.Run("ずれた workflow だけを宣言どおりに直して返す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, declared, alwaysB)
			b := newWorkflow("b.yaml", runNameLine+"\non:\n  pull_request:\n\n"+testConcurrency)
			changed, problems := decls.plan([]workflow{aWorkflow("      - 'go.sum'\n"), b})
			assert.Empty(t, problems)
			assert.Equal(t, []workflow{inSync}, changed)
		})

		t.Run("always の検査に残った paths を消して返す", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, alwaysA)
			changed, problems := decls.plan([]workflow{inSync})
			assert.Empty(t, problems)
			assert.Equal(t, []workflow{triggeredBy("  pull_request:\n  workflow_dispatch:\n")}, changed)
		})

		t.Run("gate と、pull request で起動しない workflow には宣言を求めない", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{
				inSync,
				newWorkflow(gateFile, "on:\n  pull_request:\n"),
				newWorkflow("nightly.yaml", "on:\n  schedule:\n"),
			})
			assert.Empty(t, problems)
		})

		t.Run("paths が宣言どおりでも、run-name の無い workflow は直して返す", func(t *testing.T) {
			t.Parallel()
			untitled := inSync
			untitled.lines = slices.DeleteFunc(slices.Clone(inSync.lines), func(line string) bool { return line == runNameLine })
			changed, problems := mustParse(t, declared).plan([]workflow{untitled})
			assert.Empty(t, problems)
			assert.Equal(t, []workflow{inSync}, changed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無い検査を、足す検査の例つきで報告する", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{inSync, newWorkflow("b.yaml", "on:\n  pull_request:\n")})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errNotDeclared)
			assert.Contains(t, problems[0].Error(), `"workflow": "b.yaml"`)
		})

		t.Run("workflow の無い宣言を報告する", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{newWorkflow("b.yaml", "on:\n  push:\n")})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errWorkflowGone)
			assert.Contains(t, problems[0].Error(), "a.yaml")
		})

		t.Run("pull request で起動しなくなった workflow の宣言を報告する", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{newWorkflow("a.yaml", "on:\n  push:\n")})
			require.Len(t, problems, 1)
			assert.ErrorIs(t, problems[0], errWorkflowGone)
		})

		t.Run("gate の宣言は workflow の無い宣言として報告する", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, `{"name": "gate", "workflow": "ci-gate.yaml", "always": "x"}`)
			_, problems := decls.plan([]workflow{newWorkflow(gateFile, "on:\n  pull_request:\n")})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errWorkflowGone)
			assert.Contains(t, problems[0].Error(), gateFile)
		})

		t.Run("読めない書き方は 1 件だけ報告し、宣言の側は責めない", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{newWorkflow("a.yaml", "on: pull_request\n")})
			require.Len(t, problems, 1)
			assert.ErrorIs(t, problems[0], errTriggerForm)
		})

		t.Run("宣言の無い検査が pull_request を ? で書いていれば報告する", func(t *testing.T) {
			t.Parallel()
			_, problems := mustParse(t, declared).plan([]workflow{inSync, newWorkflow("b.yaml", "on:\n  ? pull_request\n")})
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errTriggerForm)
			assert.Contains(t, problems[0].Error(), "b.yaml")
		})

		t.Run("複数の workflow の違反をまとめて報告する", func(t *testing.T) {
			t.Parallel()
			decls := mustParse(t, declared, alwaysB)
			_, problems := decls.plan([]workflow{
				newWorkflow("a.yaml", "on:\n  pull_request:\n"),
				newWorkflow("b.yaml", "on:\n  pull_request:\n"),
			})
			require.Len(t, problems, 2)
			require.ErrorIs(t, problems[0], errConcurrency)
			assert.Contains(t, problems[0].Error(), "a.yaml")
			require.ErrorIs(t, problems[1], errConcurrency)
			assert.Contains(t, problems[1].Error(), "b.yaml")
		})
	})
}

func Test_exampleCheck(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("そのまま貼れば自分の workflow に当たる宣言になる", func(t *testing.T) {
			t.Parallel()
			_, check, ok := strings.Cut(exampleCheck("b.yaml"), "\n")
			require.True(t, ok)
			assert.True(t, mustParse(t, check).checks["b.yaml"].watched.matches(".github/workflows/b.yaml"))
		})
	})
}

func Test_workflow_trigger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pull_request の中身の範囲を返す", func(t *testing.T) {
			t.Parallel()
			body := "on:\n  push:\n    paths:\n      - 'x'\n  pull_request:\n    paths:\n      - 'a'\n  schedule:\n"
			got, found, err := newWorkflow("a.yaml", body).trigger()
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, span{start: 5, end: 7}, got)
		})

		t.Run("on: の行末のコメントを無視して pull_request を見つける", func(t *testing.T) {
			t.Parallel()
			got, found, err := newWorkflow("a.yaml", "on: # note\n  pull_request:\n    paths:\n").trigger()
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, span{start: 2, end: 3}, got)
		})

		t.Run("pull_request_target は対象にしない", func(t *testing.T) {
			t.Parallel()
			_, found, err := newWorkflow("a.yaml", "on:\n  pull_request_target:\n").trigger()
			require.NoError(t, err)
			assert.False(t, found)
		})

		t.Run("1 つの別のイベントを同じ行に書いた workflow は対象にしない", func(t *testing.T) {
			t.Parallel()
			_, found, err := newWorkflow("a.yaml", "on: push\n").trigger()
			require.NoError(t, err)
			assert.False(t, found)
		})

		t.Run("別のイベントの一覧を同じ行に書いた workflow は対象にしない", func(t *testing.T) {
			t.Parallel()
			_, found, err := newWorkflow("a.yaml", "on: [push, workflow_dispatch]\n").trigger()
			require.NoError(t, err)
			assert.False(t, found)
		})

		t.Run("別のイベントの中に書いた、同じ名前のキーは対象にしない", func(t *testing.T) {
			t.Parallel()
			_, found, err := newWorkflow("a.yaml", "on:\n  workflow_dispatch:\n    inputs:\n      pull_request:\n").trigger()
			require.NoError(t, err)
			assert.False(t, found)
		})

		t.Run("コメントにした pull_request は対象にしない", func(t *testing.T) {
			t.Parallel()
			_, found, err := newWorkflow("a.yaml", "on:\n  # pull_request:\n  push:\n").trigger()
			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("on の無い workflow を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "name: A\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("1 行に畳んだ書き方を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on: [push, pull_request]\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("一覧で書いた pull_request を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n  - pull_request\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("値を同じ行に書いた pull_request を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n  pull_request: {}\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("字下げの違う pull_request を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n    pull_request:\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("アンカーの付いた on: を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on: &triggers\n  pull_request:\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("行をまたぐ一覧を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on: [push,\n  pull_request]\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("? で書いた pull_request を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n  push:\n  ? pull_request\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("エスケープを含むイベントの名前を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n  \"pull\\u005frequest\":\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("pull_request より後にある、読めないイベントも弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\n  pull_request:\n    paths:\n  <<: *events\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})

		t.Run("CRLF の改行を弾く", func(t *testing.T) {
			t.Parallel()
			_, _, err := newWorkflow("a.yaml", "on:\r\n  pull_request:\r\n").trigger()
			require.ErrorIs(t, err, errTriggerForm)
		})
	})
}

func Test_readEvent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("イベントの名前を返す", func(t *testing.T) {
			t.Parallel()
			event, readable := readEvent("  pull_request:")
			assert.True(t, readable)
			assert.Equal(t, "pull_request", event)
		})

		t.Run("別のイベントは、値を同じ行に書いていても読む", func(t *testing.T) {
			t.Parallel()
			event, readable := readEvent("  workflow_dispatch: {}")
			assert.True(t, readable)
			assert.Equal(t, "workflow_dispatch", event)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値を同じ行に書いた pull_request は読めない", func(t *testing.T) {
			t.Parallel()
			_, readable := readEvent("  pull_request: {}")
			assert.False(t, readable)
		})

		t.Run("キーの形でない行は読めない", func(t *testing.T) {
			t.Parallel()
			_, readable := readEvent("  ? pull_request")
			assert.False(t, readable)
		})
	})
}

func Test_workflow_block(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次の最上位のキーの手前までを返す", func(t *testing.T) {
			t.Parallel()
			got, found := newWorkflow("a.yaml", "name: A\non:\n  push:\n\n# note\n  schedule:\njobs:\n").block("on")
			assert.True(t, found)
			assert.Equal(t, span{start: 1, end: 6}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最上位に無いキーは見つからない", func(t *testing.T) {
			t.Parallel()
			_, found := newWorkflow("a.yaml", "jobs:\n  on:\n").block("on")
			assert.False(t, found)
		})
	})
}

func Test_workflow_triggerBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾の空行とコメントを範囲に含めない", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "    paths:\n\n      - 'a'\n\n  # note\n  push:\n")
			assert.Equal(t, span{start: 0, end: 3}, w.triggerBody(0, len(w.lines)))
		})

		t.Run("中身が無ければ空の範囲を返す", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "  pull_request:\n  push:\n    paths:\n")
			assert.Equal(t, span{start: 1, end: 1}, w.triggerBody(1, len(w.lines)))
		})
	})
}

func Test_stripComment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行全体と行末のコメントを落とし、字下げは残す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, stripComment("  # note"))
			assert.Equal(t, "  push:", stripComment("  push: # note"))
		})

		t.Run("値の途中の # は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "  - 'a#b'", stripComment("  - 'a#b'"))
		})
	})
}

func Test_workflow_inspect(t *testing.T) {
	t.Parallel()

	const self = ".github/workflows/a.yaml"
	inspect := func(t *testing.T, check *prCheck, body string) []error {
		t.Helper()
		w := newWorkflow("a.yaml", body)
		trigger, found, err := w.trigger()
		require.NoError(t, err)
		require.True(t, found)
		return w.inspect(check, trigger)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("規則を守る検査には違反を返さない", func(t *testing.T) {
			t.Parallel()
			body := "on:\n  pull_request:\n    branches:\n    paths:\n" + testConcurrency + "    uses: ./.github/actions/setup-mise\n"
			assert.Empty(t, inspect(t, newCheck(t, self, "mise.toml"), body))
			assert.Empty(t, inspect(t, newCheck(t, self, ".github/actions/setup-mise/**"), body))
		})

		t.Run("paths の無い検査には、当たるべきパスを求めない", func(t *testing.T) {
			t.Parallel()
			body := "on:\n  pull_request:\n" + testConcurrency + "    uses: ./.github/actions/setup-mise\n"
			assert.Empty(t, inspect(t, &prCheck{always: "x"}, body))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("types を名指しする", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n    types: [a]\n"+testConcurrency)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errTriggerKey)
			assert.Contains(t, problems[0].Error(), "types")
		})

		t.Run("paths-ignore を名指しする", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n    paths-ignore: [a]\n"+testConcurrency)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errTriggerKey)
			assert.Contains(t, problems[0].Error(), "paths-ignore")
		})

		t.Run("branches-ignore を名指しする", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n    branches-ignore: [a]\n"+testConcurrency)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errTriggerKey)
			assert.Contains(t, problems[0].Error(), "branches-ignore")
		})

		t.Run("自分の workflow に当たらない paths を報告する", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, "go.mod"), "on:\n  pull_request:\n"+testConcurrency)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errSelfUnwatched)
			assert.Contains(t, problems[0].Error(), "a.yaml")
		})

		t.Run("setup-mise を使うのに mise の設定に当たらない paths を報告する", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n"+testConcurrency+"    uses: ./.github/actions/setup-mise\n")
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errMiseUnwatched)
			assert.Contains(t, problems[0].Error(), "a.yaml")
		})

		t.Run("キーを引用符で囲んだ setup-mise でも、mise の設定に当たらない paths を報告する", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n"+testConcurrency+"      -  \"uses\": ./.github/actions/setup-mise\n")
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errMiseUnwatched)
		})

		t.Run("ref を比べるだけの group を報告する", func(t *testing.T) {
			t.Parallel()
			concurrency := "concurrency:\n  group: ${{ github.ref == 'x' }}\n  cancel-in-progress: true\n"
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n"+concurrency)
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errConcurrency)
		})

		t.Run("古い run を取り消さない検査を報告する", func(t *testing.T) {
			t.Parallel()
			problems := inspect(t, newCheck(t, self), "on:\n  pull_request:\n")
			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], errConcurrency)
		})
	})
}

func Test_workflow_usesMise(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("setup-mise を呼ぶステップを見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "      - uses: ./.github/actions/setup-mise # note").usesMise())
			assert.True(t, newWorkflow("a.yaml", "        uses: ./.github/actions/setup-mise").usesMise())
		})

		t.Run("引用符で囲んだ書き方も見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "      - uses: './.github/actions/setup-mise'").usesMise())
			assert.True(t, newWorkflow("a.yaml", "      - uses: \"./.github/actions/setup-mise/\"").usesMise())
		})

		t.Run("キーを引用符で囲んだ書き方と、- の後ろに空白を重ねた書き方も見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "      - \"uses\": ./.github/actions/setup-mise").usesMise())
			assert.True(t, newWorkflow("a.yaml", "      -   uses: ./.github/actions/setup-mise").usesMise())
		})

		t.Run("次の行に折り返した値も見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "      - uses: >-\n          ./.github/actions/setup-mise").usesMise())
		})

		t.Run("値をそのまま読めない uses は、使っているとみなす", func(t *testing.T) {
			t.Parallel()
			assert.True(t, newWorkflow("a.yaml", "      - uses: \"./.github/actions/setup\\u002dmise\"").usesMise())
			assert.True(t, newWorkflow("a.yaml", "      - uses:\n          \"./.github/actions/setup\\u002dmise\"").usesMise())
			assert.True(t, newWorkflow("a.yaml", "      - uses: &mise\n          \"./.github/actions/setup\\u002dmise\"").usesMise())
			assert.True(t, newWorkflow("a.yaml", "      - uses: *mise").usesMise())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントと、名前が続く別の action は数えない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, newWorkflow("a.yaml", "      # uses: ./.github/actions/setup-mise").usesMise())
			assert.False(t, newWorkflow("a.yaml", "      - uses: ./.github/actions/setup-mise-extra").usesMise())
			assert.False(t, newWorkflow("a.yaml", "      - uses: ./.github/actions/setup-mise.extra").usesMise())
		})

		t.Run("ほかの action と image は数えない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, newWorkflow("a.yaml", "      - uses: actions/checkout@3d3c42e5 # v7").usesMise())
			assert.False(t, newWorkflow("a.yaml", "      - uses: 'docker://a/b:1@sha256:0a'").usesMise())
		})

		t.Run("on の中に書いたパスは数えない", func(t *testing.T) {
			t.Parallel()
			body := "on:\n  workflow_dispatch:\n    inputs:\n      action:\n        default: ./.github/actions/setup-mise\njobs:\n"
			assert.False(t, newWorkflow("a.yaml", body).usesMise())
		})
	})
}

func Test_workflow_cancelsStaleRuns(t *testing.T) {
	t.Parallel()

	cancels := func(group, cancel string) bool {
		return newWorkflow("a.yaml", "concurrency:\n  group: "+group+"\n  cancel-in-progress: "+cancel+"\n").cancelsStaleRuns()
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ref ごとに取り消す書き方を認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, cancels("x-${{ github.ref }}", "true"))
			assert.True(t, cancels("x-${{ github.ref }}", "${{ github.event_name == 'pull_request' }}"))
		})

		t.Run("format で ref を埋め込む group を認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, cancels("${{ github.event_name == 'push' && 'x' || format('x-{0}', github.ref) }}", "true"))
			assert.True(t, cancels("${{ format('x-{0}', github.ref) }}", "true"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ref を含まない group を認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, cancels("${{ github.workflow }}", "true"))
			assert.False(t, cancels("x-${{ github.ref_name }}", "true"))
		})

		t.Run("式の外や文字列の中の github.ref は、ただの文字列なので認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, cancels("x-github.ref", "true"))
			assert.False(t, cancels("${{ github.workflow }}-github.ref", "true"))
			assert.False(t, cancels("${{ 'github.ref' }}", "true"))
			assert.False(t, cancels("'${{ ''github.ref'' }}'", "true"))
			assert.False(t, cancels("${{ format('{0}, github.ref)', github.job) }}", "true"))
		})

		t.Run("ref を比べるだけの group は、pull request どうしで同じ値になるので認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, cancels("${{ github.ref == 'refs/heads/main' }}", "true"))
		})

		t.Run("ref が値に入ると言い切れない式を認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, cancels("${{ github.event_name == 'pull_request' && 'x' || format('x-{0}', github.ref) }}", "true"))
			assert.False(t, cancels("${{ format('x', github.ref) }}", "true"))
			assert.False(t, cancels("${{ format('x-{{0}}', github.ref) }}", "true"))
			assert.False(t, cancels("${{ format('{0}-{1}', github.ref, github.job) }}", "true"))
		})

		t.Run("pull request で取り消さない書き方を認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, cancels("x-${{ github.ref }}", "false"))
			assert.False(t, cancels("x-${{ github.ref }}", "${{ github.event_name == 'push' }}"))
		})

		t.Run("concurrency が無いか、片方のキーだけなら認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, newWorkflow("a.yaml", "jobs:\n").cancelsStaleRuns())
			assert.False(t, newWorkflow("a.yaml", "concurrency:\n  group: ${{ github.ref }}\n").cancelsStaleRuns())
			assert.False(t, newWorkflow("a.yaml", "concurrency:\n  cancel-in-progress: true\n").cancelsStaleRuns())
		})
	})
}

func Test_workflow_rewrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("範囲の中だけを差し替え、元の行は変えない", func(t *testing.T) {
			t.Parallel()
			w := newWorkflow("a.yaml", "on:\n  pull_request:\n    paths:\n      - \"old\"\n  push:")
			before := strings.Join(w.lines, "\n")
			got := w.rewrite(&prCheck{paths: []string{"new"}}, span{start: 2, end: 4})
			assert.Equal(t, runNameLine+"\non:\n  pull_request:\n    paths:\n      - 'new'\n  push:", strings.Join(got.lines, "\n"))
			assert.Equal(t, before, strings.Join(w.lines, "\n"))
		})
	})
}

func Test_workflow_titled(t *testing.T) {
	t.Parallel()

	titled := func(body string) string { return strings.Join(newWorkflow("a.yaml", body).titled().lines, "\n") }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("name のすぐ後に足す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "# 説明\nname: A\n"+runNameLine+"\n\non:", titled("# 説明\nname: A\n\non:"))
		})

		t.Run("name が無ければ先頭に足す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, runNameLine+"\non:", titled("on:"))
		})

		t.Run("足した後の workflow は変えない", func(t *testing.T) {
			t.Parallel()
			once := titled("name: A\n\non:")
			assert.Equal(t, once, titled(once))
		})

		t.Run("複数行の別の run-name を置き換え、続く空行とコメントは残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "name: A\n"+runNameLine+"\n\n# 説明\non:",
				titled("name: A\nrun-name: >-\n  a\n  b\n\n# 説明\non:"))
		})

		t.Run("題の書式へ番号・base・起動の種類をこの順に渡し、PR 以外では workflow の名前にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "run-name: ${{ github.event.pull_request && format('pr={0} base={1} action={2}', "+
				"github.event.pull_request.number, github.base_ref, github.event.action) || github.workflow }}\non:", titled("on:"))
		})

		t.Run("name より前の run-name は name の直後へ移す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "name: A\n"+runNameLine+"\non:", titled("run-name: x\nname: A\non:"))
		})

		t.Run("最後の行の run-name も置き換える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "name: A\n"+runNameLine, titled("name: A\nrun-name: x"))
		})
	})
}

func Test_prCheck_render(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("branches、paths の順に書く", func(t *testing.T) {
			t.Parallel()
			c := &prCheck{paths: []string{"**.go"}, branches: []string{"develop"}}
			assert.Equal(t, []string{"    branches:", "      - develop", "    paths:", "      - '**.go'"}, c.render())
		})

		t.Run("記号を含む branch は引用符で囲む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"    branches:", "      - 'release/*'"}, (&prCheck{branches: []string{"release/*"}}).render())
		})

		t.Run("YAML が文字列と読まない branch は引用符で囲む", func(t *testing.T) {
			t.Parallel()
			c := &prCheck{branches: []string{"True", "null", "1.10"}}
			assert.Equal(t, []string{"    branches:", "      - 'True'", "      - 'null'", "      - '1.10'"}, c.render())
		})

		t.Run("always の検査には何も書かない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, (&prCheck{always: "x"}).render())
		})
	})
}

func Test_quote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中の引用符を重ねて書く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "'it''s'", quote("it's"))
		})
	})
}
