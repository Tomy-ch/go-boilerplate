package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/setup/lib/appmetadata"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/markerbaseline"
	"go-boilerplate/scripts/setup/lib/markers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // テスト内で組み立てたパス
	require.NoError(t, err)

	return string(content)
}

// 印をそのまま書くと、撤去の道具がこのファイルの行を本物として取り除く。
func enclosed(marker, body string) string {
	return "# " + marker + ":begin\n" + body + "# " + marker + ":end\n"
}

// newTree は、初期化が終わり、道具がまだ残っているリポジトリを作る。
func newTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	got, _ := localized()

	write(t, root, "go.mod", got.goMod)
	write(t, root, "LICENSE", got.license)
	write(t, root, ".github/CODEOWNERS", got.codeowners)
	write(t, root, "README.md", got.readme)
	write(t, root, "openapi/openapi.yaml", got.openapi)
	write(t, root, "env/.env", "DB_HOST=db\nAPP_NAME=example-app\n")
	write(t, root, ".github/copilot-instructions.md", "# Example Copilot Instructions\n\n# 次の見出し\n")
	write(t, root, ".makefiles/setup/tools.mk", enclosed(localizationMarker, "A = 1\n")+"B = 2\n")
	write(t, root, workflows[0], "name: Setup\n")
	write(t, root, "scripts/setup/lib/files/files.go", "package files\n")
	write(t, root, "scripts/setup/remove-sample-api/index.ts", "export {};\n")

	for _, tool := range append([]string{selfDir}, localizationTools...) {
		write(t, root, "scripts/setup/"+tool+"/main.go", "package main\n")
	}

	return root
}

func environment(name string) string {
	_, want := localized()

	return map[string]string{
		"MODULE": want.module, "REPOSITORY": want.repository, "COPYRIGHT_HOLDER": want.holder,
		"APP_NAME": want.metadata.AppName, "OPENAPI_TITLE": want.metadata.OpenAPITitle, "COPILOT_TITLE": want.metadata.CopilotTitle,
		"COPYRIGHT_YEAR": want.year, "CODE_OWNERS": want.owners,
	}[name]
}

func repository(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)

	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

func Test_newTool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数の値で確かめ、道具を消して結果を出す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			var stdout bytes.Buffer

			require.NoError(t, newTool(environment)(root, nil, &stdout, io.Discard))
			assert.Contains(t, stdout.String(), "初期化ツールも撤去しました")
			assert.NoDirExists(t, filepath.Join(root, "scripts/setup/verify-setup"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数が足りなければ、何も消さずに拒む", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			err := newTool(func(string) string { return "" })(root, nil, io.Discard, io.Discard)
			require.ErrorIs(t, err, errNoEnv)
			assert.DirExists(t, filepath.Join(root, "scripts/setup/verify-setup"))
		})

		t.Run("引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, newTool(environment)(newTree(t), []string{"extra"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("初期化が終わっていなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "LICENSE", "MIT License\n")

			require.ErrorIs(t, newTool(environment)(root, nil, io.Discard, io.Discard), errIncomplete)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, newTool(environment)(newTree(t), []string{"--dry-run"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_expectedIdentity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数から、あるべき値を作る", func(t *testing.T) {
			t.Parallel()

			_, want := localized()

			got, err := expectedIdentity(environment)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つでも空なら、足りない変数だけを挙げて拒む", func(t *testing.T) {
			t.Parallel()

			for _, missing := range []string{
				"MODULE", "REPOSITORY", "APP_NAME", "OPENAPI_TITLE", "COPILOT_TITLE", "COPYRIGHT_HOLDER", "COPYRIGHT_YEAR", "CODE_OWNERS",
			} {
				_, err := expectedIdentity(func(name string) string {
					if name == missing {
						return ""
					}

					return environment(name)
				})
				require.ErrorIs(t, err, errNoEnv, missing)
				assert.True(t, strings.HasPrefix(err.Error(), missing+": "), err.Error())
			}
		})
	})
}

