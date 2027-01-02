package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/markers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("--dry-run では、何も書かずに一覧を出す", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			before := readTree(t, root)
			var out bytes.Buffer

			require.NoError(t, run(t.Context(), root, []string{"--dry-run"}, &out, io.Discard))

			assert.Equal(t, before, readTree(t, root))
			assert.Contains(t, out.String(), "【Dry Run】削除対象: ")
			assert.Contains(t, out.String(), "次の手順:")
		})

		t.Run("引数が無ければ、撤去する", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			var out bytes.Buffer

			require.NoError(t, run(t.Context(), root, nil, &out, io.Discard))

			assert.NoDirExists(t, filepath.Join(root, "internal/domain/user"))
			assert.Contains(t, out.String(), "✅ 削除とマーカー除去が完了しました。")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数では、何も書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			before := readTree(t, root)

			require.Error(t, run(t.Context(), root, []string{"--dryrun"}, io.Discard, io.Discard))

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("余分な引数では、何も書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			before := readTree(t, root)

			require.ErrorIs(t, run(t.Context(), root, []string{"dry-run"}, io.Discard, io.Discard), cliargs.ErrCount)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("使い方を求められたら、撤去しない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			before := readTree(t, root)

			require.ErrorIs(t, run(t.Context(), root, []string{"-h"}, io.Discard, io.Discard), flag.ErrHelp)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("撤去に失敗したら、そこまでの出力と理由を返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"a.go": "// " + marker + ":begin\n", "scripts/setup/README.md": ""})
			var out bytes.Buffer

			require.ErrorIs(t, run(t.Context(), root, nil, &out, io.Discard), markers.ErrBlockNotEnded)

			assert.Contains(t, out.String(), "削除を開始します")
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.Context(), sampleTree(t), []string{"--dry-run"}, brokenWriter{}, io.Discard), errWrite)
		})
	})
}

