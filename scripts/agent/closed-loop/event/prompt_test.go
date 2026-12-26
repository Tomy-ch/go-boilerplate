package event

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func prompted(text string, human *bool) Event {
	return Event{Client: Claude, Kind: KindPrompt, Text: &text, Human: human}
}

func TestEvent_IsHumanPrompt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("人の記録を人の発話とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, prompted("やって", new(true)).IsHumanPrompt())
		})

		t.Run("出所の分からない古い記録を人の発話とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, prompted("やって", nil).IsHumanPrompt())
		})

		t.Run("人の記録なら、途中に注入の目印を引用しても人の発話とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, prompted("これは何ですか: <system-reminder>", new(true)).IsHumanPrompt())
		})

		t.Run("人の記録なら、途中にコマンドの目印を引用しても人の発話とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, prompted("これは何ですか: <command-name>", new(true)).IsHumanPrompt())
		})

		t.Run("人の記録なら、途中に再開の要約を引用しても人の発話とする", func(t *testing.T) {
			t.Parallel()

			text := "これは何ですか: This session is being continued from a previous conversation"

			assert.True(t, prompted(text, new(true)).IsHumanPrompt())
		})

		t.Run("本文の無い発話の記録も人の発話とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Event{Client: Codex, Kind: KindPrompt}.IsHumanPrompt())
		})

		t.Run("人のものでないと記録された文を除く", func(t *testing.T) {
			t.Parallel()
			assert.False(t, prompted("違う、付随の文です", new(false)).IsHumanPrompt())
		})

		t.Run("人の記録でも、コマンドで始まれば除く", func(t *testing.T) {
			t.Parallel()
			assert.False(t, prompted("<command-name>/clear</command-name>", new(true)).IsHumanPrompt())
		})

		t.Run("人の記録でも、空白の後が通知なら除く", func(t *testing.T) {
			t.Parallel()
			assert.False(t, prompted("\n<task-notification>完了</task-notification>", new(true)).IsHumanPrompt())
		})

		t.Run("出所の分からない記録は、途中に目印があっても除く", func(t *testing.T) {
			t.Parallel()
			assert.False(t, prompted("前置き <system-reminder>注入</system-reminder>", nil).IsHumanPrompt())
		})

		t.Run("発話でないイベントを除く", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Event{Client: Claude, Kind: KindInterrupt}.IsHumanPrompt())
		})
	})
}

func Test_isInjected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中にある通知を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("前置き <task-notification> 設定が間違っています"))
		})

		t.Run("コマンドの入力で始まる本文を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("<bash-input> 設定が間違っています"))
		})

		t.Run("コマンドの出力で始まる本文を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("<bash-stdout> 設定が間違っています"))
		})

		t.Run("コマンドの誤りの出力で始まる本文を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("<bash-stderr> 設定が間違っています"))
		})

		t.Run("ローカルコマンドの出力で始まる本文を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("<local-command-stdout> 設定が間違っています"))
		})

		t.Run("ローカルコマンドの誤りの出力で始まる本文を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("<local-command-stderr> 設定が間違っています"))
		})

		t.Run("再開時の要約を注入とする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isInjected("This session is being continued from a previous conversation"))
		})

		t.Run("途中にあるだけのコマンドの出力は注入としない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isInjected("これは何ですか: <bash-stdout>"))
		})

		t.Run("人の発話は注入としない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isInjected("それは違う"))
		})
	})
}

func Test_startsInjected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白の後が注入の目印なら真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, startsInjected("\n<system-reminder>注入"))
		})

		t.Run("コマンドの入力で始まれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, startsInjected("<bash-input>ls"))
		})

		t.Run("コマンドの目印で始まれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, startsInjected("<command-message>known"))
		})

		t.Run("途中にあるだけなら偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, startsInjected("これは <system-reminder>"))
		})
	})
}

func Test_hasAnyPrefix(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかで始まれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasAnyPrefix("bc", []string{"a", "b"}))
		})

		t.Run("どれでも始まらなければ偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasAnyPrefix("cab", []string{"a", "b"}))
		})
	})
}

func Test_trimStart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全角と改行しない空白も落とし、末尾は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a ", trimStart("\n\u3000\u00a0a "))
		})
	})
}
