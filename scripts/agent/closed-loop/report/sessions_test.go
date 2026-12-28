package report

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLog(t *testing.T, dir, name string, rows ...string) string {
	t.Helper()

	file := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(strings.Join(rows, "\n")+"\n"), 0o600))

	return file
}

func writeCompressedLog(t *testing.T, dir, name string, rows ...string) string {
	t.Helper()

	w, err := zstd.NewWriter(nil)
	require.NoError(t, err)

	file := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(file, w.EncodeAll([]byte(strings.Join(rows, "\n")+"\n"), nil), 0o600))

	return file
}

func skillRow(t *testing.T, at int64, input object) string {
	t.Helper()

	return rowAt(t, at, object{
		"type": "assistant", "message": object{"content": []any{object{"type": "tool_use", "name": "Skill", "input": input}}},
	})
}

func TestReadSessions(t *testing.T) {
	t.Parallel()

	declared := []string{"used", "unused"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて読めれば、呼ばれなかったスキルを挙げる", func(t *testing.T) {
			t.Parallel()

			claude := t.TempDir()
			writeLog(t, claude, "skill.jsonl", skillRow(t, 150, object{"skill": "used"}), `{"type":"metadata"}`)
			writeLog(t, claude, "nested/prompt.jsonl", claudePrompt(t, 150, "s2"))

			got := ReadSessions(&claude, nil, testPeriod, declared)

			assert.Equal(t, Inputs{Claude: Coverage{Status: Complete, FilesRead: 2}, Codex: Coverage{Status: NotProvided}}, got.Inputs)
			assert.Equal(t, 2, got.Summary.Sessions)
			assert.Equal(t, event.SkillCalls{{Name: "used", Count: 1}}, got.Summary.SkillCalls)
			assert.Equal(t, []string{"unused"}, got.UncalledSkills)
		})

		t.Run("Codexの置き場が空なら、Claudeの観測だけで未使用を決める", func(t *testing.T) {
			t.Parallel()

			claude := t.TempDir()
			writeLog(t, claude, "prompt.jsonl", claudePrompt(t, 150, "s1"))

			got := ReadSessions(&claude, new(t.TempDir()), testPeriod, declared)

			assert.Equal(t, event.SkillCalls{}, got.Summary.SkillCalls)
			assert.Equal(t, []string{"unused", "used"}, got.UncalledSkills)
		})

		t.Run("Codexの活動があれば、スキルを観測できないので未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude, codex := t.TempDir(), t.TempDir()
			writeLog(t, claude, "prompt.jsonl", claudePrompt(t, 150, "s1"))
			writeLog(t, codex, "session.jsonl", codexRow(t, 150, "event_msg", object{"type": "user_message"}))

			got := ReadSessions(&claude, &codex, testPeriod, declared)

			assert.Equal(t, map[event.Client]int{event.Claude: 1, event.Codex: 1}, got.Summary.ByClient)
			assert.Equal(t, event.SkillCalls{}, got.Summary.SkillCalls)
			assert.Nil(t, got.UncalledSkills)
		})

		t.Run("圧縮されたCodexの記録だけがあれば、その活動を数えて未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude, codex := t.TempDir(), t.TempDir()
			writeLog(t, claude, "prompt.jsonl", claudePrompt(t, 150, "s1"))
			writeCompressedLog(t, codex, "session.jsonl.zst", codexRow(t, 150, "event_msg", object{"type": "user_message"}))

			got := ReadSessions(&claude, &codex, testPeriod, declared)

			assert.Equal(t, Coverage{Status: Complete, FilesRead: 1}, got.Inputs.Codex)
			assert.Equal(t, map[event.Client]int{event.Claude: 1, event.Codex: 1}, got.Summary.ByClient)
			assert.Nil(t, got.UncalledSkills)
		})

		t.Run("期間に活動が無ければ、未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude := t.TempDir()
			writeLog(t, claude, "spans.jsonl", claudePrompt(t, 99, "s1"), claudePrompt(t, 201, "s1"))

			got := ReadSessions(&claude, nil, testPeriod, declared)

			assert.Equal(t, Complete, got.Inputs.Claude.Status)
			assert.Zero(t, got.Summary.Sessions)
			assert.Nil(t, got.UncalledSkills)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Claudeの記録に欠けがあれば、未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude := t.TempDir()
			writeLog(t, claude, "mixed.jsonl", skillRow(t, 150, object{"skill": "used"}), "{")

			got := ReadSessions(&claude, nil, testPeriod, declared)

			assert.Equal(t, Coverage{Status: Partial, FilesRead: 1, FilesIncomplete: 1}, got.Inputs.Claude)
			assert.Equal(t, event.SkillCalls{{Name: "used", Count: 1}}, got.Summary.SkillCalls)
			assert.Nil(t, got.UncalledSkills)
		})

		t.Run("圧縮されたCodexの記録を展開できなければ、欠けに数えて未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude, codex := t.TempDir(), t.TempDir()
			writeLog(t, claude, "skill.jsonl", skillRow(t, 150, object{"skill": "used"}))
			writeLog(t, codex, "broken.jsonl.zst", "圧縮されていない中身")

			got := ReadSessions(&claude, &codex, testPeriod, declared)

			assert.Equal(t, Coverage{Status: Failed, FilesIncomplete: 1}, got.Inputs.Codex)
			assert.Nil(t, got.UncalledSkills)
		})

		t.Run("Codexの圧縮ファイルが空なら、欠けに数えて未使用を決めない", func(t *testing.T) {
			t.Parallel()

			claude, codex := t.TempDir(), t.TempDir()
			writeLog(t, claude, "skill.jsonl", skillRow(t, 150, object{"skill": "used"}))
			require.NoError(t, os.WriteFile(filepath.Join(codex, "empty.jsonl.zst"), nil, 0o600))

			got := ReadSessions(&claude, &codex, testPeriod, declared)

			assert.Equal(t, Coverage{Status: Failed, FilesIncomplete: 1}, got.Inputs.Codex)
			assert.Nil(t, got.UncalledSkills)
		})

		t.Run("指定したCodexの置き場を読めなければ、Claudeの観測値だけを残す", func(t *testing.T) {
			t.Parallel()

			claude := t.TempDir()
			writeLog(t, claude, "skill.jsonl", skillRow(t, 150, object{"skill": "used"}))

			got := ReadSessions(&claude, new(filepath.Join(claude, "missing")), testPeriod, declared)

			assert.Equal(t, Coverage{Status: Failed, DirectoriesUnreadable: 1}, got.Inputs.Codex)
			assert.Equal(t, event.SkillCalls{{Name: "used", Count: 1}}, got.Summary.SkillCalls)
			assert.Nil(t, got.UncalledSkills)
		})
	})
}

