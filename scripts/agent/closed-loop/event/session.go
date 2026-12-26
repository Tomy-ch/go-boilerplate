package event

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
)

// Facts は、1 セッションぶんのイベントを畳んだ事実です。観測できない指標は nil です。
type Facts struct {
	Client      Client
	SessionID   *string
	StartedAt   *int64
	EndedAt     *int64
	Branches    []string
	Prompts     *int
	ToolCalls   int
	Interrupts  int
	Compactions int
	// ToolFailures は、失敗したツールの呼び出しの数です。成否を 1 件も観測できなければ nil です。
	ToolFailures *int
	SkillCalls   SkillCalls
}

// SkillCall は、1 つのスキルの呼び出し回数です。
type SkillCall struct {
	Name  string
	Count int
}

// SkillCalls は、スキルごとの呼び出し回数を、最初に観測した順に持ちます。nil は観測できないことを、
// 空は観測して 1 件も無かったことを表します。
type SkillCalls []SkillCall

// Add は、name の回数に count を足した結果を返します。c の要素を書き換えることがあります。
func (c SkillCalls) Add(name string, count int) SkillCalls {
	for i := range c {
		if c[i].Name == name {
			c[i].Count += count

			return c
		}
	}

	return append(c, SkillCall{Name: name, Count: count})
}

// MarshalJSON は、スキルの名前から回数へのオブジェクトを、観測した順で書きます。
func (c SkillCalls) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer

	b.WriteByte('{')

	for i, call := range c {
		if i > 0 {
			b.WriteByte(',')
		}

		name, _ := json.Marshal(call.Name) //nolint:errchkjson // 文字列の符号化は失敗しない
		b.Write(name)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(call.Count))
	}

	b.WriteByte('}')

	return b.Bytes(), nil
}

// Summarize は、イベントを 1 セッションぶんの事実に畳みます。Prompts は人の発話だけを数えます。
// Codex では、発話の記録が 1 件も無ければ Prompts は nil で、SkillCalls は常に nil です。
func Summarize(client Client, events []Event) Facts {
	facts := Facts{Client: client, Branches: []string{}, SkillCalls: SkillCalls{}}
	prompts, failures := 0, 0
	sawPrompt, sawResult := client == Claude, false

	for _, e := range events {
		facts.observe(e)

		switch e.Kind {
		case KindPrompt:
			sawPrompt = true

			if e.IsHumanPrompt() {
				prompts++
			}
		case KindToolCall:
			facts.ToolCalls++
		case KindSkillInvoke:
			facts.invoke(e.Skill)
		case KindInterrupt:
			facts.Interrupts++
		case KindCompact:
			facts.Compactions++
		case KindToolResult:
			sawResult = sawResult || e.OK != nil

			if e.OK != nil && !*e.OK {
				failures++
			}
		}
	}

	if sawPrompt {
		facts.Prompts = &prompts
	}

	if sawResult {
		facts.ToolFailures = &failures
	}

	if client == Codex {
		facts.SkillCalls = nil
	}

	slices.Sort(facts.Branches)

	return facts
}

// invoke は、スキルの起動を 1 回の呼び出しとして数えます。skill が nil なら、スキルごとの回数には入れません。
func (f *Facts) invoke(skill *string) {
	f.ToolCalls++

	if skill != nil {
		f.SkillCalls = f.SkillCalls.Add(*skill, 1)
	}
}

// observe は、種別に依らない属性（セッション、時刻の範囲、ブランチ）を取り込みます。
func (f *Facts) observe(e Event) {
	if f.SessionID == nil {
		f.SessionID = e.SessionID
	}

	if f.StartedAt == nil || e.At < *f.StartedAt {
		f.StartedAt = new(e.At)
	}

	if f.EndedAt == nil || e.At > *f.EndedAt {
		f.EndedAt = new(e.At)
	}

	if e.Branch != nil && !slices.Contains(f.Branches, *e.Branch) {
		f.Branches = append(f.Branches, *e.Branch)
	}
}
