package sqlaudit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	specPath     = "expectations.json"
	verifiedPath = "verified.json"
)

var (
	errRead  = xerrors.New("read failed")
	errWrite = xerrors.New("write failed")

	_ pkgfs.FS = (*memFiles)(nil)
)

type memFiles struct {
	files     map[string][]byte
	failRead  bool
	failWrite bool
}

type missingFS struct{}

func newMemFiles() *memFiles {
	return &memFiles{files: map[string][]byte{specPath: []byte(fixtureSpec)}}
}

func (m *memFiles) ReadFile(name string) ([]byte, error) {
	if m.failRead {
		return nil, errRead
	}
	b, ok := m.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

func (m *memFiles) WriteFile(name string, data []byte, _ fs.FileMode) error {
	if m.failWrite {
		return errWrite
	}
	m.files[name] = data
	return nil
}

func (*memFiles) Glob(string) ([]string, error) { return nil, nil }

func (*memFiles) MkdirAll(string, fs.FileMode) error { return nil }

func (missingFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

func rawDir(t *testing.T, records []Record) fstest.MapFS {
	t.Helper()
	files := newMemFiles()
	dir := fstest.MapFS{}
	for _, r := range records {
		require.NoError(t, Write(files, "", r))
	}
	delete(files.files, specPath)
	for name, b := range files.files {
		dir[name] = &fstest.MapFile{Data: b}
	}
	return dir
}

func run(files *memFiles, raw fs.FS) (int, string) {
	var stderr bytes.Buffer
	code := Run([]string{specPath, "raw", verifiedPath}, Env{
		Getenv: func(name string) string {
			if name == "DB_PASSWORD" {
				return "sqlaudit-password"
			}
			return sourceEnv()[name]
		},
		Files: files, DirFS: func(string) fs.FS { return raw }, Stderr: &stderr,
	})
	return code, stderr.String()
}

func TestWrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間ごとに別のファイルへ書く", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			require.NoError(t, Write(files, "raw", txRecord()))
			assert.Contains(t, files.files, "raw/T1-main.json")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, r := range map[string]Record{
			"ケースの ID がフォルダの外を指す": {CaseID: "../T1", SubCaseID: "main"},
			"区間の ID が空":          {CaseID: "T1"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				files := newMemFiles()
				require.ErrorIs(t, Write(files, "raw", r), ErrInvalidID)
				assert.Len(t, files.files, 1)
			})
		}

		t.Run("JSON にできない事実を渡せば書かない", func(t *testing.T) {
			t.Parallel()
			r := txRecord()
			r.Facts = map[string]any{"bad": func() {}}
			files := newMemFiles()
			require.Error(t, Write(files, "raw", r))
			assert.Len(t, files.files, 1)
		})

		t.Run("同じ区間の記録がすでにあれば、上書きせずに失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			require.NoError(t, Write(files, "raw", txRecord()))
			first := files.files["raw/T1-main.json"]
			again := txRecord()
			again.Decision = "failed"
			require.ErrorIs(t, Write(files, "raw", again), ErrDuplicatedRecord)
			assert.Equal(t, first, files.files["raw/T1-main.json"])
		})

		t.Run("前の記録の有無を確かめられなければ書かない", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failRead = true
			require.ErrorIs(t, Write(files, "raw", txRecord()), errRead)
			assert.Len(t, files.files, 1)
		})

		t.Run("書込みの失敗を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, Write(&memFiles{failWrite: true}, "raw", txRecord()), errWrite)
		})
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて一致すれば、期待値のハッシュと、走らせたコードを添えて書く", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			code, stderr := run(files, rawDir(t, allRecords()))
			require.Equal(t, ExitOK, code, stderr)
			var v Verified
			require.NoError(t, json.Unmarshal(files.files[verifiedPath], &v))
			sum := sha256.Sum256([]byte(fixtureSpec))
			assert.Equal(t, hex.EncodeToString(sum[:]), v.ExpectationsSHA256)
			assert.Equal(t, wantSource(), v.Source)
			assert.Equal(t, fixtureVersions(), v.FixedVersions)
			require.Len(t, v.Records, len(allRecords()))
			assert.NotContains(t, string(files.files[verifiedPath]), "INSERT")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		missingEvent, repeatedEvent, leaked := txRecord(), txRecord(), txRecord()
		renamed, unnamed, otherVersion := productRecord(), productRecord(), txRecord()
		renamed.Events[3].QueryName, unnamed.Events[3].QueryName = "observed.name", ""
		otherVersion.Versions = map[string]string{"go": "observed.version"}
		unread := productRecord()
		unread.Events = unread.Events[:3]
		dropEvent(t, &missingEvent, 2, 0, KindReached)
		repeatEvent(t, &repeatedEvent, 2, 0)
		leaked.Events[0].SQLShape = "SELECT 'sqlaudit-password'"
		connected, connectedLong := txRecord(), txRecord()
		connected.Events[0].SQLShape = "postgres://user@host/db"
		connectedLong.Events[0].SQLShape = "postgresql://user@host/db"
		intact, err := json.Marshal(txRecord())
		require.NoError(t, err)
		rest := allRecords()[1:]
		others := allRecords()[:4]

		for name, tc := range map[string]struct {
			raw  fs.FS
			code int
		}{
			"N04 空のフォルダ":        {fstest.MapFS{}, ExitViolation},
			"N05 区間の欠落":         {rawDir(t, rest), ExitViolation},
			"N02 イベントの欠落":       {rawDir(t, append([]Record{missingEvent}, rest...)), ExitViolation},
			"N03 イベントの重複":       {rawDir(t, append([]Record{repeatedEvent}, rest...)), ExitViolation},
			"N06 値の混入":          {rawDir(t, append([]Record{leaked}, rest...)), ExitSecret},
			"接続文字列の混入":          {rawDir(t, append([]Record{connected}, rest...)), ExitSecret},
			"長い形の接続文字列の混入":      {rawDir(t, append([]Record{connectedLong}, rest...)), ExitSecret},
			"表に無い query_name":   {rawDir(t, append([]Record{renamed}, others...)), ExitViolation},
			"query_name の無い文":   {rawDir(t, append([]Record{unnamed}, others...)), ExitViolation},
			"流すと書いた文の記録の欠落":     {rawDir(t, append([]Record{unread}, others...)), ExitViolation},
			"固定した版と違う版の記録":      {rawDir(t, append([]Record{otherVersion}, rest...)), ExitViolation},
			"記録の後ろに別の JSON が続く": {fstest.MapFS{"T1-main.json": {Data: append(intact, "{}"...)}}, ExitFailure},
			"記録のフォルダが無い":        {missingFS{}, ExitFailure},
			"記録が JSON でない":      {fstest.MapFS{"T1-main.json": {Data: []byte("{")}}, ExitFailure},
			"記録に決めていない項目が入っている": {fstest.MapFS{"T1-main.json": {Data: []byte(`{"args":["x"]}`)}}, ExitFailure},
		} {
			t.Run(name+"なら、出力を書かず、観測した値も出さない", func(t *testing.T) {
				t.Parallel()
				files := newMemFiles()
				code, stderr := run(files, tc.raw)
				assert.Equal(t, tc.code, code)
				assert.NotContains(t, files.files, verifiedPath)
				assert.NotEmpty(t, stderr)
				assert.NotContains(t, stderr, "sqlaudit-password")
				assert.NotContains(t, stderr, "INSERT")
				assert.NotContains(t, stderr, "observed.")
			})
		}

		t.Run("最後の 1 件だけが別の commit の記録でも、出力を書かず、その commit も出さない", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[len(records)-1].Commit = fixtureHead
			files := newMemFiles()
			code, stderr := run(files, rawDir(t, records))
			assert.Equal(t, ExitViolation, code)
			assert.Equal(t, "commitMismatch case=T4/main op=0 batch=0 \n", stderr)
			assert.NotContains(t, files.files, verifiedPath)
		})

		t.Run("commit の項目が無い記録があれば、出力を書かない", func(t *testing.T) {
			t.Parallel()
			raw := rawDir(t, allRecords())
			const field = `"commit":"` + fixtureCommit + `",`
			require.Contains(t, string(raw["T1-main.json"].Data), field)
			raw["T1-main.json"].Data = bytes.Replace(raw["T1-main.json"].Data, []byte(field), nil, 1)
			files := newMemFiles()
			code, stderr := run(files, raw)
			assert.Equal(t, ExitViolation, code)
			assert.Equal(t, "commitMismatch case=T1/main op=0 batch=0 \n", stderr)
			assert.NotContains(t, files.files, verifiedPath)
		})

		t.Run("引数の数が違えば使い方を示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, ExitUsage, Run(nil, Env{Stderr: &bytes.Buffer{}}))
		})

		t.Run("走らせたコードが分からなければ、記録を読まずに失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			var stderr bytes.Buffer
			code := Run([]string{specPath, "raw", verifiedPath}, Env{
				Getenv: func(string) string { return "" }, Files: files, Stderr: &stderr,
			})
			assert.Equal(t, ExitFailure, code)
			assert.Contains(t, stderr.String(), ErrInvalidSource.Error())
			assert.NotContains(t, files.files, verifiedPath)
		})

		t.Run("期待値を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()
			code, _ := run(&memFiles{}, rawDir(t, allRecords()))
			assert.Equal(t, ExitFailure, code)
		})

		t.Run("期待値の形が正しくなければ失敗する", func(t *testing.T) {
			t.Parallel()
			code, _ := run(&memFiles{files: map[string][]byte{specPath: []byte("{}")}}, rawDir(t, allRecords()))
			assert.Equal(t, ExitFailure, code)
		})

		t.Run("出力を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			files.failWrite = true
			code, _ := run(files, rawDir(t, allRecords()))
			assert.Equal(t, ExitFailure, code)
		})
	})
}

