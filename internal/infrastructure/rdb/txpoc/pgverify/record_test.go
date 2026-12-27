package pgverify

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewRecorder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した保存先のフォルダに書く Recorder を返す", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			require.NoError(t, NewRecorder(files, "out").Write(getRecord()))
			assert.Contains(t, files.files, "out/PG-A01__get.json")
		})
	})
}

func TestRecord_ID(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親と子の ID を斜線でつなぐ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "PG-S02/coupon/8192", Record{CaseID: "PG-S02", SubCaseID: "coupon/8192"}.ID())
		})
	})
}

func TestRecorder_Write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた記録を、同じ内容で読み戻せる", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			rec := getRecord()
			rec.SubCaseID = "nested/get"
			require.NoError(t, NewRecorder(pkgfs.OS{}, dir).Write(rec))

			b, err := pkgfs.OS{}.ReadFile(dir + "/PG-A01__nested__get.json")
			require.NoError(t, err)
			var got Record
			require.NoError(t, decodeExact(b, &got))
			assert.Equal(t, rec, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ保存先への 2 回目の書込みは失敗し、1 回目の内容を残す", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			w := NewRecorder(files, "out")
			require.NoError(t, w.Write(getRecord()))
			first := string(files.files["out/PG-A01__get.json"])

			second := getRecord()
			second.Reached = false
			require.ErrorIs(t, w.Write(second), ErrDuplicate)
			assert.JSONEq(t, first, string(files.files["out/PG-A01__get.json"]))
		})

		t.Run("ID がファイル名に使えない形なら、何も書かない", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			rec := getRecord()
			rec.SubCaseID = "../get"
			require.ErrorIs(t, NewRecorder(files, "out").Write(rec), ErrInvalidID)
			assert.Empty(t, files.files)
		})

		t.Run("JSON にできない値があれば、何も書かない", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			rec := getRecord()
			rec.Observed["bad"] = make(chan int)
			var unsupported *json.UnsupportedTypeError
			require.ErrorAs(t, NewRecorder(files, "out").Write(rec), &unsupported)
			assert.Empty(t, files.files)
		})

		t.Run("既にあるかを確かめられなければ、書かない", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failRead = "out/PG-A01__get.json"
			require.ErrorIs(t, NewRecorder(files, "out").Write(getRecord()), errFiles)
			assert.Empty(t, files.files)
		})

		t.Run("書込みの失敗を返す", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failWrite = "out/PG-A01__get.json"
			require.ErrorIs(t, NewRecorder(files, "out").Write(getRecord()), errFiles)
		})
	})
}

func Test_loadRecords(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直下の JSON だけを読み、数値の桁を落とさない", func(t *testing.T) {
			t.Parallel()
			body := `{"caseId":"PG-A01","subCaseId":"get","observed":{"n":12345678901234567890.123456789012345678}}`
			records, sources, err := loadRecords(fstest.MapFS{
				"a.json": {Data: []byte(body)}, "b.txt": {Data: []byte("x")}, "dir/c.json": {Data: []byte("{")},
			})
			require.NoError(t, err)
			require.Len(t, records, 1)
			assert.Equal(t, json.Number("12345678901234567890.123456789012345678"), records[0].Observed["n"])
			assert.Equal(t, [][]byte{[]byte(body)}, sources)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := loadRecords(missingFS{})
			require.ErrorContains(t, err, "failed to read record directory")
		})

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := loadRecords(unreadableFS{fstest.MapFS{"a.json": {Data: []byte("{}")}}})
			require.ErrorContains(t, err, "failed to read a.json")
		})

		t.Run("JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := loadRecords(fstest.MapFS{"a.json": {Data: []byte("{")}})
			require.ErrorContains(t, err, "failed to parse a.json")
		})
	})
}

func Test_decodeExact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("float64 で同じになる 2 つの数を、別の値として読む", func(t *testing.T) {
			t.Parallel()
			var got []any
			require.NoError(t, decodeExact([]byte(`[9007199254740993, 9007199254740992]`), &got))
			assert.Equal(t, []any{json.Number("9007199254740993"), json.Number("9007199254740992")}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で切れた JSON は失敗する", func(t *testing.T) {
			t.Parallel()
			var got any
			require.Error(t, decodeExact([]byte(`{"a":`), &got))
		})
	})
}
