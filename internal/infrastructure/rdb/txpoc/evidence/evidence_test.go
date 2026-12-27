package evidence

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const specJSON = `{"requiredCases":[{"id":"B-01"},{"id":"C-3b"}],"evidenceAllowlist":["resultClass","testName"]}`

var errWrite = xerrors.New("write failed")

var _ pkgfs.FS = (*memFiles)(nil)

type memFiles struct {
	files    map[string][]byte
	failPath string
}

type missingFS struct{}

func newMemFiles() *memFiles {
	return &memFiles{files: map[string][]byte{"expectations.json": []byte(specJSON)}}
}

func (m *memFiles) ReadFile(name string) ([]byte, error) {
	b, ok := m.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

func (m *memFiles) WriteFile(name string, data []byte, _ fs.FileMode) error {
	if name == m.failPath {
		return errWrite
	}
	m.files[name] = data
	return nil
}

func (*memFiles) Glob(string) ([]string, error) { return nil, nil }

func (*memFiles) MkdirAll(string, fs.FileMode) error { return nil }

func (missingFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func rawFile(t *testing.T, id string, observed map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(Raw{CaseID: id, TestName: "T/" + id, Observed: observed})
	require.NoError(t, err)
	return b
}

func runEnv(files *memFiles, raw fs.FS, getenv func(string) string) Env {
	return Env{
		Getenv: getenv,
		Files:  files,
		DirFS:  func(string) fs.FS { return raw },
		Stderr: &bytes.Buffer{},
	}
}

func TestReport_Complete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けも余りも無ければ真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Report{}.Complete())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けがあれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Report{Missing: []string{"B-01"}}.Complete())
		})

		t.Run("余りがあれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Report{Unexpected: []string{"X"}}.Complete())
		})
	})
}

func TestReport_Clean(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("秘匿の検出が無ければ真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Report{}.Clean())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検出があれば偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, Report{SecretHits: []string{"B-01"}}.Clean())
		})
	})
}

func TestLoadSpec(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須のケースと文字列を写してよい項目を読む", func(t *testing.T) {
			t.Parallel()
			spec, err := LoadSpec([]byte(specJSON))
			require.NoError(t, err)
			assert.Equal(t, []string{"B-01", "C-3b"}, spec.Required)
			assert.Equal(t, map[string]bool{"resultClass": true, "testName": true}, spec.Strings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadSpec([]byte("{"))
			require.Error(t, err)
		})
	})
}

func TestLoadRaw(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON ファイルだけを読む", func(t *testing.T) {
			t.Parallel()
			raws, err := LoadRaw(fstest.MapFS{
				"B-01.json":  {Data: rawFile(t, "B-01", nil)},
				"notes.txt":  {Data: []byte("x")},
				"sub/x.json": {Data: rawFile(t, "X", nil)},
			})
			require.NoError(t, err)
			require.Len(t, raws, 1)
			assert.Equal(t, "B-01", raws[0].CaseID)
			assert.Equal(t, rawFile(t, "B-01", nil), raws[0].Source)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("壊れた JSON は失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadRaw(fstest.MapFS{"a.json": {Data: []byte("{")}})
			require.Error(t, err)
		})

		t.Run("フォルダが読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := LoadRaw(missingFS{})
			require.Error(t, err)
		})
	})
}

func TestVerify(t *testing.T) {
	t.Parallel()

	spec := Spec{Required: []string{"B-01", "C-3b"}, Strings: map[string]bool{"resultClass": true}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("必須のケースがそろえば完全で、検査済みの写しを ID 順に返す", func(t *testing.T) {
			t.Parallel()
			raws := []Raw{{CaseID: "C-3b", Observed: map[string]any{"resultClass": "outcomeUnknown"}}, {CaseID: "B-01"}}
			rep := Verify(spec, raws, nil)
			assert.True(t, rep.Complete())
			assert.True(t, rep.Clean())
			require.Len(t, rep.Cases, 2)
			assert.Equal(t, "B-01", rep.Cases[0].CaseID)
			assert.Equal(t, "outcomeUnknown", rep.Cases[1].Observed["resultClass"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けたケースと一覧に無いケースを分けて返す", func(t *testing.T) {
			t.Parallel()
			rep := Verify(spec, []Raw{{CaseID: "B-01"}, {CaseID: "Z-9"}}, nil)
			assert.Equal(t, []string{"C-3b"}, rep.Missing)
			assert.Equal(t, []string{"Z-9"}, rep.Unexpected)
		})

		t.Run("秘匿の文字列を含むケースを検出する", func(t *testing.T) {
			t.Parallel()
			rep := Verify(spec, []Raw{{CaseID: "B-01", Source: []byte(`{"x":"postgres://u:p@h"}`)}}, []string{"postgres://"})
			assert.Equal(t, []string{"B-01"}, rep.SecretHits)
		})
	})
}

func TestSanitize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真偽値・数値・数値の表と、許可した項目の文字列だけを写す", func(t *testing.T) {
			t.Parallel()
			got := Sanitize(map[string]any{
				"pass":        true,
				"attempt":     float64(2),
				"counts":      map[string]any{"Begin": float64(1), "SQL": "SELECT secret"},
				"resultClass": "success",
				"sql":         "INSERT ...",
				"list":        []any{"x"},
			}, map[string]bool{"resultClass": true})
			assert.Equal(t, map[string]any{
				"pass": true, "attempt": float64(2), "counts": map[string]any{"Begin": float64(1)}, "resultClass": "success",
			}, got)
		})
	})
}