func Test_uncalledSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼ばれなかったスキルを名前順に返す", func(t *testing.T) {
			t.Parallel()

			got := uncalledSkills([]string{"commit", "tool-map", "arch-check"}, event.SkillCalls{{Name: "commit", Count: 1}})

			assert.Equal(t, []string{"arch-check", "tool-map"}, got)
		})

		t.Run("すべて呼ばれていれば、nilでない空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{}, uncalledSkills([]string{"commit"}, event.SkillCalls{{Name: "commit", Count: 1}}))
		})
	})
}

func Test_readInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の指定が無いことと、空の置き場を区別する", func(t *testing.T) {
			t.Parallel()

			missing, _ := readInput(nil, event.Claude, testPeriod, readLog)
			empty, _ := readInput(new(t.TempDir()), event.Claude, testPeriod, readLog)

			assert.Equal(t, Coverage{Status: NotProvided}, missing)
			assert.Equal(t, Coverage{Status: Complete}, empty)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一部のファイルを開けなければ、読めた分だけを返す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeLog(t, dir, "prompt.jsonl", claudePrompt(t, 150, "s1"))
			broken := writeLog(t, dir, "skill.jsonl", skillRow(t, 150, object{"skill": "used"}))

			coverage, sessions := readInput(&dir, event.Claude, testPeriod, func(file string) (string, error) {
				if file == broken {
					return "", fs.ErrPermission
				}

				return readLog(file)
			})

			assert.Equal(t, Coverage{Status: Partial, FilesRead: 1, FilesIncomplete: 1}, coverage)
			require.Len(t, sessions, 1)
			assert.Equal(t, new(1), sessions[0].Prompts)
		})

		t.Run("1件も読めなければ、失敗とする", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeLog(t, dir, "prompt.jsonl", claudePrompt(t, 150, "s1"))

			coverage, sessions := readInput(&dir, event.Claude, testPeriod, func(string) (string, error) {
				return "", fs.ErrPermission
			})

			assert.Equal(t, Coverage{Status: Failed, FilesIncomplete: 1}, coverage)
			assert.Empty(t, sessions)
		})
	})
}

func TestCoverage_walk(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下の階層まで、.jsonlの通常のファイルだけを名前順に渡す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			c := writeLog(t, dir, "c.jsonl")
			b := writeLog(t, dir, "b/inner.jsonl")
			a := writeLog(t, dir, "a.jsonl")
			writeLog(t, dir, "ignored.txt")

			var (
				coverage Coverage
				got      []string
			)

			coverage.walk(dir, func(file string) { got = append(got, file) })

			assert.Equal(t, []string{a, b, c}, got)
			assert.Equal(t, Coverage{}, coverage)
		})

		t.Run("圧縮された記録は、圧縮前の記録が同じ場所に無いときだけ渡す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			both := writeLog(t, dir, "both.jsonl")
			writeLog(t, dir, "both.jsonl-other")
			writeLog(t, dir, "both.jsonl.zst")
			only := writeLog(t, dir, "only.jsonl.zst")
			writeLog(t, dir, "other.txt.zst")
			inner := writeLog(t, dir, "z.jsonl/inner.jsonl")
			beside := writeLog(t, dir, "z.jsonl.zst")

			var (
				coverage Coverage
				got      []string
			)

			coverage.walk(dir, func(file string) { got = append(got, file) })

			assert.Equal(t, []string{both, only, inner, beside}, got)
			assert.Equal(t, Coverage{}, coverage)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常のファイルへのリンクは渡さず、欠けに数える", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			target := writeLog(t, t.TempDir(), "outside.jsonl")
			require.NoError(t, os.Symlink(target, filepath.Join(dir, "linked.jsonl")))

			var (
				coverage Coverage
				got      []string
			)

			coverage.walk(dir, func(file string) { got = append(got, file) })

			assert.Empty(t, got)
			assert.Equal(t, Coverage{FilesIncomplete: 1}, coverage)
		})

		t.Run("読めないディレクトリを数える", func(t *testing.T) {
			t.Parallel()

			var coverage Coverage

			coverage.walk(filepath.Join(t.TempDir(), "missing"), func(string) {})

			assert.Equal(t, Coverage{DirectoriesUnreadable: 1}, coverage)
		})
	})
}

