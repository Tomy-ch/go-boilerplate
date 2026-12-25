package evidence

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const specJSON = `{"requiredCases":[{"id":"B-01"},{"id":"C-3b"}],"evidenceAllowlist":["resultClass","testName"]}`

func rawFile(id string, observed map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"caseId": id, "testName": "T/" + id, "observed": observed})
	return b
}

func writeRawDir(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), b, 0o600))
	}
	return dir
}

func writeSpec(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "expectations.json")
	require.NoError(t, os.WriteFile(p, []byte(specJSON), 0o600))
	return p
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
			raws, blobs, err := LoadRaw(fstest.MapFS{
				"B-01.json":  {Data: rawFile("B-01", nil)},
				"notes.txt":  {Data: []byte("x")},
				"sub/x.json": {Data: rawFile("X", nil)},
			})
			require.NoError(t, err)
			require.Len(t, raws, 1)
			assert.Equal(t, "B-01", raws[0].CaseID)
			assert.Len(t, blobs, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("壊れた JSON は失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := LoadRaw(fstest.MapFS{"a.json": {Data: []byte("{")}})
			require.Error(t, err)
		})

		t.Run("フォルダが読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := LoadRaw(os.DirFS(filepath.Join(t.TempDir(), "missing")))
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
			rep := Verify(spec, raws, [][]byte{[]byte("{}"), []byte("{}")}, nil)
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
			rep := Verify(spec, []Raw{{CaseID: "B-01"}, {CaseID: "Z-9"}}, [][]byte{[]byte("{}"), []byte("{}")}, nil)
			assert.Equal(t, []string{"C-3b"}, rep.Missing)
			assert.Equal(t, []string{"Z-9"}, rep.Unexpected)
		})

		t.Run("秘匿の文字列を含むケースを検出する", func(t *testing.T) {
			t.Parallel()
			rep := Verify(spec, []Raw{{CaseID: "B-01"}}, [][]byte{[]byte(`{"x":"postgres://u:p@h"}`)}, []string{"postgres://"})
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
			assert.Empty(t, scanSecrets([]Raw{{CaseID: "B-01"}}, [][]byte{[]byte("anything")}, []string{""}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 ケースに複数の語が当たっても 1 回だけ数える", func(t *testing.T) {
			t.Parallel()
			got := scanSecrets([]Raw{{CaseID: "B-01"}}, [][]byte{[]byte("pw postgres://")}, []string{"pw", "postgres://"})
			assert.Equal(t, []string{"B-01"}, got)
		})
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	noEnv := func(string) string { return "" }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("完全で秘匿が無ければ検査済みの JSON を書く", func(t *testing.T) {
			t.Parallel()
			dir := writeRawDir(t, map[string][]byte{
				"B-01.json": rawFile("B-01", map[string]any{"sql": "SELECT 1", "pass": true}),
				"C-3b.json": rawFile("C-3b", map[string]any{"resultClass": "outcomeUnknown"}),
			})
			out := filepath.Join(t.TempDir(), "verified.json")

			code := Run([]string{writeSpec(t), dir, out}, noEnv, &bytes.Buffer{})

			require.Equal(t, ExitOK, code)
			b, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.NotContains(t, string(b), "SELECT 1")
			assert.Contains(t, string(b), "outcomeUnknown")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が足りなければ使い方を示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitUsage, Run(nil, noEnv, &bytes.Buffer{}))
		})

		t.Run("欠けたケースがあれば書かずに不完全で終える", func(t *testing.T) {
			t.Parallel()
			dir := writeRawDir(t, map[string][]byte{"B-01.json": rawFile("B-01", nil)})
			out := filepath.Join(t.TempDir(), "verified.json")

			assert.Equal(t, ExitIncomplete, Run([]string{writeSpec(t), dir, out}, noEnv, &bytes.Buffer{}))
			assert.NoFileExists(t, out)
		})

		t.Run("パスワードを含む生の値があれば書かずに秘匿の失敗で終える", func(t *testing.T) {
			t.Parallel()
			dir := writeRawDir(t, map[string][]byte{
				"B-01.json": rawFile("B-01", map[string]any{"sql": "pw-123"}),
				"C-3b.json": rawFile("C-3b", nil),
			})
			out := filepath.Join(t.TempDir(), "verified.json")
			env := func(k string) string {
				if k == "DB_PASSWORD" {
					return "pw-123"
				}
				return ""
			}

			assert.Equal(t, ExitSecret, Run([]string{writeSpec(t), dir, out}, env, &bytes.Buffer{}))
			assert.NoFileExists(t, out)
		})

		t.Run("期待値のファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitFailure, Run([]string{"missing.json", t.TempDir(), "x"}, noEnv, &bytes.Buffer{}))
		})

		t.Run("期待値が JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "e.json")
			require.NoError(t, os.WriteFile(p, []byte("{"), 0o600))
			assert.Equal(t, ExitFailure, Run([]string{p, t.TempDir(), "x"}, noEnv, &bytes.Buffer{}))
		})

		t.Run("生の証跡のフォルダが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitFailure, Run([]string{writeSpec(t), filepath.Join(t.TempDir(), "none"), "x"}, noEnv, &bytes.Buffer{}))
		})

		t.Run("書き出し先に書けなければ失敗する", func(t *testing.T) {
			t.Parallel()
			dir := writeRawDir(t, map[string][]byte{"B-01.json": rawFile("B-01", nil), "C-3b.json": rawFile("C-3b", nil)})
			out := filepath.Join(t.TempDir(), "no-such-dir", "verified.json")
			assert.Equal(t, ExitFailure, Run([]string{writeSpec(t), dir, out}, noEnv, &bytes.Buffer{}))
		})
	})
}
