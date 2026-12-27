package pgverify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func noEnv(string) string { return "" }

func passwordEnv(key string) string {
	return map[string]string{"DB_PASSWORD": `pw"1`, "PGPOC_COMMIT": "abc"}[key]
}

func runArgv() []string { return []string{"expectations.json", "go-test.json", "raw", "verified.json"} }

func runFiles(t *testing.T) (*memFiles, *memFiles) {
	t.Helper()
	files, raw := newMemFiles(), newMemFiles()
	files.files["expectations.json"] = []byte(miniExpectations)
	files.files["go-test.json"] = []byte(`{"Action":"pass","Package":"p","Test":"TestGet"}
{"Action":"pass","Package":"p","Test":"TestRaw/panic"}
{"Action":"pass","Package":"p","Test":"TestRaw/goexit"}
{"Action":"pass","Package":"p"}
`)
	w := NewRecorder(raw, "")
	for _, r := range allRecords() {
		require.NoError(t, w.Write(r))
	}
	return files, raw
}

func runEnv(files, raw *memFiles, getenv func(string) string) Env {
	return Env{Tests: miniTests(), Getenv: getenv, Files: files, Stderr: &bytes.Buffer{}, DirFS: func(string) fs.FS {
		tree := fstest.MapFS{}
		for name, b := range raw.files {
			tree[name] = &fstest.MapFile{Data: b}
		}
		return tree
	}}
}

func TestVerify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("親の区分と、SQL と COPY の別の数をまとめる", func(t *testing.T) {
			t.Parallel()
			rep := Verify(miniSpec(t), allRecords(), passedLog(), miniTests())
			require.Len(t, rep.Cases, 2)
			assert.Equal(t, ClassConditional, rep.Cases[0].Class)
			assert.Equal(t, ClassSatisfied, rep.Cases[1].Class)
			assert.Equal(t, &Track{Counts: map[Class]int{ClassConditional: 1}}, rep.Tracks[trackSQL])
			assert.Equal(t, &Track{Counts: map[Class]int{ClassSatisfied: 1}}, rep.Tracks[trackCopy])
			assert.Empty(t, rep.Unexpected)
			assert.True(t, rep.Complete())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("panic の記録だけがあり Goexit が無ければ、親も未検証になり COPY だけを止める", func(t *testing.T) {
			t.Parallel()
			rep := Verify(miniSpec(t), allRecords()[:2], passedLog(), miniTests())
			assert.Equal(t, ClassUnverified, rep.Cases[1].Class)
			assert.True(t, rep.Tracks[trackCopy].StopsAdoption)
			assert.False(t, rep.Tracks[trackSQL].StopsAdoption)
			assert.False(t, rep.Complete())
		})

		t.Run("8,192 人の記録だけが無ければ、親も未検証になる", func(t *testing.T) {
			t.Parallel()
			none := map[string]*string{"none": nil}
			size := func(id string) SubCase {
				return SubCase{ID: id, Contract: map[string]any{"returned": true}, Forms: Forms{Allowed: none}}
			}
			exp := Expectations{Cases: []Case{{ID: "PG-S02", Track: trackSQL, SubCases: []SubCase{size("coupon/1"), size("coupon/8192")}}}}
			rec := copyRecord("panic")
			rec.CaseID, rec.SubCaseID = "PG-S02", "coupon/1"

			rep := Verify(exp, []Record{rec}, passedLog(), miniTests())
			assert.Equal(t, ClassSatisfied, rep.Cases[0].SubCases[0].Class)
			assert.Equal(t, ClassUnverified, rep.Cases[0].Class)
			assert.True(t, rep.Tracks[trackSQL].StopsAdoption)
		})

		t.Run("別のケースを受け持つ試験の記録は、合っていても未検証にする", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[1].TestName = "TestGet"
			rep := Verify(miniSpec(t), records, passedLog(), miniTests())
			assert.Equal(t, ClassUnverified, rep.Cases[1].SubCases[0].Class)
			assert.False(t, rep.Complete())
		})

		t.Run("2 つの子ケースが同じ試験の記録なら、どちらも未検証にする", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[2].TestName = records[1].TestName
			rep := Verify(miniSpec(t), records, passedLog(), miniTests())
			assert.Equal(t, ClassUnverified, rep.Cases[1].SubCases[0].Class)
			assert.Equal(t, ClassUnverified, rep.Cases[1].SubCases[1].Class)
		})

		t.Run("同じ ID の記録が 2 つあれば、全体を失敗にする", func(t *testing.T) {
			t.Parallel()
			rep := Verify(miniSpec(t), append(allRecords(), getRecord()), passedLog(), miniTests())
			assert.Equal(t, []string{"PG-A01/get"}, rep.Unexpected)
			assert.False(t, rep.Complete())
		})

		t.Run("予定外の ID があれば、ほかが合っていても全体を失敗にする", func(t *testing.T) {
			t.Parallel()
			extra := copyRecord("other")
			rep := Verify(miniSpec(t), append(allRecords(), extra), passedLog(), miniTests())
			assert.Equal(t, []string{"PG-R01/other"}, rep.Unexpected)
			assert.False(t, rep.Complete())
		})

		t.Run("試験のプロセスが異常に終わっていれば、ほかが合っていても全体を失敗にする", func(t *testing.T) {
			t.Parallel()
			log := passedLog()
			log.packages["pkg"] = actionFail
			rep := Verify(miniSpec(t), allRecords(), log, miniTests())
			assert.False(t, rep.TestsHealthy)
			assert.False(t, rep.Complete())
		})
	})
}