func Test_verify(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dry-run では、確かめるだけで消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			_, want := localized()

			report, err := verify(root, want, true)
			require.NoError(t, err)
			assert.Contains(t, report, "dry-run")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-module"))
			assert.Contains(t, read(t, root, ".makefiles/setup/tools.mk"), "A = 1")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残りがあれば、場所を挙げて、何も消さない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "internal/a.go", "import \""+upstreamModule+"/pkg\"\n")

			_, want := localized()

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, errIncomplete)
			require.ErrorContains(t, err, "internal/a.go")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-module"))
		})

		t.Run("アプリ名かタイトルのどれか 1 つでも違えば、その場所を挙げて、道具と宣言を残す", func(t *testing.T) {
			t.Parallel()

			for rel, content := range map[string]string{
				"env/.env":                        "APP_NAME=Example API\n",
				"env/.env.ci":                     "DB_HOST=db\n",
				"openapi/openapi.yaml":            "info:\n  title: example-app\n  title: Example API\n# example-org/example-api\n",
				".github/copilot-instructions.md": "# Example API\n\n# Example Copilot Instructions\n",
			} {
				root := newTree(t)
				write(t, root, rel, content)

				_, want := localized()

				_, err := verify(root, want, false)
				require.ErrorIs(t, err, errIncomplete, rel)
				assert.Equal(t, 1, strings.Count(err.Error(), "\n  - "), err.Error())
				assert.Contains(t, err.Error(), "\n  - "+rel+" ")
				assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-app-metadata"))
				assert.Contains(t, read(t, root, ".makefiles/setup/tools.mk"), "A = 1")
			}
		})

		t.Run("OpenAPI のタイトルの行が無ければ、その欄を挙げて、道具を残す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "openapi/openapi.yaml", "# example-org/example-api\n")

			_, want := localized()

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, errIncomplete)
			require.ErrorContains(t, err, "\n  - openapi/openapi.yaml に ")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-app-metadata"))
		})

		t.Run("Copilot の指示書の見出しが無ければ、その欄を挙げて、道具を残す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ".github/copilot-instructions.md", "本文\n")

			_, want := localized()

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, errIncomplete)
			require.ErrorContains(t, err, "\n  - .github/copilot-instructions.md に ")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-app-metadata"))
		})

		t.Run("2 つのタイトルが入れ替わっていれば、両方の欄を挙げて、道具を残す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			_, want := localized()
			want.metadata.OpenAPITitle, want.metadata.CopilotTitle = want.metadata.CopilotTitle, want.metadata.OpenAPITitle

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, errIncomplete)
			require.ErrorContains(t, err, "openapi/openapi.yaml の info.title が違います")
			require.ErrorContains(t, err, ".github/copilot-instructions.md の 先頭の見出し が違います")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-app-metadata"))
		})

		t.Run("アプリ名を書くファイルが 1 つも無ければ、道具を残す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "env/.env")))

			_, want := localized()

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, errIncomplete)
			require.ErrorContains(t, err, "APP_NAME を書くファイルが 1 つもありません")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-app-metadata"))
		})

		t.Run("アプリ名を書くファイルを列挙できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, "env")))

			_, want := localized()

			_, err := verify(root, want, false)
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-module"))
		})
	})
}

func Test_readTree(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文と、上流の名前が残るファイルを読む", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, "scripts/setup/lib/a.go", upstreamModule)
			write(t, root, "docs/a.md", upstreamModule)

			want, _ := localized()
			want.leftovers = []string{"scripts/setup/lib/a.go"}
			want.metadata = nil

			got, err := readTree(root)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})

		t.Run("無いファイルは、空の本文として扱う", func(t *testing.T) {
			t.Parallel()

			got, err := readTree(t.TempDir())
			require.NoError(t, err)
			assert.Equal(t, tree{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "LICENSE"), 0o750))

			_, err := readTree(root)
			require.ErrorContains(t, err, "LICENSE")
		})

		t.Run("走査で見つけたファイルを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := newTree(t)
			write(t, root, "internal/a.go", "package a\n")
			require.NoError(t, os.Chmod(filepath.Join(root, "internal/a.go"), 0))

			_, err := readTree(root)
			require.ErrorIs(t, err, fs.ErrPermission)
			require.ErrorContains(t, err, "internal/a.go")
		})
	})
}