func Test_remove(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言したパスと印と workflow の宣言を落とし、ほかは残す", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)

			require.NoError(t, remove(t.Context(), root, false, &strings.Builder{}))

			assert.Equal(t, "package app\n\nvar core = 2\n", read(t, root, "internal/app.go"))
			assert.Equal(t, "規則\n", read(t, root, "docs/rules.md"))
			assert.NoDirExists(t, filepath.Join(root, "internal/domain"))
			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/remove-sample-api"))
			assert.FileExists(t, filepath.Join(root, "scripts/setup/verify-sample-removal/main.go"))
			assert.NotContains(t, read(t, root, ".github/settings/checks.json"), "sample-removal-check.yaml")
			assert.Contains(t, read(t, root, ".github/settings/checks.json"), "go-lint.yaml")
		})

		t.Run("dry-run の一覧は、本番で消して書き換えるものと同じ", func(t *testing.T) {
			t.Parallel()

			bullets := func(dryRun bool) []string {
				root := sampleTree(t)
				marked := "// " + marker + ":begin\n// " + marker + ":end\n"
				require.NoError(t, os.WriteFile(filepath.Join(root, "internal/domain/user/marked.go"), []byte(marked), 0o600))

				var report strings.Builder
				require.NoError(t, remove(t.Context(), root, dryRun, &report))

				return slices.DeleteFunc(strings.Split(report.String(), "\n"), func(line string) bool { return !strings.HasPrefix(line, "  - ") })
			}

			preview, actual := bullets(true), bullets(false)

			require.Contains(t, preview, "  - internal/app.go (3 行)")
			require.Greater(t, len(actual), len(preview))
			assert.Equal(t, preview, actual[:len(preview)])
		})

		t.Run("ほかの道具が無ければ、自分と共有の部品を消して記録に載せる", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, "scripts/setup/replace-module")))

			require.NoError(t, remove(t.Context(), root, false, &strings.Builder{}))

			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/remove-sample-api"))
			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/lib"))
			assert.Contains(t, read(t, root, snapshotFile), `"scripts/setup/lib"`)
		})

		t.Run("サンプルを消した後の番号を詰め、元と先を記録に載せる", func(t *testing.T) {
			t.Parallel()

			root := numberedTree(t)
			var report strings.Builder

			require.NoError(t, remove(t.Context(), root, false, &report))

			assert.Equal(t, migrationsDir+"/000020_b.up.sql", read(t, root, migrationsDir+"/000002_b.up.sql"))
			assert.Equal(t, migrationsDir+"/000020_b.down.sql", read(t, root, migrationsDir+"/000002_b.down.sql"))
			assert.NoFileExists(t, filepath.Join(root, migrationsDir, "000020_b.up.sql"))
			assert.NoFileExists(t, filepath.Join(root, sampleMigration+".up.sql"))

			var recorded snapshot

			require.NoError(t, json.Unmarshal([]byte(read(t, root, snapshotFile)), &recorded))
			require.Len(t, recorded.Renumbered, 2)
			assert.Equal(t, migrationsDir+"/000020_b.down.sql", recorded.Renumbered[0].From)
			assert.Equal(t, migrationsDir+"/000002_b.down.sql", recorded.Renumbered[0].To)
			assert.Equal(t, migrationsDir+"/000020_b.up.sql", recorded.Renumbered[1].From)
			assert.Equal(t, migrationsDir+"/000002_b.up.sql", recorded.Renumbered[1].To)
			assert.Contains(t, report.String(), "番号の詰め直し完了: 2 ファイル")
		})

		t.Run("撤去の前の commit と、その時点での違いと、残留を探す語を記録に載せる", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "docs/rules.md")))
			require.NoError(t, os.WriteFile(filepath.Join(root, "docs/new.md"), nil, 0o600))
			git(t, root, "add", "docs/new.md")

			require.NoError(t, remove(t.Context(), root, false, &strings.Builder{}))

			var recorded snapshot

			require.NoError(t, json.Unmarshal([]byte(read(t, root, snapshotFile)), &recorded))
			assert.Equal(t, strings.TrimSpace(git(t, root, "rev-parse", "HEAD")), recorded.BaseCommit)
			assert.Equal(t, []string{"docs/rules.md"}, recorded.MissingBefore)
			assert.Equal(t, []string{"docs/new.md"}, recorded.AddedBefore)
			assert.Equal(t, residueWords(), recorded.Residues)
		})

		t.Run("詰めるファイルが印を持っていたら、印を落とした後のハッシュを記録に載せる", func(t *testing.T) {
			t.Parallel()

			root := numberedTree(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, migrationsDir, "000020_b.up.sql"), []byte("hello\n-- # "+marker+":line\n"), 0o600))

			require.NoError(t, remove(t.Context(), root, false, &strings.Builder{}))

			var recorded snapshot

			require.NoError(t, json.Unmarshal([]byte(read(t, root, snapshotFile)), &recorded))
			require.Len(t, recorded.Renumbered, 2)
			assert.Equal(t, "hello\n", read(t, root, migrationsDir+"/000002_b.up.sql"))
			assert.Equal(t, sha256HelloLine, recorded.Renumbered[1].SHA256)
		})

		t.Run("dry-run では、詰める予定を出して何も変えない", func(t *testing.T) {
			t.Parallel()

			root := numberedTree(t)
			before := readTree(t, root)
			var report strings.Builder

			require.NoError(t, remove(t.Context(), root, true, &report))

			assert.Equal(t, before, readTree(t, root))
			assert.Contains(t, report.String(), "000020_b.up.sql -> 000002_b.up.sql")
		})

		t.Run("もう一度走らせても、同じ木のまま成功する", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, remove(t.Context(), root, false, &strings.Builder{}))
			before := readTree(t, root)
			var report strings.Builder

			require.NoError(t, remove(t.Context(), root, false, &report))

			// 記録には、そのときの Git の状態が入る。
			after := readTree(t, root)
			delete(before, snapshotFile)
			delete(after, snapshotFile)
			assert.Equal(t, before, after)
			assert.Contains(t, report.String(), "\n削除完了: 0 パス\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Git の状態を読めなければ、dry-run でも本番でも何も書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, ".git")))
			require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: missing\n"), 0o600))
			before := readTree(t, root)

			for _, dryRun := range []bool{true, false} {
				require.ErrorContains(t, remove(t.Context(), root, dryRun, &strings.Builder{}), "撤去の前の Git の状態を読めません")
			}

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("残る組が揃っていなければ、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := numberedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, migrationsDir, "000020_b.down.sql")))
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), errMigrationPair)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("印の対応が取れなければ、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, "z.go"), []byte("// "+marker+":end\n"), 0o600))
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), markers.ErrBlockNotBegun)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("リンクを通ってルートの外を消すことになるなら、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			outside := newTree(t, map[string]string{"user/keep.txt": "残す"})
			require.NoError(t, os.RemoveAll(filepath.Join(root, "internal/domain")))
			require.NoError(t, os.Symlink(outside, filepath.Join(root, "internal/domain")))
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), files.ErrOutsideRoot)

			assert.Equal(t, before, readTree(t, root))
			assert.Equal(t, "残す", read(t, outside, "user/keep.txt"))
		})

		t.Run("道具の置き場が無い木では、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"internal/domain/user/user.go": "", "a.go": "x // " + marker + ":line\n"})
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), os.ErrNotExist)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("workflow の宣言を読めなければ、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, ".github/settings/checks.json"), []byte("{"), 0o600))
			before := readTree(t, root)

			require.ErrorContains(t, remove(t.Context(), root, false, &strings.Builder{}), "検査の宣言を読めません")

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("基準値が壊れていれば、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, markerbaseline.File), []byte("null"), 0o600))
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), markerbaseline.ErrShape)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("基準値を書き直せないなら、何も書かない", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := sampleTree(t)
			require.NoError(t, os.Chmod(filepath.Join(root, markerbaseline.File), 0o400))
			before := readTree(t, root)

			require.ErrorIs(t, remove(t.Context(), root, false, &strings.Builder{}), os.ErrPermission)

			assert.Equal(t, before, readTree(t, root))
		})

		t.Run("途中で止まったら、番号を詰める予定だった元と先を出す", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := numberedTree(t)
			lock(t, filepath.Join(root, migrationsDir), 0o500)
			var report strings.Builder

			require.ErrorContains(t, remove(t.Context(), root, false, &report), restoreHint)

			assert.Contains(t, report.String(), migrationsDir+"/000020_b.up.sql -> 000002_b.up.sql")
		})

		t.Run("消せないものがあれば失敗し、撤去の記録も基準値も書かない", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := sampleTree(t)
			locked := filepath.Join(root, "internal/domain")
			lock(t, locked, 0o500)

			err := remove(t.Context(), root, false, &strings.Builder{})

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, "internal/domain/user を消せません")
			require.ErrorContains(t, err, restoreHint)

			assert.NoFileExists(t, filepath.Join(root, snapshotFile))
			assert.JSONEq(t, `{"internal/app.go": 2}`, read(t, root, markerbaseline.File))
		})
	})
}

