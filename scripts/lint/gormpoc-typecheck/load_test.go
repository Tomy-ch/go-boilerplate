package main

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// importedBy は、go list の key の項目にある、path からの import を断るかを確かめる試験を返します。
func importedBy(path, key string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		pkgs, err := decodeList(strings.NewReader(`{"ImportPath":"a"}{"ImportPath":"` + path + `","` + key + `":["q"]}`))
		require.NoError(t, err)
		err = checkImports(pkgs, "q", "a")
		require.ErrorIs(t, err, errImported)
		require.ErrorContains(t, err, path)
	}
}

// missing は、一覧の path の files 個目より後のファイルが別の 1 つに替わるか、0 で path そのものが無ければ、target を読まないことを確かめる試験を返します。
func missing(target, path string, files int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		pkgs := maps.Clone(fixtureList(t))
		short := pkgs[path]
		require.Greater(t, len(short.GoFiles), files)
		short.GoFiles = append(slices.Clone(short.GoFiles[:files]), "spare.go")
		pkgs[path] = short
		if files == 0 {
			delete(pkgs, path)
		}
		_, err := loadUnits(pkgs, target)
		require.ErrorIs(t, err, errNotListed)
		require.ErrorContains(t, err, path)
	}
}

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

		t.Run("同じパッケージが 2 回あれば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := decodeList(strings.NewReader(`{"ImportPath":"a"}{"ImportPath":"a"}`))
			require.ErrorIs(t, err, errTwice)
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

		internal, _ := testPaths(fixtureRoot + "outside")
		_, external := testPaths(fixtureRoot + "idle")
		t.Run("対象が無い", missing(fixtureRoot+"good", fixtureRoot+"good", 0))
		t.Run("あるはずの内部のテストが無い", missing(fixtureRoot+"outside", internal, 0))
		t.Run("内部のテストのファイルが、同じ数の別のものに替わっている", missing(fixtureRoot+"outside", internal, 1))
		t.Run("あるはずの外部のテストが無い", missing(fixtureRoot+"idle", external, 0))

		refused := func(change listed, want string) func(*testing.T) {
			return func(t *testing.T) {
				t.Parallel()
				_, err := loadUnits(map[string]listed{"a": change}, "a")
				require.ErrorContains(t, err, want)
			}
		}
		t.Run("読めないファイルがある", refused(listed{GoFiles: []string{"none.go"}}, "failed to parse source"))
		t.Run("cgo を使う", refused(listed{CgoFiles: []string{"c.go"}}, errCgo.Error()))
	})
}

func Test_testPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("内部と外部のテストの名前を返す", func(t *testing.T) {
			t.Parallel()
			internal, external := testPaths("a")
			assert.Equal(t, []string{"a [a.test]", "a_test [a.test]"}, []string{internal, external})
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
			require.ErrorContains(t, err, queryPath+": "+errNoExport.Error())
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
			used := listed{Imports: []string{"q"}}
			require.NoError(t, checkImports(map[string]listed{"a": used, "a [a.test]": used, "a_test [a.test]": used}, "q", "a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのパッケージからの import", importedBy("b", "Imports"))
		t.Run("一覧にテストの形が無い、内部のテストからの import", importedBy("b", "TestImports"))
		t.Run("一覧にテストの形が無い、外部のテストからの import", importedBy("b", "XTestImports"))
		t.Run("名前が _test で終わる、普通のパッケージからの import", importedBy("a_test", "Imports"))
		t.Run("対象のテストのために作り直した、ほかのパッケージからの import", importedBy("b [a.test]", "Imports"))

		t.Run("調べる対象が一覧に無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkImports(map[string]listed{}, "q", "a"), errNotListed)
		})
	})
}