func Test_sanitizeValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可した項目の文字列は写す", func(t *testing.T) {
			t.Parallel()
			v, ok := sanitizeValue("resultClass", "x", map[string]bool{"resultClass": true})
			assert.True(t, ok)
			assert.Equal(t, "x", v)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許可していない項目の文字列は落とす", func(t *testing.T) {
			t.Parallel()
			_, ok := sanitizeValue("sql", "x", nil)
			assert.False(t, ok)
		})

		t.Run("配列は落とす", func(t *testing.T) {
			t.Parallel()
			_, ok := sanitizeValue("list", []any{1.0}, nil)
			assert.False(t, ok)
		})
	})
}

func Test_scanSecrets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の秘匿語は無視する", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, scanSecrets([]Raw{{CaseID: "B-01", Source: []byte("anything")}}, []string{""}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 ケースに複数の語が当たっても 1 回だけ数える", func(t *testing.T) {
			t.Parallel()
			got := scanSecrets([]Raw{{CaseID: "B-01", Source: []byte("pw postgres://")}}, []string{"pw", "postgres://"})
			assert.Equal(t, []string{"B-01"}, got)
		})
	})
}

func TestWrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ケース ID の名前の JSON に書く", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()

			require.NoError(t, Write(files, "raw", Raw{CaseID: "C-3b", TestName: "T", Observed: map[string]any{"pass": true}}))

			var got Raw
			require.NoError(t, json.Unmarshal(files.files["raw/C-3b.json"], &got))
			assert.Equal(t, Raw{CaseID: "C-3b", TestName: "T", Observed: map[string]any{"pass": true}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パス区切りを含むケース ID は書かずに拒む", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()

			err := Write(files, "raw", Raw{CaseID: "../x"})

			require.ErrorIs(t, err, ErrInvalidCaseID)
			assert.Len(t, files.files, 1)
		})

		t.Run("JSON にできない値は失敗する", func(t *testing.T) {
			t.Parallel()
			require.Error(t, Write(newMemFiles(), "raw", Raw{CaseID: "B-01", Observed: map[string]any{"x": func() {}}}))
		})

		t.Run("書き込みの失敗を返す", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failPath = "raw/B-01.json"
			require.ErrorIs(t, Write(files, "raw", Raw{CaseID: "B-01"}), errWrite)
		})
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	noEnv := func(string) string { return "" }
	args := []string{"expectations.json", "raw", "verified.json"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完全で秘匿が無ければ検査済みの JSON を書く", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			raw := fstest.MapFS{
				"B-01.json": {Data: rawFile(t, "B-01", map[string]any{"sql": "SELECT 1", "pass": true})},
				"C-3b.json": {Data: rawFile(t, "C-3b", map[string]any{"resultClass": "outcomeUnknown"})},
			}

			code := Run(args, runEnv(files, raw, noEnv))

			require.Equal(t, ExitOK, code)
			out := string(files.files["verified.json"])
			assert.NotContains(t, out, "SELECT 1")
			assert.Contains(t, out, "outcomeUnknown")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		complete := func(t *testing.T) fstest.MapFS {
			t.Helper()
			return fstest.MapFS{
				"B-01.json": {Data: rawFile(t, "B-01", nil)},
				"C-3b.json": {Data: rawFile(t, "C-3b", nil)},
			}
		}

		t.Run("引数が足りなければ使い方を示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitUsage, Run(nil, runEnv(newMemFiles(), fstest.MapFS{}, noEnv)))
		})

		t.Run("欠けたケースがあれば書かずに不完全で終える", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			raw := fstest.MapFS{"B-01.json": {Data: rawFile(t, "B-01", nil)}}

			assert.Equal(t, ExitIncomplete, Run(args, runEnv(files, raw, noEnv)))
			assert.NotContains(t, files.files, "verified.json")
		})

		t.Run("パスワードを含む生の値があれば書かずに秘匿の失敗で終える", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			raw := fstest.MapFS{
				"B-01.json": {Data: rawFile(t, "B-01", map[string]any{"sql": "pw-123"})},
				"C-3b.json": {Data: rawFile(t, "C-3b", nil)},
			}
			env := func(k string) string {
				if k == "DB_PASSWORD" {
					return "pw-123"
				}
				return ""
			}

			assert.Equal(t, ExitSecret, Run(args, runEnv(files, raw, env)))
			assert.NotContains(t, files.files, "verified.json")
		})

		t.Run("期待値のファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			delete(files.files, "expectations.json")
			assert.Equal(t, ExitFailure, Run(args, runEnv(files, complete(t), noEnv)))
		})

		t.Run("期待値が JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.files["expectations.json"] = []byte("{")
			assert.Equal(t, ExitFailure, Run(args, runEnv(files, complete(t), noEnv)))
		})

		t.Run("生の証跡のフォルダが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitFailure, Run(args, runEnv(newMemFiles(), missingFS{}, noEnv)))
		})

		t.Run("書き出し先に書けなければ失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failPath = "verified.json"
			assert.Equal(t, ExitFailure, Run(args, runEnv(files, complete(t), noEnv)))
		})
	})
}