func Test_readMetadata(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欄ごとに、最初に当たる行を読む", func(t *testing.T) {
			t.Parallel()

			got, want := localized()

			lines, err := readMetadata(newTree(t), want.metadata)
			require.NoError(t, err)
			assert.Equal(t, got.metadata, lines)
		})

		t.Run("ファイルか行が無ければ、見つからなかったとする", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "env/.env", "")

			lines, err := readMetadata(root, appmetadata.Values{})
			require.NoError(t, err)
			require.Len(t, lines, 3)

			for _, line := range lines {
				assert.False(t, line.found, line.field.File)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めないファイルがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "openapi/openapi.yaml")))
			require.NoError(t, os.Mkdir(filepath.Join(root, "openapi/openapi.yaml"), 0o750))

			_, err := readMetadata(root, appmetadata.Values{})
			require.ErrorContains(t, err, "openapi/openapi.yaml"+unreadable)
		})
	})
}

func Test_retire(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言、道具、CI を消し、ほかの道具が使う共有の部品を残す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ".gitignore", "/bin\n"+enclosed(localizationMarker, "/replace-module\n")+enclosed("other", "/kept\n"))

			report, err := retire(root)
			require.NoError(t, err)
			assert.Equal(t, "/bin\n"+enclosed("other", "/kept\n"), read(t, root, ".gitignore"))
			assert.Contains(t, report, "  .makefiles/setup/tools.mk (3 行)\n")
			assert.Equal(t, "B = 2\n", read(t, root, ".makefiles/setup/tools.mk"))
			assert.NoFileExists(t, filepath.Join(root, workflows[0]))
			assert.DirExists(t, filepath.Join(root, "scripts/setup/lib"))
			assert.DirExists(t, filepath.Join(root, "scripts/setup/remove-sample-api"))

			for _, tool := range append([]string{selfDir}, localizationTools...) {
				assert.NoDirExists(t, filepath.Join(root, "scripts/setup", tool))
			}
		})

		t.Run("消した CI の宣言も落とす", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ".github/egress.toml",
				"[job.\"setup-scripts-check.yaml:a\"]\nclasses = []\n\n[job.\"other.yaml:a\"]\nclasses = []\n")

			report, err := retire(root)
			require.NoError(t, err)
			assert.Contains(t, report, ".github/egress.toml（消した workflow の宣言）")
			assert.NotContains(t, read(t, root, ".github/egress.toml"), "setup-scripts-check")
			assert.Contains(t, read(t, root, ".github/egress.toml"), "other.yaml")
		})

		t.Run("基準値があれば、残った印の行数で書き直す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, markerbaseline.File, `{"gone.md": 2}`)
			write(t, root, "a.md", enclosed("sample-api", "本文\n"))
			write(t, root, "scripts/setup/replace-module/main.go", enclosed("sample-api", ""))
			write(t, root, ".makefiles/setup/tools.mk", enclosed(localizationMarker, enclosed("sample-api", "")))

			_, err := retire(root)
			require.NoError(t, err)
			assert.JSONEq(t, `{"a.md": 2}`, read(t, root, markerbaseline.File))
		})

		t.Run("基準値が無ければ、作らない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			_, err := retire(root)
			require.NoError(t, err)
			assert.NoFileExists(t, filepath.Join(root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値が壊れていれば、何も消す前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, markerbaseline.File, "[]")

			_, err := retire(root)
			require.ErrorIs(t, err, markerbaseline.ErrShape)
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-module"))
			assert.Contains(t, read(t, root, ".makefiles/setup/tools.mk"), "A = 1")
		})

		t.Run("検査の正本が壊れていれば、何も書く前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ".github/settings/checks.json", "{")

			_, err := retire(root)
			require.ErrorContains(t, err, "checks.json")
			assert.DirExists(t, filepath.Join(root, "scripts/setup/verify-setup"))
			assert.FileExists(t, filepath.Join(root, workflows[0]))
			assert.Contains(t, read(t, root, ".makefiles/setup/tools.mk"), "A = 1")
		})

		t.Run("印の対応が崩れていれば、道具を消す前に失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, ".makefiles/setup/tools.mk", "# "+localizationMarker+":begin\nA = 1\n")

			_, err := retire(root)
			require.ErrorIs(t, err, markers.ErrBlockNotEnded)
			assert.DirExists(t, filepath.Join(root, "scripts/setup/replace-module"))
		})
	})
}

