package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markers"
	"go-boilerplate/scripts/setup/lib/markertree"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hasResidue(line string) bool {
	return slices.ContainsFunc(residueWords(), func(word string) bool {
		return strings.Contains(strings.ToLower(line), strings.ToLower(word))
	})
}

func isKeptSource(rel string) bool {
	return isSourcePath(rel) && strings.HasSuffix(rel, ".go") &&
		!strings.HasSuffix(rel, "_test.go") && !strings.HasSuffix(rel, ".gen.go") && isScanTarget(rel)
}

// keptLines は、撤去の後に残る Go のソースの行を返す。自分の import のモジュール名は落とす。
func keptLines(t *testing.T, root string) []string {
	t.Helper()

	first, _, _ := strings.Cut(read(t, root, "go.mod"), "\n")
	module := strings.TrimPrefix(first, "module ")
	sources, err := files.List(root, func(rel string) bool {
		return !isSourcePath(rel + "/")
	}, isKeptSource)
	require.NoError(t, err)

	lines := make([]string, 0, len(sources))

	for _, rel := range sources {
		kept, err := markers.Strip(read(t, root, rel), marker)
		require.NoError(t, err, rel)

		lines = append(lines, strings.Split(strings.ReplaceAll(kept.Content, `"`+module+`/`, `"`), "\n")...)
	}

	return lines
}

func Test_registeredPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのドメインのパスを、宣言の順に返す", func(t *testing.T) {
			t.Parallel()

			got := registeredPaths()

			for _, domain := range sampleDomains {
				require.GreaterOrEqual(t, len(got), len(domain.paths), domain.name)
				assert.Equal(t, domain.paths, got[:len(domain.paths)], domain.name)
				got = got[len(domain.paths):]
			}

			assert.Empty(t, got)
		})
	})
}

func Test_residueWords(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのドメインの、残留を探す語を、宣言の順に返す", func(t *testing.T) {
			t.Parallel()

			got := residueWords()

			for _, domain := range sampleDomains {
				require.GreaterOrEqual(t, len(got), len(domain.residues), domain.name)
				assert.True(t, slices.Equal(domain.residues, got[:len(domain.residues)]), domain.name)
				got = got[len(domain.residues):]
			}

			assert.Empty(t, got)
		})

		t.Run("撤去の後に残り得る行の例に、残留を探す語が当たる", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				`"example/internal/usecase/cart"`,
				`"example/internal/controller/job/cartgc"`,
				`"example/internal/domain/campaign"`,
				`"example/internal/controller/handler/v1/users/me/coupons"`,
				`"example/internal/usecase/purchase"`,
				`"example/internal/infrastructure/rdb/dao/gen/app/query"`,
				`"example/internal/infrastructure/rdb/command_service/user"`,
				`"example/internal/usecase/product/status"`,
				`"example/internal/infrastructure/rdb/query_service/product"`,
				`"example/internal/infrastructure/rdb/command_service/product"`,
				`"example/internal/infrastructure/webapi/address"`,
				`"example/internal/usecase/boundary/exchangerate"`,
				`"example/internal/controller/job/userpurge"`,
				`table: "user_roles"`,
				`CampaignUsecase campaign.Usecase`,
				`provide(NewCouponRepository)`,
				`cfg, err := newQueueConfig(outbox)`,
			} {
				assert.True(t, hasResidue(line), line)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残留を探す語が、汎用のコードの行に当たらない", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				`// production code のアドレス（address）`,
				`ORDER BY created_at`,
				`product := a * b`,
				`UserID uuid.UUID`,
				`ConsumerQueueConfig{env: cfg.ConsumerQueue}`,
				`"example/internal/usecase/tools/money"`,
				`token.NewFileSet()`,
			} {
				assert.False(t, hasResidue(line), line)
			}
		})

		t.Run("消す Go のディレクトリに、残留を探す語が当たらない物が無い", func(t *testing.T) {
			t.Parallel()

			missed := slices.DeleteFunc(registeredPaths(), func(rel string) bool {
				return !isSourcePath(rel) || strings.HasSuffix(rel, ".go") || hasResidue(rel)
			})

			assert.Empty(t, missed)
		})

		t.Run("撤去の後に残る Go のソースに、残留を探す語が無い", func(t *testing.T) {
			t.Parallel()

			lines := keptLines(t, repository(t))
			require.NotEmpty(t, lines)

			for _, line := range lines {
				assert.False(t, hasResidue(line), line)
			}
		})
	})
}

