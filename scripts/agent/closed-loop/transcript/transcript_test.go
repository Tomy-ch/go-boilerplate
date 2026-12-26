package transcript

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wide は、打刻 100 と 200 の窓を含む期間です。
var wide = report.Period{From: 100, To: 200}

type object = map[string]any

// fixture は、合成の clone と、空の記録の置き場です。
type fixture struct {
	clone            *clone
	source           Source
	active, archived string
}

func TestSource_Read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Claudeの窓は、どこの作業も数え、要約に渡すのはこのcloneの作業だけにする", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			linked := f.clone.link(t, "linked", 125)
			f.claude(t, "started-here", f.said(120, f.clone.root), f.said(125, linked), f.said(130, "/other"), f.said(135, "/removed"))

			got := f.source.Read(claudeWindow())

			require.NotNil(t, got)
			assert.Equal(t, new(4), got.Facts.Prompts)
			assert.Equal(t, 1, got.Sessions)
			assert.Equal(t, []int64{120, 125}, times(got.Events))
		})

		t.Run("Codexの窓は、どこの作業も数え、要約に渡すのはこのcloneを指す間だけにする", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			write(t, f.active, lines(t,
				header("c1", f.clone.root), turn(90, "/other"), codexSaid(120, nil), turn(130, f.clone.root),
				codexSaid(140, "/other"), codexSaid(150, nil),
			))

			got := f.source.Read(f.codexWindow(f.active))

			require.NotNil(t, got)
			assert.Equal(t, new(3), got.Facts.Prompts)
			assert.Equal(t, 1, got.Sessions)
			assert.Equal(t, []int64{150}, times(got.Events))
		})

		t.Run("このcloneの作業が1つも無ければ、要約に渡す分は空にする", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.claude(t, "a", f.said(120, "/other"))

			got := f.source.Read(claudeWindow())

			require.NotNil(t, got)
			assert.Equal(t, []event.Event{}, got.Events)
		})

		t.Run("隣り合う窓の境目の秒を、どちらにも数えない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.claude(t, "a", f.said(100, f.clone.root), f.said(101, f.clone.root), f.said(199, f.clone.root), f.said(200, f.clone.root))

			got := f.source.Read(claudeWindow())

			require.NotNil(t, got)
			assert.Equal(t, []int64{101, 199}, times(got.Events))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間に活動が無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.claude(t, "a", f.said(300, f.clone.root))
			assert.Nil(t, f.source.Read(claudeWindow()))
		})

		t.Run("記録を確かめられなければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, newFixture(t).source.Read(claudeWindow()))
		})

		t.Run("開始か終了の打刻が無い窓は読まない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.claude(t, "a", f.said(120, f.clone.root))

			w := claudeWindow()
			delete(w.Marks, window.Closed)

			assert.Nil(t, f.source.Read(w))
		})
	})
}

func Test_between(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両端の秒を含めない期間を返す", func(t *testing.T) {
			t.Parallel()

			got, ok := between(marked(100, 102))

			require.True(t, ok)
			assert.Equal(t, report.Period{From: 101, To: 101}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("間に秒が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := between(marked(100, 101))
			assert.False(t, ok)
		})

		t.Run("開始が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := between(window.Window{Marks: map[string][]int64{window.Closed: {200}}})
			assert.False(t, ok)
		})

		t.Run("終了が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			_, ok := between(window.Window{Marks: map[string][]int64{window.Opened: {-10}}})
			assert.False(t, ok)
		})
	})
}

