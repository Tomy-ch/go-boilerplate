package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	drifted := []drift{{status: "M", path: "src/gen/a"}}

	for name, tt := range map[string]struct {
		changed []string
		want    cause
	}{
		"正常系: 源が変わっていれば源とする":            {[]string{"src/a", "tool/a", "src/gen/a"}, causeSource},
		"正常系: 生成器と生成物が同時に変われば生成器とする":    {[]string{"src/gen/a", "tool/a"}, causeGenerator},
		"正常系: 差分の出た生成物だけが変われば生成物とする":    {[]string{"src/gen/a", "README.md"}, causeArtifact},
		"正常系: 差分の出ていない生成物の変更は、PR の外とする": {[]string{"src/gen/b"}, causeOutside},
		"正常系: 関係の無い変更だけなら PR の外とする":     {[]string{"README.md"}, causeOutside},
		"正常系: 何も変わっていなければ PR の外とする":     {nil, causeOutside},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, classify(sampleRules(), tt.changed, drifted))
		})
	}
}

func Test_describe(t *testing.T) {
	t.Parallel()

	t.Run("正常系: 差分が無ければ、無いことだけを書く", func(t *testing.T) {
		t.Parallel()

		title, body := describe(sampleRules(), causeOutside, nil)

		assert.Equal(t, "## ✅ No differences in sample output were detected", title)
		assert.Equal(t, "No differences in sample output were detected.\n", body)
	})

	t.Run("正常系: 原因、補足、一覧の順に並べる", func(t *testing.T) {
		t.Parallel()

		want := sampleRules()
		want.note = "Extra note."

		title, body := describe(want, causeSource, []drift{{status: "M", path: "src/gen/a"}})

		assert.Equal(t, "## 🧾 Differences in sample output have been detected", title)
		assert.Equal(t, "This PR changes the source, but the committed output does not match it. "+
			"Run `make sample` locally and commit the changes.\n\nExtra note.\n\n```text\nM src/gen/a\n```\n", body)
	})

	t.Run("正常系: 作り直しても現れないファイルが在れば、消すように書く", func(t *testing.T) {
		t.Parallel()

		_, body := describe(sampleRules(), causeSource, []drift{{status: "D", path: "src/gen/a"}})

		assert.Contains(t, body, "no generator writes it any more")
		assert.Contains(t, body, "D src/gen/a\n")
	})
}

func Test_explain(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		why  cause
		text string
	}{
		"正常系: 不明なら、不明と書く":            {causeUnknown, "the cause is unknown"},
		"正常系: 源の変更なら、作り直しを求める":       {causeSource, "This PR changes %SOURCE%"},
		"正常系: 生成器の変更なら、生成器と書く":       {causeGenerator, "changes how the output is generated"},
		"正常系: 生成物だけの変更なら、手で直さないよう書く": {causeArtifact, "must not be hand-edited"},
		"正常系: PR の外なら、base も挙げる":     {causeOutside, "merge the base"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			title, text := explain(tt.why)

			assert.True(t, strings.HasPrefix(title, "## "))
			assert.Contains(t, text, tt.text)
			assert.Contains(t, text, "%COMMAND%")
			assert.Equal(t, tt.why == causeArtifact, strings.Contains(text, "hand-edited"))
		})
	}
}

func Test_fencedList(t *testing.T) {
	t.Parallel()

	t.Run("正常系: パスの中のバッククォートより長いフェンスで囲む", func(t *testing.T) {
		t.Parallel()

		got := fencedList([]drift{{status: "A", path: "a/````b"}})

		assert.Equal(t, "`````text\nA a/````b\n`````", got)
	})

	t.Run("正常系: 多バイトの長い一覧は行の境目で切り、投稿の上限の中でフェンスを閉じる", func(t *testing.T) {
		t.Parallel()

		const postLimit = 45000

		row := drift{status: "M", path: strings.Repeat("値", 60) + "/" + strings.Repeat("`", 200)}
		got := fencedList(slices.Repeat([]drift{row}, 1000))

		lines := strings.Split(got, "\n")
		fence := strings.Repeat("`", 201)

		require.Greater(t, len(lines), 3)
		assert.Less(t, len(got), postLimit)
		assert.Equal(t, fence+"text", lines[0])
		assert.Equal(t, fence, lines[len(lines)-1])
		assert.Equal(t, "... (file list truncated)", lines[len(lines)-2])
		assert.Equal(t, "M "+row.path, lines[len(lines)-3])
	})
}
