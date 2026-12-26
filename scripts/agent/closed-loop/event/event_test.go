package event

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type object = map[string]any

const (
	testTimestamp = "2026-08-19T00:00:00.900Z"
	testAt        = int64(1787097600)
)

// decoded は、fields を記録と同じ経路（JSON の復号）で値にします。
func decoded(t *testing.T, fields object) object {
	t.Helper()

	var raw object
	require.NoError(t, json.Unmarshal([]byte(lineOf(t, fields)), &raw))

	return raw
}

func lineOf(t *testing.T, fields object) string {
	t.Helper()

	line, err := json.Marshal(fields)
	require.NoError(t, err)

	return string(line)
}

// stamped は、fields に時刻を足した 1 行を返します。
func stamped(t *testing.T, fields object) string {
	t.Helper()

	fields = maps.Clone(fields)
	fields["timestamp"] = testTimestamp

	return lineOf(t, fields)
}

func TestParse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Claudeの行を読み、時刻は秒未満を切り捨てる", func(t *testing.T) {
			t.Parallel()

			events, readable := Parse(Claude, stamped(t, object{"type": "user", "message": object{"content": "やって"}}))

			assert.True(t, readable)
			assert.Equal(t, []Event{{Client: Claude, Kind: KindPrompt, At: testAt, Text: new("やって")}}, events)
		})

		t.Run("Codexの行を読む", func(t *testing.T) {
			t.Parallel()

			events, readable := Parse(Codex, stamped(t, object{"type": "event_msg", "payload": object{"type": "context_compacted"}}))

			assert.True(t, readable)
			assert.Equal(t, []Event{{Client: Codex, Kind: KindCompact, At: testAt}}, events)
		})

		t.Run("該当するイベントの無い行は、時刻が無くても読み切れたとする", func(t *testing.T) {
			t.Parallel()

			events, readable := Parse(Claude, `{"type":"metadata"}`)

			assert.True(t, readable)
			assert.Empty(t, events)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ClaudeでJSONでない行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Claude, "not json")
		})

		t.Run("CodexでJSONでない行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Codex, "{")
		})

		t.Run("配列の行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Claude, "[1,2,3]")
		})

		t.Run("数値の行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Codex, "42")
		})

		t.Run("nullの行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Claude, "null")
		})

		t.Run("イベントを含むのに時刻が無いClaudeの行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Claude, lineOf(t, object{"type": "user", "message": object{"content": "x"}}))
		})

		t.Run("イベントを含むのに時刻が無いCodexの行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Codex, lineOf(t, object{"type": "event_msg", "payload": object{"type": "user_message"}}))
		})

		t.Run("イベントを含むのに時刻を解釈できない行を捨てる", func(t *testing.T) {
			t.Parallel()
			assertUnreadable(t, Claude, lineOf(t, object{"timestamp": "いつか", "type": "user", "message": object{"content": "x"}}))
		})
	})
}

func assertUnreadable(t *testing.T, client Client, line string) {
	t.Helper()

	events, readable := Parse(client, line)

	assert.False(t, readable)
	assert.Empty(t, events)
}

func Test_as(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型が合えばその値を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a", as[string]("a"))
		})

		t.Run("型が違えばゼロ値を返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, as[object]("a"))
		})
	})
}

func Test_stringOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字も値として返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new(""), stringOf(""))
		})

		t.Run("文字列でなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, stringOf(1.0))
		})
	})
}

func Test_textBlocks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("textのブロックの本文だけを順に返す", func(t *testing.T) {
			t.Parallel()

			content := []any{
				object{"type": "text", "text": "a"},
				object{"type": "image", "text": "画像"},
				"文字列",
				object{"type": "text", "text": []any{"配列"}},
				object{"type": "text", "text": "b"},
			}

			assert.Equal(t, []string{"a", "b"}, textBlocks(content))
		})

		t.Run("配列でなければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, textBlocks("合成の発話です"))
		})
	})
}

func Test_joined(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改行でつなぐ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, new("a\nb"), joined([]string{"a", "b"}))
		})

		t.Run("1つも無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, joined(nil))
		})
	})
}
