package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_rule_matches(t *testing.T) {
	t.Parallel()

	const uri = "report"
	branches := rule{
		URI: uri, Message: "summary",
		Branches: []string{"release/a", "release/b"},
		Warnings: []string{"warn {branch}", "other {branch}"},
	}
	review := rule{URI: uri, MessagePattern: "0/[1-9][0-9]*"}
	exact := rule{URI: uri, Message: "message", PrimaryLocationLineHash: "hash"}

	for _, tc := range []struct {
		name    string
		rule    rule
		message string
		want    bool
	}{
		{"登録済みの警告だけなら順序を問わない", branches, "summary\nother release/b\nwarn release/a", true},
		{"警告がない場合は報告する", branches, "summary", false},
		{"未登録のブランチが混ざれば報告する", branches, "summary\nwarn release/a\nwarn release/c", false},
		{"要約が異なれば報告する", branches, "changed\nwarn release/a", false},
		{"可変部分が一致する", review, "0/12", true},
		{"部分一致は報告する", review, "10/12", false},
		{"末尾に別の行があれば報告する", review, "0/12\nextra", false},
		{"不正なパターンでは除外しない", rule{URI: uri, MessagePattern: "["}, "x", false},
		{"メッセージが未定義なら除外しない", rule{URI: uri}, "", false},
		{"メッセージと指紋が一致する", exact, "message", true},
		{"同じ指紋でも文面が変われば報告する", exact, "changed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const suffix = "\nend"
			f := finding{URI: uri, Message: tc.message + suffix, PrimaryLocationLineHash: "hash"}
			assert.Equal(t, tc.want, tc.rule.matches(f, suffix))
		})
	}
}

func Test_rule_acceptsWarnings(t *testing.T) {
	t.Parallel()

	r := rule{
		Branches: []string{"release/a", "release/b"},
		Warnings: []string{"warn {branch}", "other {branch}"},
	}
	for _, tc := range []struct {
		name  string
		lines string
		want  bool
	}{
		{"登録済みの組み合わせだけなら順序を問わない", "other release/b\nwarn release/a", true},
		{"未登録の警告が混ざれば除外しない", "warn release/a\nnew release/a", false},
		{"未登録のブランチが混ざれば除外しない", "warn release/a\nwarn release/c", false},
		{"空行が混ざれば除外しない", "warn release/a\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, r.acceptsWarnings(tc.lines))
		})
	}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("入力順に一致と不一致を返す", func(t *testing.T) {
		t.Parallel()
		const input = `{"rules":{"known":{"uri":"a","message":"text"}},"findings":[
			{"ruleId":"unknown","uri":"a","message":"text"},
			{"ruleId":"known","uri":"a","message":"text"},
			{"ruleId":"known","uri":"b","message":"text"}
		]}`
		var out bytes.Buffer
		require.NoError(t, run(strings.NewReader(input), &out))
		assert.JSONEq(t, "[false,true,false]", out.String())
	})

	t.Run("定義に未知の項目があれば判定結果を出さない", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		err := run(strings.NewReader(`{"rules":{"known":{"typo":"value"}}}`), &out)
		require.Error(t, err)
		assert.Empty(t, out.String())
	})
}
