package main

import (
	"testing"
	"text/scanner"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_parseCodexRules(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("注釈を飛ばし、規則を並びのまま読む", func(t *testing.T) {
			t.Parallel()

			rules, line := parseCodexRules(`# 注釈 (
prefix_rule(
    pattern = ["make", ["serve", "tools"]], # "x"
    decision = "forbidden",
    match = ["make serve"],
)
prefix_rule(pattern = ["git"], decision = "allow")
`)
			assert.Zero(t, line)
			assert.Equal(t, []codexRule{
				{pattern: [][]string{{"make"}, {"serve", "tools"}}, forbidden: true},
				{pattern: [][]string{{"git"}}},
			}, rules)
		})

		t.Run("規則の無い内容からは何も返さない", func(t *testing.T) {
			t.Parallel()

			rules, line := parseCodexRules("# 注釈だけ")
			assert.Zero(t, line)
			assert.Empty(t, rules)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めない形があれば、読めた規則も返さず、その行を返す", func(t *testing.T) {
			t.Parallel()

			rules, line := parseCodexRules("prefix_rule(pattern = [\"make\"], decision = \"allow\")\n\nother_rule()\n")
			assert.Equal(t, 3, line)
			assert.Empty(t, rules)
		})

		t.Run("文字として読めない内容が注釈に在っても、その行を返す", func(t *testing.T) {
			t.Parallel()

			const rule = `prefix_rule(pattern = ["make"], decision = "allow")`
			for content, want := range map[string]int{"# \xff": 1, "# \xff\n" + rule: 1, rule + "\n# \xff\n": 2} {
				rules, line := parseCodexRules(content)
				assert.Equal(t, want, line, "%q", content)
				assert.Empty(t, rules)
			}
		})
	})
}

func Test_newCodexRuleParser(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の語を読んだ状態で返す", func(t *testing.T) {
			t.Parallel()

			parser := newCodexRuleParser("prefix_rule(")
			assert.Equal(t, rune(scanner.Ident), parser.token)
			assert.Equal(t, "prefix_rule", parser.TokenText())
		})
	})
}

func Test_codexRuleParser_advance(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続く注釈の行をまとめて飛ばす", func(t *testing.T) {
			t.Parallel()

			parser := newCodexRuleParser("a # b\n# c \"\n#\nd # e")
			parser.advance()
			assert.Equal(t, "d", parser.TokenText())
			parser.advance()
			assert.Equal(t, rune(scanner.EOF), parser.token)
		})
	})
}

func Test_codexRuleParser_accept(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("求めた語なら次へ進む", func(t *testing.T) {
			t.Parallel()

			parser := newCodexRuleParser("( a")
			assert.True(t, parser.accept('('))
			assert.Equal(t, "a", parser.TokenText())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う語なら進まない", func(t *testing.T) {
			t.Parallel()

			parser := newCodexRuleParser("( a")
			assert.False(t, parser.accept(')'))
			assert.Equal(t, '(', parser.token)
		})
	})
}

func Test_codexRuleParser_rule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾のカンマの有無によらず読み、規則の次へ進む", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{
				`prefix_rule(pattern = ["make"], decision = "allow") next`,
				`prefix_rule(pattern = ["make"], decision = "allow",) next`,
			} {
				parser := newCodexRuleParser(content)
				rule, ok := parser.rule()
				require.True(t, ok, content)
				assert.Equal(t, codexRule{pattern: [][]string{{"make"}}}, rule)
				assert.Equal(t, "next", parser.TokenText())
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("規則の形でなければ読まない", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{
				`other(pattern = ["make"], decision = "allow")`,
				`"prefix_rule"(pattern = ["make"], decision = "allow")`,
				`prefix_rule pattern`,
				`prefix_rule(["make"])`,
				`prefix_rule(pattern: ["make"])`,
				`prefix_rule(pattern = MAKE)`,
				`prefix_rule(pattern = ["make"] + REST)`,
				`prefix_rule(pattern = ["make"], decision = "allow"`,
				`prefix_rule(pattern = ["make"], decision = "allow",`,
				`prefix_rule(decision = "forbidden")`,
				`prefix_rule(pattern = ["make"], decide = "forbidden")`,
			} {
				_, ok := newCodexRuleParser(content).rule()
				assert.False(t, ok, content)
			}
		})
	})
}