func TestSource_readClaude(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのセッションの行を数えず、作業場所の無い行は要約に渡さない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			other, unplaced := f.said(130, f.clone.root), f.said(136, f.clone.root)
			other["sessionId"] = "s2"
			delete(unplaced, "cwd")
			f.claude(t, "a", f.said(120, f.clone.root), other, unplaced)

			got, err := f.source.readClaude(claudeWindow(), f.membership(), wide)

			require.NoError(t, err)
			assert.Equal(t, new(2), got.Facts.Prompts)
			assert.Equal(t, []int64{120}, times(got.Events))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が分からなければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.source.ClaudeProjects = ""
			_, err := f.source.readClaude(claudeWindow(), f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("セッションのIDが無いか、パスになる形なら失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			w := claudeWindow()

			w.ClaudeSessionID = nil
			_, err := f.source.readClaude(w, f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)

			w.ClaudeSessionID = new("../s1")
			_, err = f.source.readClaude(w, f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("記録を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			f.source.ClaudeProjects = "/missing"
			_, err := f.source.readClaude(claudeWindow(), f.membership(), wide)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_claudeLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のcheckoutで再開した記録を合わせ、写された行を1つにする", func(t *testing.T) {
			t.Parallel()

			root := realDir(t)
			write(t, filepath.Join(root, "a", "s1.jsonl"), "1\n2")
			write(t, filepath.Join(root, "b", "s1.jsonl"), "1\n3")
			write(t, filepath.Join(root, "b", "s2.jsonl"), "4")
			write(t, filepath.Join(root, "file"), "5")

			got, err := claudeLines(root, "s1")

			require.NoError(t, err)
			assert.Equal(t, []string{"1", "2", "3"}, got)
		})

		t.Run("置き場がリンクでも読む", func(t *testing.T) {
			t.Parallel()

			root := realDir(t)
			write(t, filepath.Join(root, "a", "s1.jsonl"), "1")

			alias := filepath.Join(realDir(t), "alias")
			require.NoError(t, os.Symlink(root, alias))

			got, err := claudeLines(alias, "s1")

			require.NoError(t, err)
			assert.Equal(t, []string{"1"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := claudeLines(filepath.Join(realDir(t), "missing"), "s1")
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("置き場がディレクトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "file")
			write(t, file, "")
			_, err := claudeLines(file, "s1")
			require.Error(t, err)
		})

		t.Run("記録がほかの記録へのリンクなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := realDir(t)
			write(t, filepath.Join(root, "a", "s2.jsonl"), "1")
			require.NoError(t, os.Symlink(filepath.Join(root, "a", "s2.jsonl"), filepath.Join(root, "a", "s1.jsonl")))

			_, err := claudeLines(root, "s1")
			require.Error(t, err)
		})
	})
}

func TestSource_readCodex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("圧縮された記録を、元の名前の打刻から読む", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			write(t, f.active+".zst", compressed(t, lines(t, header("c1", f.clone.root), codexSaid(120, nil))))

			got, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)

			require.NoError(t, err)
			assert.Equal(t, []int64{120}, times(got.Events))
		})

		t.Run("平文、圧縮、アーカイブの平文、アーカイブの圧縮の順に、最初にあるものを読む", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			places := []string{f.active, f.active + ".zst", f.archived, f.archived + ".zst"}

			for i, place := range places {
				content := lines(t, header("c1", f.clone.root), codexSaid(int64(120+i), nil))
				if filepath.Ext(place) == ".zst" {
					content = compressed(t, content)
				}

				write(t, place, content)
			}

			var read []int64

			for _, place := range places {
				got, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)
				require.NoError(t, err)

				read = append(read, times(got.Events)...)

				require.NoError(t, os.Remove(place))
			}

			assert.Equal(t, []int64{120, 121, 122, 123}, read)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録のパスかセッションのIDが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			_, err := f.source.readCodex(window.Window{CodexSessionID: new("c1")}, f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)

			_, err = f.source.readCodex(window.Window{CodexTranscript: new(f.active)}, f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("置き場の外を指す打刻では失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			_, err := f.source.readCodex(f.codexWindow("/outside/rollout-c1.jsonl"), f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("記録がどこにも無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			_, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("平文を確かめられなければ、圧縮された記録に切り替えない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			write(t, f.active+".zst", compressed(t, lines(t, header("c1", f.clone.root), codexSaid(120, nil))))
			require.NoError(t, os.Mkdir(f.active, 0o700))

			_, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)
			require.ErrorIs(t, err, errNotRegular)
		})

		t.Run("圧縮された記録の末尾が欠けていれば、アーカイブに切り替えない", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			whole := lines(t, header("c1", f.clone.root), codexSaid(120, nil))
			packed := compressed(t, whole)
			write(t, f.active+".zst", packed[:len(packed)-4])
			write(t, filepath.Join(f.source.CodexHome, "archived_sessions", filepath.Base(f.active)), whole)

			_, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)
			require.Error(t, err)
			require.NotErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("先頭の行が別のセッションか、見出しでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			named := header("c1", f.clone.root)
			named["type"] = "event_msg"

			for _, first := range []string{
				lines(t, header("other", f.clone.root)), lines(t, named), lines(t, object{"type": "session_meta"}), "null", "{", "",
			} {
				write(t, f.active, first+"\n"+lines(t, codexSaid(120, nil)))

				_, err := f.source.readCodex(f.codexWindow(f.active), f.membership(), wide)
				require.ErrorIs(t, err, errUnidentified, first)
			}
		})

		t.Run("打刻と記録が一致しても、IDの形でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			write(t, f.active, lines(t, header("a/b", f.clone.root), codexSaid(120, nil)))

			w := f.codexWindow(f.active)
			w.CodexSessionID = new("a/b")

			_, err := f.source.readCodex(w, f.membership(), wide)
			require.ErrorIs(t, err, errUnidentified)
		})
	})
}