func Test_stripFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印を落としたファイルと行数を返す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{
				"a.go":              "keep\nx // " + marker + ":line\n",
				"b.go":              "keep\n",
				"vendor/v.go":       "x // " + marker + ":line\n",
				".git/v":            "x // " + marker + ":line\n",
				"node_modules/v.js": "x // " + marker + ":line\n",
				"sub/vendor/v.go":   "x // " + marker + ":line\n",
				"docs/coverage/c":   "x // " + marker + ":line\n",
			})

			got, err := stripFiles(root, false)

			require.NoError(t, err)
			assert.Equal(t, []markertree.File{{Path: "a.go", Removed: 1}}, got)
			assert.Equal(t, "keep\n", read(t, root, "a.go"))
			assert.Contains(t, read(t, root, "vendor/v.go"), marker)
			assert.Contains(t, read(t, root, ".git/v"), marker)
			assert.Contains(t, read(t, root, "node_modules/v.js"), marker)
			assert.Contains(t, read(t, root, "sub/vendor/v.go"), marker)
			assert.Contains(t, read(t, root, "docs/coverage/c"), marker)
		})

		t.Run("dry-run では、同じ一覧を返して書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"a.go": "keep\nx // " + marker + ":line\n"})
			before := readTree(t, root)

			got, err := stripFiles(root, true)

			require.NoError(t, err)
			assert.Equal(t, []markertree.File{{Path: "a.go", Removed: 1}}, got)
			assert.Equal(t, before, readTree(t, root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の誤りは、ファイルの名前を添えて返す", func(t *testing.T) {
			t.Parallel()

			_, err := stripFiles(newTree(t, map[string]string{"a.go": "// " + marker + ":begin\n"}), false)

			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
			require.ErrorContains(t, err, "a.go")
		})

		t.Run("木を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := stripFiles(filepath.Join(t.TempDir(), "missing"), false)

			require.Error(t, err)
		})
	})
}

func Test_isScanTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残るファイルは対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isScanTarget("internal/di/module/job.go"))
			assert.True(t, isScanTarget("docs/portal/manifest.yaml"))
			assert.True(t, isScanTarget("docs/rules.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物は対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isScanTarget("docs/portal/guides/a.md"))
			assert.False(t, isScanTarget("docs/coverage/a"))
			assert.False(t, isScanTarget("docs/db-schema/a"))
			assert.False(t, isScanTarget("docs/godoc/a"))
			assert.False(t, isScanTarget("graphify-out/graph.json"))
			assert.False(t, isScanTarget("tmp/a"))
		})

		t.Run("丸ごと消すものは対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isScanTarget("internal/domain/user/user.go"))
			assert.False(t, isScanTarget("internal/di/module/token.go"))
		})

		t.Run("名前の先頭が同じだけの別のパスは、対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isScanTarget("internal/domain/username/a.go"))
			assert.True(t, isScanTarget("tmpl/a"))
		})

		t.Run("印の形を説明として持つファイルは対象にしない", func(t *testing.T) {
			t.Parallel()

			for _, rel := range markerLiteralFiles {
				assert.False(t, isScanTarget(rel), rel)
			}
		})
	})
}