func Test_checkRetirable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値が在るかを返し、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)

			got, err := checkRetirable(root)
			require.NoError(t, err)
			assert.False(t, got)

			write(t, root, markerbaseline.File, `{"a.md": 1}`)

			got, err = checkRetirable(root)
			require.NoError(t, err)
			assert.True(t, got)
			assert.Contains(t, read(t, root, ".makefiles/setup/tools.mk"), "A = 1")
			assert.JSONEq(t, `{"a.md": 1}`, read(t, root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値の形が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			write(t, root, markerbaseline.File, "[]")

			_, err := checkRetirable(root)
			require.ErrorIs(t, err, markerbaseline.ErrShape)
		})

		t.Run("基準値へ書き込めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			if os.Geteuid() == 0 {
				t.Skip("root は権限を無視するため、失敗を作れない")
			}

			root := newTree(t)
			write(t, root, markerbaseline.File, "{}")
			require.NoError(t, os.Chmod(filepath.Join(root, markerbaseline.File), 0o400))

			_, err := checkRetirable(root)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_checkGate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("切り替えの行に印があれば通し、何も書かない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			gate := enclosed(localizationMarker, "READ_RESULTS: \"false\"\n") + "run: gate\n"
			write(t, root, gateFile, gate)

			require.NoError(t, checkGate(root))
			assert.Equal(t, gate, read(t, root, gateFile))
		})

		t.Run("このリポジトリの ci-gate を通し、印を外しても検査を待つ step が残る", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			require.NoError(t, checkGate(root))

			gate, err := markers.Strip(read(t, root, gateFile), localizationMarker)
			require.NoError(t, err)
			assert.Contains(t, gate.Content, "        run: go run ./scripts/workflow/pr-checks check\n")
			assert.Contains(t, gate.Content, "        run: go run ./scripts/workflow/pr-checks gate\n")
			assert.NotContains(t, gate.Content, "        if:")
		})

		t.Run("ci-gate が無ければ通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkGate(t.TempDir()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印だけが消えて切り替えの行が残っていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, gateFile, "READ_RESULTS: \"false\"\nrun: gate\n")

			require.ErrorIs(t, checkGate(root), errGateSwitch)

			_, err := checkRetirable(root)
			require.ErrorIs(t, err, errGateSwitch)
		})

		t.Run("印の対応が崩れていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, gateFile, "# "+localizationMarker+":begin\nrun: gate\n")

			require.Error(t, checkGate(root))
		})

		t.Run("ファイルとして読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(gateFile)), 0o750))

			require.ErrorContains(t, checkGate(root), gateFile)
		})
	})
}

