package main

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_decodeList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続けて並んだ項目を、import のパスで引ける形にする", func(t *testing.T) {
			t.Parallel()
			got, err := decodeList(strings.NewReader(`{"ImportPath":"a","Export":"x"}{"ImportPath":"b","GoFiles":["f.go"]}`))
			require.NoError(t, err)
			assert.Equal(t, map[string]listed{"a": {ImportPath: "a", Export: "x"}, "b": {ImportPath: "b", GoFiles: []string{"f.go"}}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で切れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := decodeList(strings.NewReader(`{"ImportPath":`))
			require.ErrorContains(t, err, "failed to parse package list")
		})
	})
}

func Test_loadUnits(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外部のテストがあれば、別のパッケージとして読む", func(t *testing.T) {
			t.Parallel()
			units, err := loadUnits(fixtureList(t), fixtureRoot+"idle")
			require.NoError(t, err)
			require.Len(t, units, 2)
			assert.Equal(t, "idle", units[0].pkg.Name())
			assert.Equal(t, "idle_test", units[1].pkg.Name())
		})

		t.Run("テストが無ければ、パッケージそのものを読む", func(t *testing.T) {
			t.Parallel()
			units, err := loadUnits(fixtureList(t), fixtureRoot+"good")
			require.NoError(t, err)
			assert.Len(t, units, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧に無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := loadUnits(fixtureList(t), "no/such")
			require.ErrorIs(t, err, errNotListed)
		})

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()
			pkgs := maps.Clone(fixtureList(t))
			broken := pkgs[fixtureRoot+"good"]
			broken.GoFiles = []string{"none.go"}
			pkgs[fixtureRoot+"good"] = broken
			_, err := loadUnits(pkgs, fixtureRoot+"good")
			require.ErrorContains(t, err, "failed to parse source")
		})
	})
}

func Test_loadUnit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルと型の情報を読む", func(t *testing.T) {
			t.Parallel()
			u, err := loadUnit(fixtureList(t), fixtureList(t)[fixtureRoot+"good"])
			require.NoError(t, err)
			assert.Len(t, u.files, 1)
			assert.NotEmpty(t, u.info.Types)
		})

		t.Run("読み替えの表にある import を、読み替えた先から読む", func(t *testing.T) {
			t.Parallel()
			pkgs := maps.Clone(fixtureList(t))
			pkgs["moved"] = pkgs[queryPath]
			delete(pkgs, queryPath)
			source := pkgs[fixtureRoot+"good"]
			source.ImportMap = map[string]string{queryPath: "moved"}
			_, err := loadUnit(pkgs, source)
			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の情報が無い import があれば失敗する", func(t *testing.T) {
			t.Parallel()
			pkgs := maps.Clone(fixtureList(t))
			delete(pkgs, queryPath)
			_, err := loadUnit(pkgs, pkgs[fixtureRoot+"good"])
			require.ErrorContains(t, err, "failed to type-check")
		})

		t.Run("構文が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "broken.go"), "package")
			_, err := loadUnit(nil, listed{Dir: dir, GoFiles: []string{"broken.go"}})
			require.ErrorContains(t, err, "failed to parse source")
		})
	})
}

func Test_checkImports(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("調べる対象とそのテストからの import を許す", func(t *testing.T) {
			t.Parallel()
			pkgs := map[string]listed{}
			for _, path := range []string{"a", "a [a.test]", "a_test [a.test]"} {
				pkgs[path] = listed{Imports: []string{"q"}}
			}
			require.NoError(t, checkImports(pkgs, "a", "q"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのパッケージが import していれば失敗する", func(t *testing.T) {
			t.Parallel()
			err := checkImports(map[string]listed{"b": {Imports: []string{"q"}}}, "a", "q")
			require.ErrorIs(t, err, errImported)
			assert.ErrorContains(t, err, "b")
		})
	})
}
