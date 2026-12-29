package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func sampleRules() rules {
	return rules{
		label:      "sample output",
		sourceName: "the source",
		command:    "make sample",
		source:     regexp.MustCompile(`^src/`),
		generated:  regexp.MustCompile(`^src/gen/`),
		generator:  regexp.MustCompile(`^tool/`),
	}
}

func Test_classify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("源と生成器と生成物が変わっていれば、源とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, causeSource, classify(sampleRules(), []string{"src/a", "tool/a", "src/gen/a"}, []drift{{status: "M", path: "src/gen/a"}}))
		})

		t.Run("生成器と生成物が変わっていれば、生成器とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, causeGenerator, classify(sampleRules(), []string{"src/gen/a", "tool/a"}, []drift{{status: "M", path: "src/gen/a"}}))
		})

		t.Run("差分の出た生成物だけが変わっていれば、一覧の 2 件目でも生成物とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeArtifact,
				classify(
					sampleRules(),
					[]string{"README.md", "src/gen/b"},
					[]drift{{status: "M", path: "src/gen/a"}, {status: "M", path: "src/gen/b"}},
				),
			)
		})

		t.Run("変わった生成物に差分が出ていなければ、PR の外とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, causeOutside, classify(sampleRules(), []string{"src/gen/b"}, []drift{{status: "M", path: "src/gen/a"}}))
		})

		t.Run("差分の出たファイルが変わっていても、生成物でなければ PR の外とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, causeOutside, classify(sampleRules(), []string{"other/a"}, []drift{{status: "M", path: "other/a"}}))
		})

		t.Run("何も変わっていなければ、PR の外とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, causeOutside, classify(sampleRules(), []string{}, []drift{{status: "M", path: "src/gen/a"}}))
		})
	})
}

func Test_describe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("差分が無ければ、無いことだけを書く", func(t *testing.T) {
			t.Parallel()

			title, body := describe(sampleRules(), causeOutside, nil)

			assert.Equal(t, "## ✅ No differences in sample output were detected", title)
			assert.Equal(t, "No differences in sample output were detected.\n", body)
		})

		t.Run("差分が在れば、原因、補足、一覧の順に並べる", func(t *testing.T) {
			t.Parallel()

			want := sampleRules()
			want.note = "Extra note."

			title, body := describe(want, causeSource, []drift{{status: "M", path: "src/gen/a"}})

			assert.Equal(t, "## 🧾 Differences in sample output have been detected", title)
			assert.Equal(t, "This PR changes the source, but the committed output does not match it. "+
				"Run `make sample` locally and commit the changes.\n\nExtra note.\n\n```text\nM src/gen/a\n```\n", body)
		})

		t.Run("削除が一覧の最後に在っても、消すように 1 回だけ書く", func(t *testing.T) {
			t.Parallel()

			_, body := describe(sampleRules(), causeSource, []drift{
				{status: "A", path: "src/gen/a"}, {status: "M", path: "src/gen/b"}, {status: "D", path: "src/gen/c"},
			})

			assert.Equal(t, 1, strings.Count(body, "no generator writes it any more"))
			assert.Contains(t, body, "A src/gen/a\nM src/gen/b\nD src/gen/c\n")
		})
	})
}

func Test_explain(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("原因が不明なら、不明と書く", func(t *testing.T) {
			t.Parallel()

			title, text := explain(causeUnknown)

			assert.Equal(t, "## 🧾 Differences in %LABEL% have been detected", title)
			assert.Contains(t, text, "the cause is unknown")
			assert.Contains(t, text, "%COMMAND%")
			assert.NotContains(t, text, "hand-edited")
		})

		t.Run("源の変更なら、源と書く", func(t *testing.T) {
			t.Parallel()

			title, text := explain(causeSource)

			assert.Equal(t, "## 🧾 Differences in %LABEL% have been detected", title)
			assert.Contains(t, text, "This PR changes %SOURCE%")
			assert.Contains(t, text, "%COMMAND%")
			assert.NotContains(t, text, "hand-edited")
		})

		t.Run("生成器の変更なら、生成の仕方と書く", func(t *testing.T) {
			t.Parallel()

			title, text := explain(causeGenerator)

			assert.Equal(t, "## 🧾 Differences in %LABEL% have been detected", title)
			assert.Contains(t, text, "changes how the output is generated")
			assert.Contains(t, text, "%COMMAND%")
			assert.NotContains(t, text, "hand-edited")
		})

		t.Run("生成物だけの変更なら、手で直さないように書く", func(t *testing.T) {
			t.Parallel()

			title, text := explain(causeArtifact)

			assert.Equal(t, "## ✋ %LABEL% does not match its generator", title)
			assert.Contains(t, text, "must not be hand-edited")
			assert.Contains(t, text, "%COMMAND%")
			assert.Contains(t, text, "Discard the edit")
		})

		t.Run("PR の外なら、base の取り込みも案内する", func(t *testing.T) {
			t.Parallel()

			title, text := explain(causeOutside)

			assert.Equal(t, "## ⚠️ Drift in %LABEL% detected (source unchanged)", title)
			assert.Contains(t, text, "merge the base")
			assert.Contains(t, text, "%COMMAND%")
			assert.NotContains(t, text, "hand-edited")
		})
	})
}

func Test_fencedList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスにバッククォートが無ければ、3 つのフェンスで囲む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "```text\nA a\n```", fencedList([]drift{{status: "A", path: "a"}}))
		})

		t.Run("パスにバッククォートが 3 つ続けば、4 つのフェンスで囲む", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "````text\nA a/```b\n````", fencedList([]drift{{status: "A", path: "a/```b"}}))
		})

		t.Run("一覧が上限ちょうどなら、すべて残す", func(t *testing.T) {
			t.Parallel()

			row := drift{status: "M", path: strings.Repeat("a", 97)}

			got := fencedList(slices.Repeat([]drift{row}, listLimit/100))

			assert.Len(t, got, len("```text\n")+listLimit+len("```"))
			assert.NotContains(t, got, "truncated")
		})

		t.Run("上限を 1 行超えたら、超えた行だけを落とし、投稿の上限の中でフェンスを閉じる", func(t *testing.T) {
			t.Parallel()

			const postLimit = 45000

			wide := drift{status: "M", path: strings.Repeat("値", 25) + strings.Repeat("`", 22)}

			got := fencedList(append(slices.Repeat([]drift{wide}, listLimit/100), drift{status: "M", path: "b"}))

			fence := strings.Repeat("`", 23)
			assert.Less(t, len(got), postLimit)
			assert.Equal(t, listLimit/100, strings.Count(got, "M "+wide.path+"\n"))
			assert.True(t, strings.HasPrefix(got, fence+"text\n"))
			assert.True(t, strings.HasSuffix(got, "\n... (file list truncated)\n"+fence))
		})
	})
}
