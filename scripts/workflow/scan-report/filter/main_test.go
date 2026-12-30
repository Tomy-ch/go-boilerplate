package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
