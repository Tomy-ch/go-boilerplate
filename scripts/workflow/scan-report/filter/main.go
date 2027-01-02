package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

type rule struct {
	URI                     string   `json:"uri"`
	Message                 string   `json:"message"`
	MessagePattern          string   `json:"messagePattern"`
	PrimaryLocationLineHash string   `json:"primaryLocationLineHash"`
	Branches                []string `json:"branches"`
	Warnings                []string `json:"warnings"`
}

type finding struct {
	RuleID                  string `json:"ruleId"`
	URI                     string `json:"uri"`
	Message                 string `json:"message"`
	PrimaryLocationLineHash string `json:"primaryLocationLineHash"`
}

type request struct {
	Suffix   string          `json:"suffix"`
	Rules    map[string]rule `json:"rules"`
	Findings []finding       `json:"findings"`
}

func (r rule) matches(f finding, suffix string) bool {
	if r.URI == "" || f.URI != r.URI || !strings.HasSuffix(f.Message, suffix) {
		return false
	}
	if r.PrimaryLocationLineHash != "" && f.PrimaryLocationLineHash != r.PrimaryLocationLineHash {
		return false
	}
	text := strings.TrimSuffix(f.Message, suffix)
	if r.MessagePattern != "" {
		matched, err := regexp.MatchString("^(?:"+r.MessagePattern+")$", text)
		return err == nil && matched
	}
	if r.Message == "" {
		return false
	}
	if len(r.Warnings) == 0 {
		return text == r.Message
	}
	summary, warnings, multiline := strings.Cut(text, "\n")
	if !multiline || summary != r.Message {
		return false
	}
	return r.acceptsWarnings(warnings)
}

func (r rule) acceptsWarnings(warnings string) bool {
	allowed := make(map[string]bool)
	for _, branch := range r.Branches {
		for _, warning := range r.Warnings {
			allowed[strings.ReplaceAll(warning, "{branch}", branch)] = true
		}
	}
	for line := range strings.SplitSeq(warnings, "\n") {
		if !allowed[line] {
			return false
		}
	}
	return true
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	var input request
	decoder := json.NewDecoder(in)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	accepted := make([]bool, len(input.Findings))
	for i, f := range input.Findings {
		accepted[i] = input.Rules[f.RuleID].matches(f, input.Suffix)
	}
	return json.NewEncoder(out).Encode(accepted)
}
