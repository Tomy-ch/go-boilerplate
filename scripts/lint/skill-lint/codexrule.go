package main

import (
	"slices"
	"strconv"
	"strings"
	"text/scanner"
)

const (
	codexRuleFunction = "prefix_rule"
	codexForbidden    = "forbidden"
)

var codexDecisions = []string{"allow", "prompt", codexForbidden}

type codexRule struct {
	pattern   [][]string
	forbidden bool
}

type ruleValue struct {
	text   string
	list   []ruleValue
	isList bool
}

type codexRuleParser struct {
	scanner.Scanner

	token       rune
	invalidLine int
}

func parseCodexRules(content string) ([]codexRule, int) {
	parser := newCodexRuleParser(content)

	var rules []codexRule

	for parser.token != scanner.EOF {
		rule, ok := parser.rule()
		if !ok {
			return nil, parser.Line
		}

		rules = append(rules, rule)
	}

	if parser.invalidLine > 0 {
		return nil, parser.invalidLine
	}

	return rules, 0
}

func newCodexRuleParser(content string) *codexRuleParser {
	parser := &codexRuleParser{}
	parser.Init(strings.NewReader(content))
	parser.Mode = scanner.ScanIdents | scanner.ScanStrings
	parser.Error = func(s *scanner.Scanner, _ string) { parser.invalidLine = s.Pos().Line }
	parser.advance()

	return parser
}

func (p *codexRuleParser) advance() {
	p.token = p.Scan()

	for p.token == '#' {
		for char := p.Next(); char != '\n' && char != scanner.EOF; {
			char = p.Next()
		}

		p.token = p.Scan()
	}
}

func (p *codexRuleParser) accept(token rune) bool {
	if p.token != token {
		return false
	}

	p.advance()

	return true
}

func (p *codexRuleParser) rule() (codexRule, bool) {
	if p.TokenText() != codexRuleFunction || !p.accept(scanner.Ident) || !p.accept('(') {
		return codexRule{}, false
	}

	values := map[string]ruleValue{}

	for p.token != ')' {
		key := p.TokenText()
		if !p.accept(scanner.Ident) || !p.accept('=') {
			return codexRule{}, false
		}

		value, ok := p.value()
		if !ok || !p.accept(',') && p.token != ')' {
			return codexRule{}, false
		}

		values[key] = value
	}

	rule, ok := newCodexRule(values)
	if ok {
		p.advance()
	}

	return rule, ok
}

func (p *codexRuleParser) value() (ruleValue, bool) {
	if p.token == scanner.String {
		text, err := strconv.Unquote(p.TokenText())
		if err != nil {
			return ruleValue{}, false
		}

		p.advance()

		return ruleValue{text: text}, true
	}

	if !p.accept('[') {
		return ruleValue{}, false
	}

	value := ruleValue{isList: true}

	for p.token != ']' {
		item, ok := p.value()
		if !ok || !p.accept(',') && p.token != ']' {
			return ruleValue{}, false
		}

		value.list = append(value.list, item)
	}

	p.advance()

	return value, true
}

func newCodexRule(values map[string]ruleValue) (codexRule, bool) {
	decision := values["decision"].text
	if !slices.Contains(codexDecisions, decision) {
		return codexRule{}, false
	}

	rule := codexRule{forbidden: decision == codexForbidden}

	for _, item := range values["pattern"].list {
		alternatives, ok := item.alternatives()
		if !ok {
			return codexRule{}, false
		}

		rule.pattern = append(rule.pattern, alternatives)
	}

	return rule, len(rule.pattern) > 0
}

func (v ruleValue) alternatives() ([]string, bool) {
	if !v.isList {
		return []string{v.text}, true
	}

	texts := make([]string, 0, len(v.list))

	for _, item := range v.list {
		if item.isList {
			return nil, false
		}

		texts = append(texts, item.text)
	}

	return texts, true
}

func (r codexRule) forbids(command ...string) bool {
	if !r.forbidden || len(r.pattern) > len(command) {
		return false
	}

	for i, alternatives := range r.pattern {
		if !slices.Contains(alternatives, command[i]) {
			return false
		}
	}

	return true
}