func TestEnv_fail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("理由を 1 行で出し、渡した終了コードを返す", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			assert.Equal(t, ExitSecret, Env{Stderr: &stderr}.fail(ExitSecret, "reason"))
			assert.Equal(t, "reason\n", stderr.String())
		})
	})
}

func TestEnv_writeVerified(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出す内容に秘密の文字列があれば、書かずに失敗する", func(t *testing.T) {
			t.Parallel()
			files := newMemFiles()
			leaked := Verified{Source: Source{Commit: "secret"}}
			code := Env{Files: files, Stderr: &bytes.Buffer{}}.writeVerified(verifiedPath, leaked, []string{"secret"})
			assert.Equal(t, ExitSecret, code)
			assert.NotContains(t, files.files, verifiedPath)
		})
	})
}

func Test_readSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直下の JSON だけを読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSources(fstest.MapFS{
				"a.json": {Data: []byte("a")}, "b.txt": {Data: []byte("b")}, "sub/c.json": {Data: []byte("c")},
			})
			require.NoError(t, err)
			assert.Equal(t, [][]byte{[]byte("a")}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フォルダが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := readSources(missingFS{})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_containsAny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれか 1 つの記録にあれば真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, containsAny([][]byte{[]byte("a"), []byte("xsecretx")}, []string{"none", "secret"}))
		})

		t.Run("空の文字列は、どの記録にも一致させない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, containsAny([][]byte{[]byte("a")}, []string{""}))
		})
	})
}