func Test_codexRuleParser_value(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列と、入れ子の並びを読む", func(t *testing.T) {
			t.Parallel()

			value, ok := newCodexRuleParser(`["a", ["b\n",], []]`).value()
			require.True(t, ok)
			assert.Equal(t, ruleValue{isList: true, list: []ruleValue{
				{text: "a"}, {isList: true, list: []ruleValue{{text: "b\n"}}}, {isList: true},
			}}, value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列でも並びでもない形と、閉じていない形を読まない", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{`name`, `'a'`, `"a`, `"\d"`, `["a" "b"]`, `["a"`, `["a", name]`} {
				_, ok := newCodexRuleParser(content).value()
				assert.False(t, ok, content)
			}
		})
	})
}

func Test_newCodexRule(t *testing.T) {
	t.Parallel()

	pattern := ruleValue{isList: true, list: []ruleValue{{text: "make"}, {isList: true, list: []ruleValue{{text: "a"}}}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("forbidden だけを禁止とする", func(t *testing.T) {
			t.Parallel()

			for decision, forbidden := range map[string]bool{"forbidden": true, "prompt": false, "allow": false} {
				rule, ok := newCodexRule(map[string]ruleValue{"pattern": pattern, "decision": {text: decision}})
				require.True(t, ok)
				assert.Equal(t, codexRule{pattern: [][]string{{"make"}, {"a"}}, forbidden: forbidden}, rule, decision)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定が無いか、値を読み違えた規則を、禁止でないものとして通さない", func(t *testing.T) {
			t.Parallel()

			for _, decision := range []ruleValue{{}, {text: "forbid"}, {isList: true, list: []ruleValue{{text: "forbidden"}}}} {
				_, ok := newCodexRule(map[string]ruleValue{"pattern": pattern, "decision": decision})
				assert.False(t, ok)
			}
		})

		t.Run("並びが無い・空・深すぎる規則を受け取らない", func(t *testing.T) {
			t.Parallel()

			deep := ruleValue{isList: true, list: []ruleValue{{isList: true, list: []ruleValue{{isList: true}}}}}
			for _, broken := range []ruleValue{{}, {isList: true}, {text: "make"}, deep} {
				_, ok := newCodexRule(map[string]ruleValue{"pattern": broken, "decision": {text: "forbidden"}})
				assert.False(t, ok)
			}
		})
	})
}

func Test_ruleValue_alternatives(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列は 1 つの候補に、並びはその全部にする", func(t *testing.T) {
			t.Parallel()

			texts, ok := ruleValue{text: "a"}.alternatives()
			assert.True(t, ok)
			assert.Equal(t, []string{"a"}, texts)
			texts, ok = ruleValue{isList: true, list: []ruleValue{{text: "a"}, {text: "b"}}}.alternatives()
			assert.True(t, ok)
			assert.Equal(t, []string{"a", "b"}, texts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並びの中の並びを受け取らない", func(t *testing.T) {
			t.Parallel()

			_, ok := ruleValue{isList: true, list: []ruleValue{{isList: true}}}.alternatives()
			assert.False(t, ok)
		})
	})
}

func Test_codexRule_forbids(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("語の並びの先頭が全部一致すれば禁止とする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, codexRule{pattern: [][]string{{"make"}, {"a", "b"}}, forbidden: true}.forbids("make", "b"))
			assert.True(t, codexRule{pattern: [][]string{{"make"}}, forbidden: true}.forbids("make", "b"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("語の途中までの一致・余る語・禁止でない規則を数えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, codexRule{pattern: [][]string{{"make"}, {"serve"}}, forbidden: true}.forbids("make", "serve-stop"))
			assert.False(t, codexRule{pattern: [][]string{{"make"}, {"a"}, {"-n"}}, forbidden: true}.forbids("make", "a"))
			assert.False(t, codexRule{pattern: [][]string{{"make"}, {"a"}}}.forbids("make", "a"))
		})
	})
}
