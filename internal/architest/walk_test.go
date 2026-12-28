package architest

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dependencyTreeDir は、npm / pnpm が依存を展開するディレクトリの名前です。依存には Go 実装を
// 同梱するパッケージがあり（ESLint が引く flatted の golang/）、第三者のコードをこのリポジトリの
// production code として数えてしまいます。go の走査系は node_modules を特別扱いしないため、
// .golangci.yaml と GO_TEST_EXCLUDE が持つのと同じ除外を、ファイルを直に歩く側にも置きます。
const dependencyTreeDir = "node_modules"

var genHeaderRe = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// moduleRoot は、本テストファイル位置（internal/architest）から辿ったモジュールルートを返します。
func moduleRoot(t *testing.T) string {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(thisFile), "..", "..")
}

// handlerRoot は、本テストファイルから見た internal/controller/handler の絶対パスを返します。
func handlerRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(thisFile), "..", "controller", "handler")
}

// isGeneratedGo は、生成物（ファイル名 or `// Code generated ... DO NOT EDIT.` ヘッダ）を判定する。
func isGeneratedGo(path string, lines []string) bool {
	base := filepath.Base(path)
	if strings.HasSuffix(base, ".gen.go") || strings.HasSuffix(base, ".sql.go") ||
		strings.HasSuffix(base, "_mock.go") || strings.HasSuffix(base, ".pb.go") {
		return true
	}
	for k := 0; k < len(lines) && k < 5; k++ {
		if genHeaderRe.MatchString(lines[k]) {
			return true
		}
	}
	return false
}

// moduleSubdirs は、モジュールルート配下の指定サブディレクトリの絶対パス群を返す。
func moduleSubdirs(t *testing.T, subs ...string) []string {
	t.Helper()
	root := moduleRoot(t)
	out := make([]string, 0, len(subs))
	for _, s := range subs {
		out = append(out, filepath.Join(root, s))
	}
	return out
}

// walkFiles は、dir 配下で want が真を返すファイルを読み、fn へ渡す。
// 名前が skipDirs のどれかに一致するディレクトリは、配下ごと飛ばす。
func walkFiles(dir string, want func(path string) bool, fn func(path string, content []byte), skipDirs ...string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			if slices.Contains(skipDirs, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !want(path) {
			return nil
		}

		content, err := pkgfs.OS{}.ReadFile(path)
		if err != nil {
			return err
		}
		fn(path, content)

		return nil
	})
}

// walkProductionGoFiles は、dir 配下の production code（テスト・生成物・mock を除く .go）を fn へ渡す。
// dir が無ければ何もしない（まだ実装されていない package を許すため）。
func walkProductionGoFiles(dir string, fn func(path string, content []byte)) error {
	matches, err := pkgfs.OS{}.Glob(dir)
	if err != nil || len(matches) == 0 {
		return err
	}

	return walkFiles(dir, isPlainGoFile, fn, "mock", dependencyTreeDir)
}

// isGoFile は、テストも含む Go ファイルかどうかを返します。
func isGoFile(path string) bool { return strings.HasSuffix(path, ".go") }

// isYAMLFile は、拡張子が .yaml のファイルかどうかを返します。
func isYAMLFile(path string) bool { return strings.HasSuffix(path, ".yaml") }

// testFilesExcept は、self という名前のファイルを除いた Go のテストファイルかを判定する関数を返します。
func testFilesExcept(self string) func(path string) bool {
	return func(path string) bool {
		return strings.HasSuffix(path, "_test.go") && filepath.Base(path) != self
	}
}

// isScannableGoFile は、テストを除いた Go ソースかを判定します。生成物は含みます。
func isScannableGoFile(path string) bool {
	return strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
}

// repoRelative は、報告用に root からの相対パスをスラッシュ区切りで返します。
func repoRelative(root, path string) string {
	return filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
}

// isPlainGoFile は、生成物でもテストでもない Go ファイルかどうかを返します。
func isPlainGoFile(path string) bool {
	return strings.HasSuffix(path, ".go") &&
		!strings.HasSuffix(path, "_test.go") &&
		!strings.HasSuffix(path, ".gen.go")
}

// isNotExist は、対象が存在しないだけのエラーかどうかを返します。
func isNotExist(err error) bool {
	return xerrors.Is(err, fs.ErrNotExist)
}

// readLines は、ファイルを行へ分割して返します。
func readLines(path string) ([]string, error) {
	src, err := pkgfs.OS{}.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return strings.Split(string(src), "\n"), nil
}

// plainGoFiles は、ディレクトリ直下の生成物でもテストでもない Go ファイルをソートして返します。
func plainGoFiles(dir string) ([]string, error) {
	matches, err := pkgfs.OS{}.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}

	paths := []string{}
	for _, m := range matches {
		if isPlainGoFile(m) {
			paths = append(paths, m)
		}
	}
	sort.Strings(paths)

	return paths, nil
}

