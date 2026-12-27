package send

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testURL = "https://github.com/team/app"

func TestIsWindowID(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("打刻が作るIDを認める", func(t *testing.T) {
			t.Parallel()

			assert.True(t, IsWindowID("w20260819-1a2b"))
			assert.True(t, IsWindowID("a_1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空、記号で始まる形、パスになる形を認めない", func(t *testing.T) {
			t.Parallel()

			for _, id := range []string{"", "-a", "_a", "../a", "a/b", "a b", "a\n", "窓"} {
				assert.False(t, IsWindowID(id), id)
			}
		})
	})
}

func TestLock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前に使ったファイルが残っていても取れる", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(realDir(t))

			first, err := Lock(records)
			require.NoError(t, err)
			require.NoError(t, first.Close())

			require.NoError(t, lockReleased(t, records).Close())
			assert.FileExists(t, records.Lock)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保持されている間は取れない", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(realDir(t))

			held, err := Lock(records)
			require.NoError(t, err)

			defer func() { _ = held.Close() }()

			_, err = Lock(records)
			require.ErrorIs(t, err, ErrBusy)
		})

		t.Run("取った側が閉じても、渡した子プロセスが終わるまでは取れない", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(realDir(t))

			held, err := Lock(records)
			require.NoError(t, err)

			child := exec.CommandContext(t.Context(), "cat")
			child.ExtraFiles = []*os.File{held}

			input, err := child.StdinPipe()
			require.NoError(t, err)
			require.NoError(t, child.Start())
			require.NoError(t, held.Close())

			_, err = Lock(records)
			require.ErrorIs(t, err, ErrBusy)

			require.NoError(t, input.Close())
			require.NoError(t, child.Wait())

			require.NoError(t, lockReleased(t, records).Close())
		})

		t.Run("ロックのファイルがリンクなら、先のファイルをロックしない", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(realDir(t))
			target := filepath.Join(records.Base, "target")
			put(t, target, "")
			require.NoError(t, os.MkdirAll(records.Dir, 0o700))
			require.NoError(t, os.Symlink(target, records.Lock))

			_, err := Lock(records)
			require.ErrorIs(t, err, syscall.ELOOP)
		})

		t.Run("置き場がディレクトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			records := window.RecordsIn(realDir(t))
			put(t, records.Dir, "")

			_, err := Lock(records)
			require.ErrorIs(t, err, errDirectory)
		})
	})
}

func Test_state_index(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("まだ無ければ空の索引とする", func(t *testing.T) {
			t.Parallel()

			got, err := newState(t).index()

			require.NoError(t, err)
			assert.Empty(t, got.Entries)
		})

		t.Run("保存した索引を読む", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			want := index{Entries: []entry{{WindowID: "w1", FeedbackIssue: new(3)}}}
			require.NoError(t, s.saveIndex(want))

			got, err := s.index()

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンク切れを、まだ無いとみなさない", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, os.MkdirAll(s.records.Dir, 0o700))
			require.NoError(t, os.Symlink("missing", s.records.Index))

			_, err := s.index()
			require.ErrorIs(t, err, errFile)
		})

		t.Run("形の壊れた索引は失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			put(t, s.records.Index, "{")

			_, err := s.index()
			require.ErrorIs(t, err, errIndex)
		})
	})
}

func Test_state_saveIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた順の欄で、本人だけが読めるファイルに書く", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, s.saveIndex(index{Entries: []entry{{WindowID: "w1", Branch: "a<b", FeedbackIssue: new(3), UpdatedAt: 5}}}))

			content, err := os.ReadFile(s.records.Index)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"{", `  "entries": [`, "    {", `      "windowId": "w1",`, `      "branch": "a<b",`,
				`      "feedbackIssue": 3,`, `      "updatedAt": 5`, "    }", "  ]", "}", "",
			}, strings.Split(string(content), "\n"))

			info, err := os.Stat(s.records.Index)
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(privateFile), info.Mode().Perm())
		})
	})
}

