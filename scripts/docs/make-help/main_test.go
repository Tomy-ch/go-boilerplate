package main

import (
	"bytes"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

var errWrite = xerrors.New("write failed")

type failingWriter struct{}

type unreadableFS struct{ fstest.MapFS }

func (failingWriter) Write([]byte) (int, error) { return 0, errWrite }

func (unreadableFS) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を標準出力へ、説明の無い宣言を標準エラーへ出す", func(t *testing.T) {
			t.Parallel()

			repo := fstest.MapFS{".makefiles/a.mk": {Data: []byte(".PHONY: a ## A\n.PHONY: hidden\n")}}

			var stdout, stderr bytes.Buffer
			require.NoError(t, run(repo, &stdout, &stderr))
			assert.Equal(t,
				"📦 Makeターゲット一覧\n-------------------------------------------\n🛠  a                        A\n",
				stdout.String())
			assert.Equal(t,
				"⚠️  .makefiles/a.mk: .PHONY: hidden — 説明コメント(## ...)が無いため一覧から除外しました\n",
				stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("材料を読めなければ何も出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer
			require.ErrorIs(t, run(fstest.MapFS{}, &stdout, io.Discard), fs.ErrNotExist)
			assert.Empty(t, stdout.String())
		})

		t.Run("一覧を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			repo := fstest.MapFS{".makefiles/a.mk": {Data: []byte(".PHONY: a ## A")}}
			require.ErrorIs(t, run(repo, failingWriter{}, io.Discard), errWrite)
		})

		t.Run("警告を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			repo := fstest.MapFS{".makefiles/a.mk": {Data: []byte(".PHONY: hidden")}}
			require.ErrorIs(t, run(repo, io.Discard, failingWriter{}), errWrite)
		})
	})
}

func Test_collectMakefiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下の階層まで .mk だけを集め、パスの順に並べる", func(t *testing.T) {
			t.Parallel()

			repo := fstest.MapFS{
				".makefiles/z.mk":        {Data: []byte("z")},
				".makefiles/go/test.mk":  {Data: []byte("test")},
				".makefiles/go-extra.mk": {Data: []byte("extra")},
				".makefiles/README.md":   {Data: []byte("## 見出し")},
				"other/x.mk":             {Data: []byte("x")},
			}

			got, err := collectMakefiles(repo)
			require.NoError(t, err)
			assert.Equal(t, []makefileSource{
				{path: ".makefiles/go-extra.mk", content: "extra"},
				{path: ".makefiles/go/test.mk", content: "test"},
				{path: ".makefiles/z.mk", content: "z"},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := collectMakefiles(fstest.MapFS{})
			require.ErrorIs(t, err, fs.ErrNotExist)
		})

		t.Run(".mk が 1 つも無ければ、空の一覧にせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := collectMakefiles(fstest.MapFS{".makefiles/README.md": {}})
			require.ErrorIs(t, err, errNoMakefiles)
		})

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			repo := unreadableFS{fstest.MapFS{".makefiles/a.mk": {}}}
			_, err := collectMakefiles(repo)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}