func Test_isGeneratedGo(t *testing.T) {
	t.Parallel()

	plain := strings.Split("package p\n\nfunc f() {}\n", "\n")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gen.go 接尾辞を生成物と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a.gen.go"), plain))
		})

		t.Run("sql.go 接尾辞を生成物と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a.sql.go"), plain))
		})

		t.Run("_mock.go 接尾辞を生成物と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a_mock.go"), plain))
		})

		t.Run("pb.go 接尾辞を生成物と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a.pb.go"), plain))
		})

		t.Run("先頭5行以内の生成ヘッダを生成物と判定する", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split("// Code generated by tool. DO NOT EDIT.\n\npackage p\n", "\n")

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a.go"), lines))
		})

		t.Run("先頭5行目ちょうどの生成ヘッダを生成物と判定する", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split(
				"//go:build !ignore\n\npackage p\n\n// Code generated by tool. DO NOT EDIT.\n", "\n",
			)

			assert.True(t, isGeneratedGo(filepath.Join("internal", "p", "a.go"), lines))
		})

		t.Run("接尾辞もヘッダも無いファイルは生成物と判定しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isGeneratedGo(filepath.Join("internal", "p", "a.go"), plain))
		})

		t.Run("先頭5行より後の生成ヘッダは生成物と判定しない", func(t *testing.T) {
			t.Parallel()
			lines := strings.Split(
				"package p\n\n\n\n\n// Code generated by tool. DO NOT EDIT.\n", "\n",
			)

			assert.False(t, isGeneratedGo(filepath.Join("internal", "p", "a.go"), lines))
		})
	})
}

func Test_walkFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件に合うファイルだけを中身とともに渡す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "a.go"), []byte("package a"), 0o600))
			require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "b.txt"), []byte("text"), 0o600))

			seen := map[string]string{}
			require.NoError(t, walkFiles(dir, isGoFile, func(path string, content []byte) {
				seen[filepath.Base(path)] = string(content)
			}))
			assert.Equal(t, map[string]string{"a.go": "package a"}, seen)
		})

		t.Run("名前を渡したディレクトリだけを配下ごと飛ばす", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for _, sub := range []string{"impl", "mock", dependencyTreeDir} {
				require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Join(dir, sub, "nested"), 0o750))
				require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, sub, "nested", "x.go"), []byte("x"), 0o600))
			}

			var seen []string
			require.NoError(t, walkFiles(dir, isGoFile, func(path string, _ []byte) {
				seen = append(seen, repoRelative(dir, path))
			}, dependencyTreeDir))
			assert.Equal(t, []string{"impl/nested/x.go", "mock/nested/x.go"}, seen)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起点のディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			err := walkFiles(filepath.Join(t.TempDir(), "missing"), isGoFile, func(string, []byte) { t.Fatal("must not be called") })

			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_testFilesExcept(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した名前のファイルだけをテストファイルから外す", func(t *testing.T) {
			t.Parallel()

			want := testFilesExcept("self_test.go")

			assert.True(t, want("internal/p/other_test.go"))
			assert.False(t, want("internal/p/self_test.go"))
		})

		t.Run("テストでない Go ファイルは対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, testFilesExcept("self_test.go")("internal/p/a.go"))
		})
	})
}

func Test_walkProductionGoFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テスト・生成物を除いた .go だけを渡す", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for _, name := range []string{"a.go", "a_test.go", "b.gen.go", "d.txt"} {
				require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600))
			}

			var seen []string
			require.NoError(t, walkProductionGoFiles(dir, func(path string, _ []byte) { seen = append(seen, filepath.Base(path)) }))
			assert.Equal(t, []string{"a.go"}, seen)
		})

		t.Run("無いディレクトリは何もしない", func(t *testing.T) {
			t.Parallel()

			missing := filepath.Join(t.TempDir(), "missing")
			require.NoError(t, walkProductionGoFiles(missing, func(string, []byte) { t.Fatal("must not be called") }))
		})

		t.Run("mock と node_modules は丸ごと飛ばす", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for _, sub := range []string{"mock", "node_modules", "impl"} {
				require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Join(dir, sub), 0o750))
				require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, sub, "x.go"), []byte("x"), 0o600))
			}

			var seen []string
			require.NoError(t, walkProductionGoFiles(dir, func(path string, _ []byte) {
				seen = append(seen, filepath.Base(filepath.Dir(path)))
			}))
			assert.Equal(t, []string{"impl"}, seen)
		})
	})
}

// Test_isScannableGoFile は、走査対象の絞り込みを固定する。テストファイルを除外し損なうと、
// このファイル自身に埋め込んだ合成フィクスチャが実在のルート登録として索引に混入する。
func Test_isScannableGoFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("production code の Go ソースは走査対象になる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isScannableGoFile("internal/controller/handler/metrics/metrics_handler.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テストファイルは走査対象外になる", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isScannableGoFile("internal/architest/route_spec_parity_test.go"))
		})

		t.Run("Go ソース以外は走査対象外になる", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isScannableGoFile("internal/controller/handler/README.md"))
		})
	})
}

// Test_repoRelative は、違反報告に絶対パスが漏れないことを固定する。
func Test_repoRelative(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator)+"tmp", "repo")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルート配下のパスをスラッシュ区切りの相対パスにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"internal/architest/route_spec_parity_test.go",
				repoRelative(root, filepath.Join(root, "internal", "architest", "route_spec_parity_test.go")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルート配下でないパスはそのまま返す", func(t *testing.T) {
			t.Parallel()

			outside := filepath.Join(string(filepath.Separator)+"other", "x.go")

			assert.Equal(t, filepath.ToSlash(outside), repoRelative(root, outside))
		})
	})
}

func Test_isPlainGoFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("通常の Go ファイルは走査する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isPlainGoFile("internal/usecase/purchase/event/created.go"))
		})

		t.Run("テストファイルは走査しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isPlainGoFile("internal/usecase/purchase/event/created_test.go"))
		})

		t.Run("生成物は走査しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isPlainGoFile("internal/usecase/purchase/event/created.gen.go"))
		})

		t.Run("Go ファイルでないものは走査しない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isPlainGoFile("internal/usecase/purchase/event/payload_parity.yaml"))
		})
	})
}