func Test_codexFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使用中の記録は、同じ名前のアーカイブも探す", func(t *testing.T) {
			t.Parallel()

			home := realDir(t)
			file := filepath.Join(home, "sessions", "2026", "a.jsonl")
			moved := filepath.Join(home, "archived_sessions", "a.jsonl")

			got, err := codexFiles(home, file)

			require.NoError(t, err)
			assert.Equal(t, []string{file, file + ".zst", moved, moved + ".zst"}, got)
		})

		t.Run("アーカイブの記録は、アーカイブだけを探す", func(t *testing.T) {
			t.Parallel()

			home := realDir(t)
			file := filepath.Join(home, "archived_sessions", "a.jsonl")

			got, err := codexFiles(home, file)

			require.NoError(t, err)
			assert.Equal(t, []string{file, file + ".zst"}, got)
		})

		t.Run("置き場がリンクなら、別名のパスも実際のパスも、実際の置き場で探す", func(t *testing.T) {
			t.Parallel()

			home := realDir(t)
			alias := filepath.Join(realDir(t), "alias")
			require.NoError(t, os.Symlink(home, alias))

			file := filepath.Join(home, "sessions", "a.jsonl")

			named, err := codexFiles(alias, filepath.Join(alias, "sessions", "a.jsonl"))
			require.NoError(t, err)
			assert.Equal(t, file, named[0])

			actual, err := codexFiles(alias, file)
			require.NoError(t, err)
			assert.Equal(t, named, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パスと、.jsonlでない名前を拒む", func(t *testing.T) {
			t.Parallel()

			home := realDir(t)

			_, err := codexFiles(home, "sessions/a.jsonl")
			require.ErrorIs(t, err, errUnidentified)

			_, err = codexFiles(home, filepath.Join(home, "sessions", "a.jsonl.zst"))
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("2つの置き場の外と、..で外へ出るパスを拒む", func(t *testing.T) {
			t.Parallel()

			home := realDir(t)

			_, err := codexFiles(home, filepath.Join(home, "a.jsonl"))
			require.ErrorIs(t, err, errUnidentified)

			_, err = codexFiles(home, home+"/sessions/../a.jsonl")
			require.ErrorIs(t, err, errUnidentified)
		})

		t.Run("置き場が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := codexFiles("/missing", "/missing/sessions/a.jsonl")
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_inside(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の下にあれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, inside("/a", "/a/b"))
		})

		t.Run("置き場そのものと、名前が続くだけの場所は偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, inside("/a", "/a"))
			assert.False(t, inside("/a", "/ab/c"))
		})
	})
}

func Test_inClone(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業場所が変わる行を境に、このcloneの中の行だけを残す", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			first, second := lines(t, codexSaid(110, nil)), lines(t, codexSaid(130, nil))
			all := []string{first, lines(t, turn(115, "/other")), lines(t, codexSaid(120, nil)), lines(t, turn(125, f.clone.root)), second}

			assert.Equal(t, []string{first, second}, inClone(all, f.clone.root, f.membership()))
		})

		t.Run("行が自分の作業場所を持てば、それもこのcloneの中でなければ落とす", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			own := lines(t, codexSaid(120, f.clone.root))
			assert.Equal(t, []string{own}, inClone([]string{lines(t, codexSaid(110, "/other")), own}, f.clone.root, f.membership()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作業場所が分からない行と、時刻の無い行を落とす", func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			untimed := codexSaid(120, nil)
			delete(untimed, "timestamp")

			assert.Empty(t, inClone([]string{lines(t, codexSaid(110, nil))}, nil, f.membership()))
			assert.Empty(t, inClone([]string{lines(t, untimed), "{"}, f.clone.root, f.membership()))
		})
	})
}