func Test_state_attempts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残っている試行を窓のIDの順に返し、ほかのファイルを飛ばす", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			second, first := attempt{WindowID: "w2", Repository: testURL}, attempt{WindowID: "w1", Repository: testURL}
			require.NoError(t, s.saveAttempt(second))
			require.NoError(t, s.saveAttempt(first))
			put(t, filepath.Join(s.records.Attempts, "w3.json.1.tmp"), "")

			got, err := s.attempts()

			require.NoError(t, err)
			assert.Equal(t, []attempt{first, second}, got)
		})

		t.Run("置き場がまだ無ければ0件とする", func(t *testing.T) {
			t.Parallel()

			got, err := newState(t).attempts()

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場がディレクトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			put(t, s.records.Attempts, "")

			_, err := s.attempts()
			require.ErrorIs(t, err, errDirectory)
		})

		t.Run("試行がリンクなら失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, os.MkdirAll(s.records.Attempts, 0o700))
			require.NoError(t, os.Symlink("missing", s.attemptFile("w1")))

			_, err := s.attempts()
			require.ErrorIs(t, err, errFile)
		})

		t.Run("壊れた試行を、無いものとみなさずに失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			put(t, s.attemptFile("w1"), "{}")

			_, err := s.attempts()
			require.ErrorIs(t, err, errAttempt)
		})
	})
}

func Test_state_saveAttempt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のIDを名前にして書く", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, s.saveAttempt(attempt{WindowID: "w1", Repository: testURL}))

			content, err := os.ReadFile(filepath.Join(s.records.Attempts, "w1.json"))
			require.NoError(t, err)
			assert.JSONEq(t, `{"windowId":"w1","repository":"`+testURL+`"}`, string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のIDがパスになる形なら、何も書かない", func(t *testing.T) {
			t.Parallel()

			s := newState(t)

			require.ErrorIs(t, s.saveAttempt(attempt{WindowID: "../w1", Repository: testURL}), errWindowID)
			assert.NoDirExists(t, s.records.Dir)
		})
	})
}

func Test_state_removeAttempt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した窓の試行だけを消す", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, s.saveAttempt(attempt{WindowID: "w1"}))
			require.NoError(t, s.saveAttempt(attempt{WindowID: "w2"}))

			require.NoError(t, s.removeAttempt("w1"))
			assert.NoFileExists(t, s.attemptFile("w1"))
			assert.FileExists(t, s.attemptFile("w2"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, newState(t).removeAttempt("w1"), fs.ErrNotExist)
		})
	})
}

func Test_state_attemptFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("試行の置き場の下のJSONとする", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			assert.Equal(t, filepath.Join(s.records.Attempts, "w1.json"), s.attemptFile("w1"))
		})
	})
}

