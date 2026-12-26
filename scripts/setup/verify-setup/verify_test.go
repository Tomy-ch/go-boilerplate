package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func localized() (tree, identity) {
	return tree{
		goMod:      "module example-api\n\ngo 1.26.5\n",
		license:    "MIT License\n\nCopyright (c) 2026 Example Org\n",
		codeowners: "# 例: * @example-org/old\n* @example-org/tech-leads\n",
		readme:     "# example-api\n\nhttps://github.com/example-org/example-api\n",
		openapi:    "  termsOfService: https://github.com/example-org/example-api\n",
	}, identity{
		module:     "example-api",
		repository: "example-org/example-api",
		holder:     "Example Org",
		year:       "2026",
		owners:     "@example-org/tech-leads",
	}
}

func Test_findFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期化が終わっていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			got, want := localized()
			assert.Empty(t, findFailures(got, want))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("5 種類の残りを全部まとめて返す", func(t *testing.T) {
			t.Parallel()

			_, want := localized()

			failures := findFailures(tree{leftovers: []string{"a.go"}}, want)
			require.Len(t, failures, 6)

			for i, part := range []string{"go.mod", "a.go", "LICENSE", "CODEOWNERS", "README", "openapi.yaml"} {
				assert.Contains(t, failures[i], part)
			}
		})
	})
}

func Test_moduleFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("module の行が同じなら、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, moduleFailures("module example-api\r\n", "example-api"))
		})

		t.Run("上流の名前のままにすると決めたときは、残りとみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, moduleFailures("module "+upstreamModule+"\n", upstreamModule))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き換わっていなければ、行の違いと残りの両方を返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, moduleFailures("module "+upstreamModule+"\n", "example-api"), 2)
		})

		t.Run("module の行のほかに残っていれば返す", func(t *testing.T) {
			t.Parallel()

			failures := moduleFailures("module example-api\n\n// "+upstreamModule+"\n", "example-api")
			assert.Equal(t, []string{"go.mod に " + upstreamModule + " が残っています"}, failures)
		})

		t.Run("前半だけの一致と、記号を任意の文字とみなした一致を認めない", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, moduleFailures("module example-api-v2\n", "example-api"), 1)
			assert.Len(t, moduleFailures("module axb\n", "a.b"), 1)
		})
	})
}

func Test_leftoverFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残りが無ければ、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, leftoverFailures(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残った場所を並べて返す", func(t *testing.T) {
			t.Parallel()

			failures := leftoverFailures([]string{"internal/a.go", "cmd/b.go"})
			assert.Equal(t, []string{upstreamModule + " を参照している箇所が残っています: internal/a.go, cmd/b.go"}, failures)
		})
	})
}

func Test_licenseFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権利者と年が同じなら、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, licenseFailures("Copyright (c) 2026 Example Org\n", identity{holder: "Example Org", year: "2026"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権利者か年が違うか、表示が無ければ返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, licenseFailures("Copyright (c) 2026 Someone\n", identity{holder: "Example Org", year: "2026"}), 1)
			assert.Len(t, licenseFailures("Copyright (c) 2025 Example Org\n", identity{holder: "Example Org", year: "2026"}), 1)
			assert.Len(t, licenseFailures("Copyright (c) 2026 Example Org Ltd\n", identity{holder: "Example Org", year: "2026"}), 1)
			assert.Len(t, licenseFailures("MIT License\n", identity{holder: "Example Org", year: "2026"}), 1)
		})
	})
}

func Test_codeownersFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントを除く全部のルールが指定の所有者なら、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, codeownersFailures("# * @org/example\n\n* @org/team\n/docs @org/team\n", "@org/team"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う所有者のルールを挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"CODEOWNERS に所有者が @org/team でないルールがあります: /docs @org/old"},
				codeownersFailures("* @org/team\n/docs @org/old\n", "@org/team"))
		})

		t.Run("ルールが 1 つも無ければ返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"CODEOWNERS にルールが 1 件もありません（検査が的を外しています）"},
				codeownersFailures("# コメントだけ\n\n", "@org/team"))
		})
	})
}

func Test_endsEscaping(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾のバックスラッシュが奇数個なら真になる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, endsEscaping(`foo\`))
			assert.True(t, endsEscaping(`foo\\\`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いか偶数個なら偽になる", func(t *testing.T) {
			t.Parallel()

			assert.False(t, endsEscaping("foo"))
			assert.False(t, endsEscaping(`foo\\`))
		})
	})
}

func Test_isOwnedBy(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の後ろのコメントと、空白をエスケープしたパターンを所有者と読まない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isOwnedBy("* @org/a @org/b # @org/old", []string{"@org/a", "@org/b"}))
			assert.True(t, isOwnedBy(`foo\ bar @org/a`, []string{"@org/a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の一部だけが同じ所有者を拒む", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isOwnedBy("* @org/team-old", []string{"@org/team"}))
		})

		t.Run("コメントの中にだけ在る所有者を拒む", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isOwnedBy("* @org/old # @org/team", []string{"@org/team"}))
		})

		t.Run("余分な所有者を拒む", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isOwnedBy("* @org/old @org/team", []string{"@org/team"}))
			assert.False(t, isOwnedBy("* former@example.org @org/team", []string{"@org/team"}))
			assert.False(t, isOwnedBy(`foo\\ @org/old @org/team`, []string{"@org/team"}))
		})

		t.Run("所有者の無い行を拒む", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isOwnedBy("*", []string{"@org/team"}))
		})
	})
}

func Test_repositoryFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("README と OpenAPI の両方が指していれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, repositoryFailures(tree{readme: "org/repo", openapi: "org/repo"}, "org/repo"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指していないほうを挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"README に org/repo への参照がありません"},
				repositoryFailures(tree{openapi: "org/repo"}, "org/repo"))
			assert.Equal(t, []string{"openapi.yaml に org/repo への参照がありません"},
				repositoryFailures(tree{readme: "org/repo"}, "org/repo"))
		})
	})
}

func Test_refersTo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URL の終わりと、clone の URL を参照とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, refersTo("https://github.com/org/api", "org/api"))
			assert.True(t, refersTo("(https://github.com/org/api)\n", "org/api"))
			assert.True(t, refersTo("https://github.com/org/api.git\n", "org/api"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の一部だけが同じ、別のリポジトリを拒む", func(t *testing.T) {
			t.Parallel()

			assert.False(t, refersTo("https://github.com/org/api-old.git\n", "org/api"))
			assert.False(t, refersTo("https://github.com/org/api.old\n", "org/api"))
			assert.False(t, refersTo("https://github.com/org/api.git-old\n", "org/api"))
			assert.False(t, refersTo("https://github.com/other-org/api\n", "org/api"))
		})
	})
}