func TestReport_Complete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("止める理由が無ければ真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, Verify(miniSpec(t), allRecords(), passedLog(), miniTests()).Complete())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SQL の側だけが不成立でも偽", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[0].Form = "raw"
			rep := Verify(miniSpec(t), records, passedLog(), miniTests())
			assert.False(t, rep.Tracks[trackCopy].StopsAdoption)
			assert.False(t, rep.Complete())
		})
	})
}

func TestReport_count(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共通の対照が不成立なら、SQL と COPY の両方を止める", func(t *testing.T) {
			t.Parallel()
			rep := Verify(miniSpec(t), allRecords(), passedLog(), miniTests())
			rep.count(trackBoth, ClassFailed)
			assert.Equal(t, 1, rep.Tracks[trackSQL].Counts[ClassFailed])
			assert.True(t, rep.Tracks[trackSQL].StopsAdoption)
			assert.True(t, rep.Tracks[trackCopy].StopsAdoption)
		})

		t.Run("条件付きは数えるだけで、採用を止めない", func(t *testing.T) {
			t.Parallel()
			rep := Verify(miniSpec(t), allRecords(), passedLog(), miniTests())
			rep.count(trackCopy, ClassConditional)
			assert.Equal(t, 1, rep.Tracks[trackCopy].Counts[ClassConditional])
			assert.False(t, rep.Tracks[trackCopy].StopsAdoption)
		})
	})
}