func Test_apply(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印と宣言を落としたファイルと、消したパスを返す", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)

			got, err := apply(root, false)

			require.NoError(t, err)
			assert.Equal(t, sampleRemoval, got)
			assert.NoDirExists(t, filepath.Join(root, "internal/domain/user"))
		})

		t.Run("dry-run では、同じ結果を返して書かない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			before := readTree(t, root)

			got, err := apply(root, true)

			require.NoError(t, err)
			assert.Equal(t, sampleRemoval, got)
			assert.Equal(t, before, readTree(t, root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リンクを通ってルートの外を指すパスは、消さない", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			outside := newTree(t, map[string]string{"user/keep.txt": "残す"})
			require.NoError(t, os.RemoveAll(filepath.Join(root, "internal/domain")))
			require.NoError(t, os.Symlink(outside, filepath.Join(root, "internal/domain")))

			_, err := apply(root, false)

			require.ErrorIs(t, err, files.ErrOutsideRoot)
			assert.Equal(t, "残す", read(t, outside, "user/keep.txt"))
		})
	})
}

func Test_finish(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("撤去の記録と基準値を、撤去した後の木に合わせる", func(t *testing.T) {
			t.Parallel()

			root := sampleTree(t)
			require.NoError(t, os.WriteFile(filepath.Join(root, markerbaseline.File), []byte(`{"gone.go": 5}`), 0o600))
			var report strings.Builder

			require.NoError(t, finish(root, true, removal{}, &report))

			assert.JSONEq(t, `{"internal/app.go": 2}`, read(t, root, markerbaseline.File))
			assert.Contains(t, read(t, root, snapshotFile), `"internal/domain/user"`)
			assert.Contains(t, report.String(), "ベースラインを撤去後のツリーで引き直しました")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/lib"))
		})

		t.Run("基準値が無かったなら、作らない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"scripts/setup/replace-module/main.go": ""})
			var report strings.Builder

			require.NoError(t, finish(root, false, removal{}, &report))

			assert.NoFileExists(t, filepath.Join(root, markerbaseline.File))
			assert.NotContains(t, report.String(), "ベースライン")
		})

		t.Run("ほかの道具が残っていなければ、共有の部品も消して記録に載せる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{
				"scripts/setup/lib/a.go":                      "// " + marker + ":begin\n// " + marker + ":end\n",
				"scripts/setup/verify-sample-removal/main.go": "",
				markerbaseline.File:                           `{"scripts/setup/lib/a.go": 2}`,
			})
			var report strings.Builder

			require.NoError(t, finish(root, true, removal{}, &report))

			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/lib"))
			assert.Contains(t, read(t, root, snapshotFile), `"scripts/setup/lib"`)
			assert.Contains(t, report.String(), "setup/lib も撤去しました")
			assert.JSONEq(t, `{}`, read(t, root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具の置き場を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, finish(t.TempDir(), false, removal{}, &strings.Builder{}), os.ErrNotExist)
		})

		t.Run("撤去の記録を書けなければ、共有の部品を消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"scripts/setup/lib/a.go": "", snapshotFile + "/a": ""})

			require.ErrorContains(t, finish(root, false, removal{}, &strings.Builder{}), "撤去の記録を書き込めません")

			assert.FileExists(t, filepath.Join(root, "scripts/setup/lib/a.go"))
		})

		t.Run("共有の部品を消せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := newTree(t, map[string]string{"scripts/setup/lib/a.go": ""})
			locked := filepath.Join(root, "scripts/setup/lib")
			lock(t, locked, 0o500)

			err := finish(root, false, removal{}, &strings.Builder{})

			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, "scripts/setup/lib を消せません")
		})

		t.Run("基準値を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"scripts/setup/lib/a.go": ""})

			require.ErrorContains(t, finish(root, true, removal{}, &strings.Builder{}), "基準値を書き込めません")
		})
	})
}

func Test_baselineExists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在れば真", func(t *testing.T) {
			t.Parallel()

			found, err := baselineExists(sampleTree(t))

			require.NoError(t, err)
			assert.True(t, found)
		})

		t.Run("無ければ偽", func(t *testing.T) {
			t.Parallel()

			found, err := baselineExists(t.TempDir())

			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := sampleTree(t)
			require.NoError(t, os.Chmod(filepath.Join(root, markerbaseline.File), 0o400))

			_, err := baselineExists(root)

			require.ErrorIs(t, err, os.ErrPermission)
		})

		t.Run("壊れていれば、無いとは扱わずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := baselineExists(newTree(t, map[string]string{markerbaseline.File: "{"}))

			require.Error(t, err)
		})
	})
}

func Test_rewriteBaseline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("いまの木の印を数えて書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{markerbaseline.File: "{}", "a.go": "x // " + marker + ":line\n"})

			require.NoError(t, rewriteBaseline(root))

			assert.JSONEq(t, `{"a.go": 1}`, read(t, root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("木を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.Error(t, rewriteBaseline(filepath.Join(t.TempDir(), "missing")))
		})
	})
}