func Test_stripDeclarations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("挙げたファイルの印だけを落とし、行数を書く", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, ".makefiles/README.md", enclosed(localizationMarker, "説明\n")+"本文\n")
			write(t, root, "other.mk", enclosed(localizationMarker, "A = 1\n"))

			var report strings.Builder

			require.NoError(t, stripDeclarations(root, &report, false))
			assert.Equal(t, "  .makefiles/README.md (3 行)\n", report.String())
			assert.Contains(t, read(t, root, "other.mk"), "A = 1")
		})

		t.Run("挙げたファイルがこのリポジトリに全部あり、印を持つ", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			for _, name := range declarationFiles {
				// サンプルを外すと、サンプルの撤去の CI が無くなる。
				if _, err := os.Stat(filepath.Join(root, name)); name == declarationFiles[0] && err != nil {
					require.ErrorIs(t, err, fs.ErrNotExist)

					continue
				}

				result, err := markers.Strip(read(t, root, name), localizationMarker)
				require.NoError(t, err)
				assert.Positive(t, result.Removed, name)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の対応が崩れていれば失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, ".makefiles/README.md", "# "+localizationMarker+":end\n")

			require.ErrorIs(t, stripDeclarations(root, &strings.Builder{}, false), markers.ErrBlockNotBegun)
		})
	})
}

func Test_retiredPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期化の道具と自分と CI を挙げ、使う道具が残る共有の部品は挙げない", func(t *testing.T) {
			t.Parallel()

			got, err := retiredPaths(newTree(t))
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{
				".github/workflows/setup-scripts-check.yaml",
				"scripts/setup/replace-module",
				"scripts/setup/replace-app-metadata",
				"scripts/setup/replace-license-copyright",
				"scripts/setup/replace-repository-reference",
				"scripts/setup/replace-codeowners",
				"scripts/setup/verify-setup",
			}, got)
		})

		t.Run("途中で失敗しても走らせ直せるように、自分と、自分が import するものを最後に置く", func(t *testing.T) {
			t.Parallel()

			got, err := retiredPaths(newTree(t))
			require.NoError(t, err)
			assert.Equal(t, []string{"scripts/setup/replace-module", "scripts/setup/verify-setup"}, got[len(got)-2:])
		})

		t.Run("使う道具が残らなければ、共有の部品も挙げる", func(t *testing.T) {
			t.Parallel()

			root := newTree(t)
			require.NoError(t, os.RemoveAll(filepath.Join(root, "scripts/setup/remove-sample-api")))
			write(t, root, "scripts/setup/README.md", "# 道具\n")

			got, err := retiredPaths(root)
			require.NoError(t, err)
			assert.Contains(t, got, "scripts/setup/lib")
		})

		t.Run("挙げた道具がこのリポジトリに全部あり、残っている CI は自分を走らせている", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			got, err := retiredPaths(root)
			require.NoError(t, err)

			for _, rel := range got {
				if slices.Contains(workflows, rel) {
					continue
				}

				_, err := os.Stat(filepath.Join(root, rel))
				require.NoError(t, err)
			}

			for _, workflow := range workflows {
				// remove-boilerplate-identity が先に走ると、CI は宣言と一緒に無くなっている。
				if _, err := os.Stat(filepath.Join(root, workflow)); err != nil {
					require.ErrorIs(t, err, fs.ErrNotExist)
					assert.NotContains(t, read(t, root, ".github/egress.toml"), `[job."`+filepath.Base(workflow)+":")

					continue
				}

				assert.Contains(t, read(t, root, workflow), "make setup-verify")
				assert.Contains(t, read(t, root, ".github/egress.toml"), `[job."`+filepath.Base(workflow)+":")
				assert.Contains(t, read(t, root, ".github/settings/checks.json"), `"workflow": "`+filepath.Base(workflow)+`"`)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具のディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := retiredPaths(t.TempDir())
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_rewriteBaseline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消すものを除いた、いまの印の行数を書く", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.md", enclosed("sample-api", ""))

			write(t, root, "gone/a.md", enclosed("sample-api", ""))
			write(t, root, "gone.md", enclosed("sample-api", ""))
			write(t, root, markerbaseline.File, "{}")

			require.NoError(t, rewriteBaseline(root, []string{"gone"}))
			assert.JSONEq(t, `{"a.md": 2, "gone.md": 2}`, read(t, root, markerbaseline.File))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, rewriteBaseline(filepath.Join(t.TempDir(), "absent"), nil), fs.ErrNotExist)
		})
	})
}