func Test_hasFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeLog(t, dir, "a.jsonl")
	writeLog(t, dir, "b.jsonl/inner.jsonl")
	require.NoError(t, os.Symlink("a.jsonl", filepath.Join(dir, "d.jsonl")))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その名前のファイルがあれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasFile(entries, "a.jsonl"))
		})

		t.Run("その名前がディレクトリなら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasFile(entries, "b.jsonl"))
		})

		t.Run("その名前がリンクなら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasFile(entries, "d.jsonl"))
		})

		t.Run("その名前が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasFile(entries, "c.jsonl"))
		})
	})
}

func Test_readLog(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常のファイルの中身を返す", func(t *testing.T) {
			t.Parallel()

			got, err := readLog(writeLog(t, t.TempDir(), "a.jsonl", "x"))

			require.NoError(t, err)
			assert.Equal(t, "x\n", got)
		})

		t.Run("圧縮された記録を展開して返す", func(t *testing.T) {
			t.Parallel()

			got, err := readLog(writeCompressedLog(t, t.TempDir(), "a.jsonl.zst", "x"))

			require.NoError(t, err)
			assert.Equal(t, "x\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いファイルはエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := readLog(filepath.Join(t.TempDir(), "missing"))

			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("リンクはたどらない", func(t *testing.T) {
			t.Parallel()

			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(writeLog(t, t.TempDir(), "a.jsonl", "x"), link))

			_, err := readLog(link)

			require.ErrorIs(t, err, syscall.ELOOP)
		})

		t.Run("書き手のいないFIFOでも待たずに拒否する", func(t *testing.T) {
			t.Parallel()

			fifo := filepath.Join(t.TempDir(), "fifo")
			require.NoError(t, syscall.Mkfifo(fifo, 0o600))

			_, err := readLog(fifo)

			require.ErrorIs(t, err, errNotRegular)
		})
	})
}

func Test_parseSession(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行を飛ばし、期間に入るイベントだけを畳む", func(t *testing.T) {
			t.Parallel()

			content := strings.Join([]string{claudePrompt(t, 150, "s1"), "", " \t", claudePrompt(t, 900, "s1")}, "\n")

			facts, complete := parseSession(content, event.Claude, testPeriod)

			assert.True(t, complete)
			require.NotNil(t, facts)
			assert.Equal(t, new(1), facts.Prompts)
		})

		t.Run("期間に活動が無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			facts, complete := parseSession(claudePrompt(t, 900, "s1"), event.Claude, testPeriod)

			assert.True(t, complete)
			assert.Nil(t, facts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("壊れた行があっても、読めたイベントを残して欠けとする", func(t *testing.T) {
			t.Parallel()

			facts, complete := parseSession("null\n"+claudePrompt(t, 150, "s1"), event.Claude, testPeriod)

			assert.False(t, complete)
			require.NotNil(t, facts)
			assert.Equal(t, new(1), facts.Prompts)
		})

		t.Run("時刻の分からない呼び出しがあれば欠けとする", func(t *testing.T) {
			t.Parallel()

			row := `{"timestamp":"invalid","type":"assistant","message":{"content":[{"type":"tool_use","name":"Skill"}]}}`

			_, complete := parseSession(claudePrompt(t, 150, "s1")+"\n"+row, event.Claude, testPeriod)

			assert.False(t, complete)
		})

		t.Run("名前の無いスキルの呼び出しがあれば欠けとする", func(t *testing.T) {
			t.Parallel()

			_, complete := parseSession(skillRow(t, 150, object{}), event.Claude, testPeriod)

			assert.False(t, complete)
		})

		t.Run("名前が空文字のスキルの呼び出しがあれば欠けとする", func(t *testing.T) {
			t.Parallel()

			_, complete := parseSession(skillRow(t, 150, object{"skill": ""}), event.Claude, testPeriod)

			assert.False(t, complete)
		})

		t.Run("期間の外なら、名前の無いスキルの呼び出しを欠けとしない", func(t *testing.T) {
			t.Parallel()

			_, complete := parseSession(skillRow(t, 900, object{}), event.Claude, testPeriod)

			assert.True(t, complete)
		})
	})
}
