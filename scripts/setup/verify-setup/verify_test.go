package main

import (
	"strings"
	"testing"

	"go-boilerplate/scripts/setup/lib/appmetadata"
	"go-boilerplate/scripts/setup/lib/textline"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func written(file, name, line string) metadataLine {
	prefix := line[:strings.IndexAny(line, "=:#")+1]
	if name != appmetadata.AppName {
		prefix += " "
	}

	return metadataLine{
		field: appmetadata.Field{File: file, Name: name, Line: textline.Line{Prefix: prefix, Text: line}}, got: line, found: true,
	}
}

func localized() (tree, identity) {
	return tree{
		goMod:      "module example-api\n\ngo 1.26.5\n",
		license:    "MIT License\n\nCopyright (c) 2026 Example Org\n",
		codeowners: "# 例: * @example-org/old\n* @example-org/tech-leads\n",
		readme:     "# example-api\n\nhttps://github.com/example-org/example-api\n",
		openapi:    "info:\n  title: Example API\n  termsOfService: https://github.com/example-org/example-api\n",
		metadata: []metadataLine{
			written("env/.env", appmetadata.AppName, "APP_NAME=example-app"),
			written("openapi/openapi.yaml", "info.title", "  title: Example API"),
			written(".github/copilot-instructions.md", "先頭の見出し", "# Example Copilot Instructions"),
		},
	}, identity{
		module:     "example-api",
		repository: "example-org/example-api",
		metadata: appmetadata.Values{
			AppName: "example-app", OpenAPITitle: "Example API", CopilotTitle: "Example Copilot Instructions",
		},
		holder: "Example Org",
		year:   "2026",
		owners: "@example-org/tech-leads",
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

		t.Run("6 種類の残りを全部まとめて返す", func(t *testing.T) {
			t.Parallel()

			_, want := localized()

			failures := findFailures(tree{leftovers: []string{"a.go"}}, want)
			require.Len(t, failures, 7)

			for i, part := range []string{"go.mod", "a.go", "LICENSE", "CODEOWNERS", "README", "openapi.yaml", "APP_NAME"} {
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

		t.Run("所有者の無い行と、行末のコメントと、CRLF を許す", func(t *testing.T) {
			t.Parallel()

			content := "* @org/team # @org/old\r\n/docs # コメント\r\n/my\\ docs\r\n/my\\ web @org/team\r\n"
			assert.Empty(t, codeownersFailures(content, " @org/team "))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う所有者のルールを挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"CODEOWNERS に所有者が @org/team でないルールがあります: /docs @org/old"},
				codeownersFailures("* @org/team\n/docs @org/old\n", "@org/team"))
		})

		t.Run("名前の一部だけが同じ所有者、コメントの中にだけ在る所有者、余分な所有者を拒む", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				"* @org/team-old", "* @org/team#old", "* @org/old # @org/team",
				"* @org/old @org/team", "* former@example.org @org/team",
			} {
				assert.Equal(t, []string{"CODEOWNERS に所有者が @org/team でないルールがあります: " + line}, codeownersFailures(line+"\n", "@org/team"))
			}
		})

		t.Run("所有者を読み取れない行を、違う所有者と分けて挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"CODEOWNERS に所有者が @org/team でないルールがあります: /docs @org/old",
				"CODEOWNERS に所有者を読み取れない行があります: /web team / [My Team]",
			}, codeownersFailures("* @org/team\n/docs @org/old\n/web team\n[My Team]\n", "@org/team"))
		})

		t.Run("所有者を持つルールが 1 つも無ければ返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"CODEOWNERS に所有者を持つルールが 1 件もありません（検査が的を外しています）"},
				codeownersFailures("# コメントだけ\n\n/docs\n/web # @org/team\n", "@org/team"))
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

func Test_metadataFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部の行が期待と同じなら、何も返さない", func(t *testing.T) {
			t.Parallel()

			got, _ := localized()
			assert.Empty(t, metadataFailures(got.metadata))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違う行と無い行を、ファイルと欄と期待する行で示す", func(t *testing.T) {
			t.Parallel()

			got, _ := localized()
			got.metadata[0].found = false
			got.metadata[1].got = "  title: Old API"

			assert.Equal(t, []string{
				`env/.env に APP_NAME の行がありません（期待する行: "APP_NAME=example-app"）`,
				`openapi/openapi.yaml の info.title が違います（期待する行: "  title: Example API"）`,
			}, metadataFailures(got.metadata))
		})

		t.Run("アプリ名を書くファイルが 1 つも無ければ返す", func(t *testing.T) {
			t.Parallel()

			got, _ := localized()

			assert.Equal(t, []string{"APP_NAME を書くファイルが 1 つもありません（検査が的を外しています）"}, metadataFailures(got.metadata[1:]))
		})
	})
}