func Test_containsSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の秘匿文字列は探さない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, containsSecret([][]byte{[]byte("text")}, []string{""}))
		})

		t.Run("含まれていなければ偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, containsSecret([][]byte{[]byte("text")}, []string{"pw"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("そのままの形を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, containsSecret([][]byte{[]byte("a"), []byte("x pw y")}, []string{"pw"}))
		})

		t.Run("JSON で逆斜線の付いた形も見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, containsSecret([][]byte{[]byte(`{"v":"pw\"1"}`)}, []string{`pw"1`}))
		})
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて合えば、実行の識別を付けた結果を書く", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			assert.Equal(t, ExitOK, Run(runArgv(), runEnv(files, raw, passwordEnv)))
			var rep Report
			require.NoError(t, json.Unmarshal(files.files["verified.json"], &rep))
			sum := sha256.Sum256([]byte(miniExpectations))
			assert.Equal(t, hex.EncodeToString(sum[:]), rep.ExpectationsSHA256)
			assert.Equal(t, "abc", rep.Commit)
			assert.Equal(t, "base", rep.BaseCommit)
			assert.Len(t, rep.Cases, 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の数が違えば使い方を示す", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			assert.Equal(t, ExitUsage, Run(nil, runEnv(files, raw, noEnv)))
		})

		t.Run("未検証があっても結果を書き、失敗で終える", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			delete(raw.files, "PG-R01__goexit.json")
			assert.Equal(t, ExitIncomplete, Run(runArgv(), runEnv(files, raw, noEnv)))
			assert.Contains(t, string(files.files["verified.json"]), "unverified")
		})

		t.Run("試験のログが途中で切れていても結果を書き、失敗で終える", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			files.files["go-test.json"] = append(files.files["go-test.json"], []byte(`{"Act`)...)
			assert.Equal(t, ExitIncomplete, Run(runArgv(), runEnv(files, raw, noEnv)))
			assert.Contains(t, files.files, "verified.json")
		})

		t.Run("記録に秘匿の文字列があれば、何も書かない", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			rec := getRecord()
			rec.SubCaseID = "other"
			rec.Observed["note"] = `pw"1`
			require.NoError(t, NewRecorder(raw, "").Write(rec))
			assert.Equal(t, ExitSecret, Run(runArgv(), runEnv(files, raw, passwordEnv)))
			assert.NotContains(t, files.files, "verified.json")
		})

		t.Run("失敗した試験の名前に秘匿の文字列があれば、名前を出さず、何も書かない", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			line, err := json.Marshal(map[string]string{"Action": "fail", "Package": "p", "Test": `TestX/pw"1`})
			require.NoError(t, err)
			files.files["go-test.json"] = append(files.files["go-test.json"], line...)
			env := runEnv(files, raw, passwordEnv)
			var out bytes.Buffer
			env.Stderr = &out
			assert.Equal(t, ExitSecret, Run(runArgv(), env))
			assert.NotContains(t, out.String(), `pw"1`)
			assert.NotContains(t, files.files, "verified.json")
		})

		t.Run("別の書き方で隠れた秘匿の文字列も見つける", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			raw.files["PG-A01__other.json"] = []byte(`{"caseId":"PG-A01","subCaseId":"other","observed":{"note":"\u0070w\"1"}}`)
			assert.Equal(t, ExitSecret, Run(runArgv(), runEnv(files, raw, passwordEnv)))
		})

		t.Run("入力を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			delete(files.files, "expectations.json")
			assert.Equal(t, ExitFailure, Run(runArgv(), runEnv(files, raw, noEnv)))
			assert.NotContains(t, files.files, "verified.json")
		})

		t.Run("書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			files.failWrite = "verified.json"
			assert.Equal(t, ExitFailure, Run(runArgv(), runEnv(files, raw, noEnv)))
		})
	})
}

func Test_verifyFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結果と、記録の元の本文と読み直した本文を返す", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			rep, sources, failed, err := verifyFiles(runArgv(), runEnv(files, raw, noEnv))
			require.NoError(t, err)
			assert.Len(t, rep.Cases, 2)
			assert.Len(t, sources, 6)
			assert.Empty(t, failed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期待値のファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			delete(files.files, "expectations.json")
			_, _, _, err := verifyFiles(runArgv(), runEnv(files, raw, noEnv))
			require.ErrorContains(t, err, "failed to read expectations")
		})

		t.Run("期待値が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			files.files["expectations.json"] = []byte("{}")
			_, _, _, err := verifyFiles(runArgv(), runEnv(files, raw, noEnv))
			require.ErrorIs(t, err, ErrInvalidExpectations)
		})

		t.Run("試験のログが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			delete(files.files, "go-test.json")
			_, _, _, err := verifyFiles(runArgv(), runEnv(files, raw, noEnv))
			require.ErrorContains(t, err, "failed to read test log")
		})

		t.Run("記録が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			files, raw := runFiles(t)
			raw.files["PG-A01__get.json"] = []byte("{")
			_, _, _, err := verifyFiles(runArgv(), runEnv(files, raw, noEnv))
			require.ErrorContains(t, err, "failed to parse")
		})
	})
}

func Test_summarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗した試験と、数と、理由のある子だけを出す", func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			summarize(&out, Verify(miniSpec(t), allRecords()[:2], passedLog(), miniTests()), []string{"TestX/失敗"})
			assert.Contains(t, out.String(), "FAIL TestX/失敗")
			assert.Contains(t, out.String(), "copy: map[unverified:1] stopsAdoption=true")
			assert.Contains(t, out.String(), "PG-R01/goexit unverified: [no record]")
			assert.NotContains(t, out.String(), "PG-R01/panic")
		})
	})
}