func Test_decode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトを読む", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, object{"a": 1.0}, decode(`{"a":1}`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトでなければnilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, decode("[]"))
			assert.Nil(t, decode("{"))
		})
	})
}

func Test_within(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間に入るイベントだけを返し、読めない行を落とす", func(t *testing.T) {
			t.Parallel()

			got := within(event.Codex, []string{"{", lines(t, codexSaid(99, nil)), lines(t, codexSaid(100, nil)), lines(t, codexSaid(201, nil))}, wide)
			assert.Equal(t, []int64{100}, times(got))
		})
	})
}

func Test_activityOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("イベントがあれば、1セッションと数える", func(t *testing.T) {
			t.Parallel()

			got := activityOf(event.Claude, []event.Event{{Kind: event.KindPrompt, At: 100}, {Kind: event.KindInterrupt, At: 110}})

			assert.Equal(t, 1, got.Sessions)
			assert.Equal(t, 1, got.Facts.Interrupts)
			assert.Equal(t, []event.Event{}, got.Events)
		})

		t.Run("イベントが無ければ、0セッションとする", func(t *testing.T) {
			t.Parallel()
			assert.Zero(t, activityOf(event.Claude, nil).Sessions)
		})
	})
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	dir, c := realDir(t), newClone(t)
	f := &fixture{clone: c, source: Source{
		ClaudeProjects: filepath.Join(dir, "claude"), CodexHome: filepath.Join(dir, "codex"), CommonDir: c.common, Git: c.git,
	}}
	f.active = filepath.Join(f.source.CodexHome, "sessions", "2026", "rollout-c1.jsonl")
	f.archived = filepath.Join(f.source.CodexHome, "archived_sessions", "rollout-c1.jsonl")

	require.NoError(t, os.MkdirAll(f.source.ClaudeProjects, 0o700))
	require.NoError(t, os.MkdirAll(filepath.Dir(f.active), 0o700))

	return f
}

func (f *fixture) membership() *membership { return newMembership(f.clone.git, f.clone.common) }

func (f *fixture) claude(t *testing.T, project string, rows ...object) {
	t.Helper()
	write(t, filepath.Join(f.source.ClaudeProjects, project, "s1.jsonl"), lines(t, rows...))
}

func (f *fixture) said(at int64, cwd string) object {
	return object{
		"type": "user", "timestamp": stamp(at), "cwd": cwd, "sessionId": "s1", "message": object{"content": "合成データ"},
	}
}

func (f *fixture) codexWindow(file string) window.Window {
	w := marked(100, 200)
	w.CodexTranscript, w.CodexSessionID = &file, new("c1")

	return w
}

func claudeWindow() window.Window {
	w := marked(100, 200)
	w.ClaudeSessionID = new("s1")

	return w
}

func marked(openedAt, closedAt int64) window.Window {
	return window.Window{ID: "w1", Marks: map[string][]int64{window.Opened: {openedAt}, window.Closed: {closedAt}}}
}

func header(session, cwd string) object {
	return object{"type": "session_meta", "payload": object{"id": session, "cwd": cwd}}
}

func turn(at int64, cwd string) object {
	return object{"type": "turn_context", "timestamp": stamp(at), "payload": object{"cwd": cwd}}
}

// codexSaid は、発話の記録です。cwd が nil なら、作業場所の欄を持ちません。
func codexSaid(at int64, cwd any) object {
	payload := object{"type": "user_message"}
	if cwd != nil {
		payload["cwd"] = cwd
	}

	return object{"type": "event_msg", "timestamp": stamp(at), "payload": payload}
}

func stamp(at int64) string { return time.Unix(at, 0).UTC().Format(time.RFC3339) }

func lines(t *testing.T, rows ...object) string {
	t.Helper()

	out := make([]string, 0, len(rows))
	for _, row := range rows {
		line, err := json.Marshal(row)
		require.NoError(t, err)

		out = append(out, string(line))
	}

	return strings.Join(out, "\n")
}

func times(events []event.Event) []int64 {
	at := make([]int64, 0, len(events))
	for _, e := range events {
		at = append(at, e.At)
	}

	return at
}