func Test_writeSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したパスを、検証の道具が読む形で書く", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{snapshotFile: "古い記録がここに長く残っている"})
			moved := []renumbering{{From: "a", To: "b"}}

			require.NoError(t, writeSnapshot(root, snapshot{RegisteredPaths: []string{"b", "a<b"}, Residues: []string{"w"}, Renumbered: moved}))

			var got snapshot
			require.NoError(t, json.Unmarshal([]byte(read(t, root, snapshotFile)), &got))
			assert.Equal(t, snapshot{RegisteredPaths: []string{"b", "a<b"}, Residues: []string{"w"}, Renumbered: moved}, got)
			assert.Contains(t, read(t, root, snapshotFile), `"from": "a"`)
		})

		t.Run("前の記録がリンクなら、リンク先を残して置き換える", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"scripts/setup/README.md": ""})
			outside := newTree(t, map[string]string{"keep.json": "残す"})
			require.NoError(t, os.Symlink(filepath.Join(outside, "keep.json"), filepath.Join(root, snapshotFile)))

			require.NoError(t, writeSnapshot(root, snapshot{RegisteredPaths: []string{"a"}, Residues: []string{"w"}}))

			assert.Equal(t, "残す", read(t, outside, "keep.json"))
			assert.JSONEq(t, `{"registeredPaths":["a"],"residues":["w"],"baseCommit":""}`, read(t, root, snapshotFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, writeSnapshot(t.TempDir(), snapshot{}), os.ErrNotExist)
		})
	})
}

func Test_removeEmptyDirectories(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空になった祖先を、深い順に消す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"a/keep.go": ""})
			require.NoError(t, os.MkdirAll(filepath.Join(root, "a/b/c"), 0o750))

			assert.Equal(t, []string{"a/b/c", "a/b"}, removeEmptyDirectories(root, []string{"a/b/c/x.go"}))

			assert.FileExists(t, filepath.Join(root, "a/keep.go"))
		})

		t.Run("既に無い祖先は飛ばす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, removeEmptyDirectories(t.TempDir(), []string{"a/b/x.go"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("祖先がシンボリックリンクなら、リンクを消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, map[string]string{"real/x": ""})
			require.NoError(t, os.Symlink("real", filepath.Join(root, "link")))

			assert.Empty(t, removeEmptyDirectories(root, []string{"link/y.go"}))

			_, err := os.Lstat(filepath.Join(root, "link"))
			require.NoError(t, err)
		})
	})
}

func Test_ancestors(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("祖先を、重複なく深い順に返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a/b/c", "a/b", "a", "d"}, ancestors([]string{"a/x.go", "a/b/c/y.go", "a/b/z.go", "d/w.go"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの直下は候補にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, ancestors([]string{"docs"}))
		})
	})
}

func Test_unusedSharedPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの道具が残っていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			got, err := unusedSharedPaths(newTree(t, map[string]string{"scripts/setup/lib/a": "", "scripts/setup/other-tool/a": ""}))

			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("道具が 1 つも無くても、共有の部品を返す", func(t *testing.T) {
			t.Parallel()

			got, err := unusedSharedPaths(newTree(t, map[string]string{"scripts/setup/README.md": ""}))

			require.NoError(t, err)
			assert.Equal(t, []string{"scripts/setup/lib"}, got)
		})

		t.Run("残るのが撤去の道具とファイルだけなら、共有の部品を返す", func(t *testing.T) {
			t.Parallel()

			got, err := unusedSharedPaths(newTree(t, map[string]string{
				"scripts/setup/lib/a":                   "",
				"scripts/setup/remove-sample-api/a":     "",
				"scripts/setup/verify-sample-removal/a": "",
				"scripts/setup/README.md":               "",
			}))

			require.NoError(t, err)
			assert.Equal(t, []string{"scripts/setup/lib"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を読めなければ、消してよいとは扱わない", func(t *testing.T) {
			t.Parallel()

			_, err := unusedSharedPaths(t.TempDir())

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}