func Test_state_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常のファイルを読む", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			put(t, s.records.Index, "中身")

			got, err := s.read(s.records.Index)

			require.NoError(t, err)
			assert.Equal(t, "中身", string(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場かファイルが無ければ、無いことを示して失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)

			_, err := s.read(s.records.Index)
			require.ErrorIs(t, err, fs.ErrNotExist)

			require.NoError(t, os.MkdirAll(s.records.Dir, 0o700))

			_, err = s.read(s.records.Index)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run("置き場がリンクなら、たどらずに失敗する", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			other := realDir(t)
			put(t, filepath.Join(other, "index.json"), "{}")
			require.NoError(t, os.Symlink(other, s.records.Dir))

			_, err := s.read(s.records.Index)
			require.ErrorIs(t, err, errDirectory)
		})

		t.Run("FIFOを、書き手を待たずに拒む", func(t *testing.T) {
			t.Parallel()

			s := newState(t)
			require.NoError(t, os.MkdirAll(s.records.Dir, 0o700))
			require.NoError(t, syscall.Mkfifo(s.records.Index, 0o600))

			_, err := s.read(s.records.Index)
			require.ErrorIs(t, err, errFile)
		})

		t.Run("読む権限が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("特権実行では、読む権限を落としても読めてしまう")
			}

			s := newState(t)
			put(t, s.records.Index, "{}")
			require.NoError(t, os.Chmod(s.records.Index, 0))

			_, err := s.read(s.records.Index)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_reachable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中まで全部ディレクトリなら真を返す", func(t *testing.T) {
			t.Parallel()

			base := realDir(t)
			require.NoError(t, os.MkdirAll(filepath.Join(base, "a", "b"), 0o700))

			got, err := reachable(base, filepath.Join(base, "a", "b"))

			require.NoError(t, err)
			assert.True(t, got)
		})

		t.Run("途中で無くなれば偽を返す", func(t *testing.T) {
			t.Parallel()

			base := realDir(t)

			got, err := reachable(base, filepath.Join(base, "a", "b"))

			require.NoError(t, err)
			assert.False(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中にリンクがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			base := realDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(base, "real"), 0o700))
			require.NoError(t, os.Symlink("real", filepath.Join(base, "a")))

			_, err := reachable(base, filepath.Join(base, "a"))
			require.ErrorIs(t, err, errDirectory)
		})

		t.Run("起点がファイルの下なら失敗する", func(t *testing.T) {
			t.Parallel()

			base := filepath.Join(realDir(t), "file")
			put(t, base, "")

			_, err := reachable(filepath.Join(base, "a"), filepath.Join(base, "a", "b"))
			require.ErrorIs(t, err, syscall.ENOTDIR)
		})

		t.Run("起点からの道筋を決められなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := reachable("/a", "b")
			require.Error(t, err)
		})
	})
}

func Test_write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を作り、字下げしたJSONを書く", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a", "b.json")
			require.NoError(t, write(file, map[string]int{"a": 1}))

			content, err := os.ReadFile(file) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, "{\n  \"a\": 1\n}\n", string(content))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "file")
			put(t, file, "")
			require.ErrorIs(t, write(filepath.Join(file, "a.json"), 1), syscall.ENOTDIR)
		})

		t.Run("JSONにできない値なら、ファイルを作らずに失敗する", func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(realDir(t), "a.json")
			require.Error(t, write(file, func() {}))
			assert.NoFileExists(t, file)
		})
	})
}

func Test_parseAttempt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ窓の試行を読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseAttempt([]byte(`{"windowId":"w1","repository":"r"}`), "w1")

			require.NoError(t, err)
			assert.Equal(t, attempt{WindowID: "w1", Repository: "r"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欄の不足、余分、型の違いを拒む", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{
				"{", "null", `{"windowId":"w1"}`, `{"repository":"r"}`, `{"windowId":"w1","repository":7}`, `{"windowId":"w1","repository":null}`,
				`{"windowId":"w1","repository":"r","extra":"1"}`,
			} {
				_, err := parseAttempt([]byte(content), "w1")
				require.ErrorIs(t, err, errAttempt, content)
			}
		})

		t.Run("ファイル名と違う窓か、IDの形でない窓を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := parseAttempt([]byte(`{"windowId":"w1","repository":"r"}`), "w2")
			require.ErrorIs(t, err, errAttempt)

			_, err = parseAttempt([]byte(`{"windowId":"../w1","repository":"r"}`), "../w1")
			require.ErrorIs(t, err, errAttempt)
		})
	})
}

func newState(t *testing.T) state {
	t.Helper()

	return state{records: window.RecordsIn(realDir(t))}
}

// realDir は、リンクを含まないパスの一時ディレクトリです。
func realDir(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return dir
}

func put(t *testing.T, file, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
}

// lockReleased は、放されたロックを取ります。並行するテストが作る子プロセスは、exec するまで親の記述子の複製を持つので、
// 放したロックもその間は残ります。
func lockReleased(t *testing.T, records window.Records) *os.File {
	t.Helper()

	deadline := time.Now().Add(20 * time.Second)

	file, err := Lock(records)
	for xerrors.Is(err, ErrBusy) {
		time.Sleep(10 * time.Millisecond)
		require.True(t, time.Now().Before(deadline), "放したはずのロックが使用中のまま")

		file, err = Lock(records)
	}

	require.NoError(t, err)

	return file
}
