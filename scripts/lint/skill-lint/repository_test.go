package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type brokenFS struct {
	fstest.MapFS

	broken string
}

type deniedFS struct {
	fstest.MapFS

	denied string
}

func (b brokenFS) ReadFile(name string) ([]byte, error) {
	if name == b.broken {
		return nil, fs.ErrPermission
	}

	return b.MapFS.ReadFile(name)
}

func (b brokenFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == b.broken {
		return nil, fs.ErrPermission
	}

	return b.MapFS.ReadDir(name)
}

func (d deniedFS) Stat(name string) (fs.FileInfo, error) {
	if name == d.denied {
		return nil, fs.ErrPermission
	}

	return d.MapFS.Stat(name)
}

func deniedRepository(t *testing.T, denied string) *repository {
	t.Helper()

	return openFiles(t, deniedFS{MapFS: soundFiles(), denied: denied})
}

func skillEntry(name string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: d\n---\n# 題\n")}
}

func soundFiles() fstest.MapFS {
	files := fstest.MapFS{
		"makefile":                              {Data: []byte("lint:\n")},
		".makefiles/go/test.mk":                 {Data: []byte(".PHONY: go-test\n")},
		".makefiles/README.md":                  {Data: []byte("ghost:\n")},
		"docs/rules.md":                         {},
		"internal/domain/user/user.go":          {},
		"vendor/a/b.go":                         {},
		"mise.toml":                             {},
		".claude/skills/demo/SKILL.md":          skillEntry("demo"),
		".claude/skills/graphify/SKILL.md":      {Data: []byte("`make ghost`")},
		".claude/agents/reviewer.md":            skillEntry("reviewer"),
		".codex/skills/demo/SKILL.md":           skillEntry("demo"),
		".codex/skills/demo/agents/openai.yaml": {},
		".codex/agents/reviewer.toml":           {},
	}

	for _, skill := range platformOnlySkills {
		files[".claude/skills/"+skill.name+"/SKILL.md"] = skillEntry(skill.name)
	}

	addOneSidedDenies(files)
	addLanguagePair(files) // doc-pair:line

	return files
}

func addOneSidedDenies(files fstest.MapFS) {
	var claude, codex []string

	targets := make([]string, 0, len(oneSidedDenies))

	for _, deny := range oneSidedDenies {
		targets = append(targets, deny.target)

		for _, form := range []string{deny.target, quietPrefix + deny.target} {
			if deny.deniedBy == claudeSide {
				claude = append(claude, `"Bash(make `+strings.ReplaceAll(form, "%", "*")+`)"`)
			} else {
				codex = append(codex, `"`+form+`"`)
			}
		}
	}

	files[".makefiles/declared.mk"] = &fstest.MapFile{Data: []byte(".PHONY: " + strings.Join(targets, " ") + "\n")}
	files[claudeSettings] = &fstest.MapFile{Data: []byte(`{"permissions":{"deny":[` + strings.Join(claude, ",") + `]}}`)}
	files[codexMakeRules] = &fstest.MapFile{
		Data: []byte(`prefix_rule(pattern = ["make", [` + strings.Join(codex, ", ") + `]], decision = "forbidden")`),
	}
}

func openFiles(t *testing.T, files fs.FS) *repository {
	t.Helper()

	repo, err := openRepository(files)
	require.NoError(t, err)

	return repo
}

func soundRepository(t *testing.T) *repository {
	t.Helper()

	return openFiles(t, soundFiles())
}

func brokenRepository(t *testing.T, broken string) *repository {
	t.Helper()

	repo := soundRepository(t)
	repo.files = brokenFS{MapFS: soundFiles(), broken: broken}

	return repo
}

func Test_openRepository(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引と make のターゲットをそろえる", func(t *testing.T) {
			t.Parallel()

			repo, err := openRepository(soundFiles())
			require.NoError(t, err)
			assert.True(t, repo.rootEntries["docs"])
			assert.True(t, repo.makeTargets.exact["lint"])
			assert.True(t, repo.makeTargets.exact["go-test"])
			assert.False(t, repo.makeTargets.exact["ghost"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := openRepository(brokenFS{MapFS: soundFiles(), broken: "."})
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("makefile を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := openRepository(brokenFS{MapFS: soundFiles(), broken: "makefile"})
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_indexEntries(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得物の置き場は、名前だけを索引に入れる", func(t *testing.T) {
			t.Parallel()

			repo := &repository{files: fstest.MapFS{"vendor/a/b.go": {}, "a/c.md": {}}, baseNames: map[string]bool{}, rootEntries: map[string]bool{}}
			require.NoError(t, repo.indexEntries())
			assert.Equal(t, []string{"a", "a/c.md", "vendor"}, repo.entries)
			assert.Equal(t, map[string]bool{"a": true, "c.md": true, "vendor": true}, repo.baseNames)
			assert.Equal(t, map[string]bool{"a": true, "vendor": true}, repo.rootEntries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行中に作られる置き場を、参照の起点にしない", func(t *testing.T) {
			t.Parallel()

			repo := &repository{files: fstest.MapFS{"tmp/a": {}, ".git/a": {}}, baseNames: map[string]bool{}, rootEntries: map[string]bool{}}
			require.NoError(t, repo.indexEntries())
			assert.Empty(t, repo.rootEntries)
		})

		t.Run("除く置き場の中の名前を、索引に入れない", func(t *testing.T) {
			t.Parallel()

			files := fstest.MapFS{"node_modules/a.json": {}, "tmp/b.toml": {}, ".git/c.yaml": {}, "vendor/d.yml": {}}
			repo := &repository{files: files, baseNames: map[string]bool{}, rootEntries: map[string]bool{}}
			require.NoError(t, repo.indexEntries())
			assert.Equal(t, map[string]bool{"node_modules": true, "tmp": true, ".git": true, "vendor": true}, repo.baseNames)
		})

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			repo := &repository{files: brokenFS{broken: "."}, baseNames: map[string]bool{}, rootEntries: map[string]bool{}}
			require.ErrorIs(t, repo.indexEntries(), fs.ErrPermission)
		})
	})
}

func Test_repository_makefileSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートの makefile と、置き場の下の断片だけを読む", func(t *testing.T) {
			t.Parallel()

			sources, err := openFiles(t, fstest.MapFS{
				"makefile":              {Data: []byte("lint:\n")},
				".makefiles/go/test.mk": {Data: []byte(".PHONY: go-test\n")},
				".makefiles/README.md":  {Data: []byte("ghost:\n")},
			}).makefileSources()
			require.NoError(t, err)
			assert.Equal(t, []string{".PHONY: go-test\n", "lint:\n"}, sources)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の外の断片を読まない", func(t *testing.T) {
			t.Parallel()

			sources, err := openFiles(t, fstest.MapFS{"x/a.mk": {Data: []byte("a:\n")}}).makefileSources()
			require.NoError(t, err)
			assert.Empty(t, sources)
		})

		t.Run("取得物と同じ名前の置き場も読み、名前だけが断片のディレクトリを読まない", func(t *testing.T) {
			t.Parallel()

			files := fstest.MapFS{".makefiles/tmp/a.mk": {Data: []byte("a:\n")}, ".makefiles/b.mk/c.mk": {Data: []byte("c:\n")}}
			sources, err := openFiles(t, files).makefileSources()
			require.NoError(t, err)
			assert.Equal(t, []string{"c:\n", "a:\n"}, sources)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := brokenRepository(t, ".makefiles/go/test.mk").makefileSources()
			require.ErrorIs(t, err, fs.ErrPermission)
			_, err = brokenRepository(t, ".makefiles").makefileSources()
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_isRootMakefile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("処理系ごとの綴りを受け取る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isRootMakefile("makefile"))
			assert.True(t, isRootMakefile("Makefile"))
			assert.True(t, isRootMakefile("GNUmakefile"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("似た名前と、ルートにないものを受け取らない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isRootMakefile("makefile.bak"))
			assert.False(t, isRootMakefile("MAKEFILE"))
			assert.False(t, isRootMakefile("a/makefile"))
		})
	})
}

func Test_repository_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を返す", func(t *testing.T) {
			t.Parallel()

			content, err := soundRepository(t).read("makefile")
			require.NoError(t, err)
			assert.Equal(t, "lint:\n", content)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := soundRepository(t).read("none")
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_repository_readIfPresent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("中身を返す", func(t *testing.T) {
			t.Parallel()

			content, err := soundRepository(t).readIfPresent("makefile")
			require.NoError(t, err)
			require.NotNil(t, content)
			assert.Equal(t, "lint:\n", *content)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有るかを確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := deniedRepository(t, "docs").readIfPresent("docs")
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("無ければ、失敗とせずに nil を返す", func(t *testing.T) {
			t.Parallel()

			content, err := soundRepository(t).readIfPresent("none")
			require.NoError(t, err)
			assert.Nil(t, content)
		})

		t.Run("あるのに読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := brokenRepository(t, "makefile").readIfPresent("makefile")
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_stat(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有るものの種別を返す", func(t *testing.T) {
			t.Parallel()

			info, present, err := soundRepository(t).stat("docs")
			require.NoError(t, err)
			require.True(t, present)
			assert.True(t, info.IsDir())
		})

		t.Run("無いもの、ファイルの下、循環するリンクを、失敗とせずに無いと答える", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "file"), nil, 0o600))
			require.NoError(t, os.Symlink("loop", filepath.Join(root, "loop")))
			repo := openFiles(t, os.DirFS(root))

			_, present, err := repo.stat("none")
			require.NoError(t, err)
			assert.False(t, present)

			_, present, err = repo.stat("file/below")
			require.NoError(t, err)
			assert.False(t, present)

			_, present, err = repo.stat("loop")
			require.NoError(t, err)
			assert.False(t, present)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権限が無くて確かめられなければ、無いとせずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := deniedRepository(t, ".codex").stat(".codex")
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_exists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルとディレクトリの実在を答える", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.True(t, repo.exists("docs/rules.md"))
			assert.True(t, repo.exists("docs/"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無いものと、リポジトリの外を、無いと答える", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.False(t, repo.exists("docs/none.md"))
			assert.False(t, repo.exists("../docs/rules.md"))
		})

		t.Run("ファイルを、ディレクトリの書き方では無いと答える", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.False(t, repo.exists("docs/rules.md/"))
			assert.False(t, repo.existsFromEither("docs/rules.md/", "."))
			assert.False(t, repo.existsFromEither("rules.md/", "docs"))
		})
	})
}

func Test_repository_isFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルと、ファイルを指すリンクを、ファイルと答える", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files["docs/link.md"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("rules.md")}
			repo := openFiles(t, files)

			present, err := repo.isFile("docs/rules.md")
			require.NoError(t, err)
			assert.True(t, present)

			present, err = repo.isFile("docs/link.md")
			require.NoError(t, err)
			assert.True(t, present)
		})

		t.Run("ディレクトリ、先の無いリンク、無いものを、ファイルではないと答える", func(t *testing.T) {
			t.Parallel()

			files := soundFiles()
			files["docs/broken.md"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("none.md")}
			repo := openFiles(t, files)

			present, err := repo.isFile("docs")
			require.NoError(t, err)
			assert.False(t, present)

			present, err = repo.isFile("docs/broken.md")
			require.NoError(t, err)
			assert.False(t, present)

			present, err = repo.isFile("docs/none.md")
			require.NoError(t, err)
			assert.False(t, present)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := deniedRepository(t, "docs/rules.md").isFile("docs/rules.md")
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_list(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("選んだ名前だけを返す", func(t *testing.T) {
			t.Parallel()

			names, err := soundRepository(t).list(".codex/skills", fs.DirEntry.IsDir)
			require.NoError(t, err)
			assert.Equal(t, []string{"demo"}, names)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有るかを確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := deniedRepository(t, "docs").list("docs", fs.DirEntry.IsDir)
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("置き場が無ければ、失敗とせずに何も返さない", func(t *testing.T) {
			t.Parallel()

			names, err := soundRepository(t).list("none", fs.DirEntry.IsDir)
			require.NoError(t, err)
			assert.Empty(t, names)
		})

		t.Run("あるのに読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := brokenRepository(t, "docs").list("docs", fs.DirEntry.IsDir)
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_repository_markdown(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の下の Markdown を返す", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{".claude/a.md": {}, ".claude/b/c.md": {}, ".claude/d.txt": {}, ".claudex/e.md": {}})
			files, err := repo.markdown(claudeDir)
			require.NoError(t, err)
			assert.Equal(t, []string{".claude/a.md", ".claude/b/c.md"}, files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外から持ち込むスキル・取得物・名前だけが Markdown のディレクトリを含めない", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{".claude/skills/graphify/SKILL.md": {}, ".claude/tmp/a.md": {}, ".claude/x.md/y.txt": {}})
			files, err := repo.markdown(claudeDir)
			require.NoError(t, err)
			assert.Empty(t, files)
		})
	})
}

func Test_repository_filesUnder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起点がシンボリックリンクなら先へ進み、途中のリンクはたどらない", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{
				"real/a.md":   {},
				"real/b.txt":  {},
				"other/c.md":  {},
				"link":        {Mode: fs.ModeSymlink, Data: []byte("real")},
				"real/nested": {Mode: fs.ModeSymlink, Data: []byte("../other")},
			})
			files, err := repo.filesUnder("link", ".md", func(string) bool { return false })
			require.NoError(t, err)
			assert.Equal(t, []string{"link/a.md"}, files)
		})

		t.Run("選んだディレクトリの中へ進まない", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{"a/b/c.md": {}, "a/d/e.md": {}})
			files, err := repo.filesUnder("a", ".md", func(dir string) bool { return dir == "a/b" })
			require.NoError(t, err)
			assert.Equal(t, []string{"a/d/e.md"}, files)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有るかを確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := deniedRepository(t, "docs").filesUnder("docs", ".md", func(string) bool { return false })
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("置き場が無ければ何も返さず、読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			files, err := soundRepository(t).filesUnder("none", ".md", func(string) bool { return false })
			require.NoError(t, err)
			assert.Empty(t, files)
			_, err = brokenRepository(t, "docs").filesUnder("docs", ".md", func(string) bool { return false })
			require.ErrorIs(t, err, fs.ErrPermission)
		})

		t.Run("自分を指すリンクの置き場は、無いものとして扱う", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Symlink("loop", filepath.Join(root, "loop")))
			repo := openFiles(t, os.DirFS(root))
			files, err := repo.filesUnder("loop", ".md", func(string) bool { return false })
			require.NoError(t, err)
			assert.Empty(t, files)
		})

		t.Run("置き場がファイルなら、空とせずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := soundRepository(t).filesUnder("docs/rules.md", ".md", func(string) bool { return false })
			require.ErrorContains(t, err, "failed to read directory")
			require.ErrorContains(t, err, "docs/rules.md")
		})
	})
}

func Test_isExternalSkillPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外から持ち込むスキルの置き場と、その下を見分ける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isExternalSkillPath(".claude/skills/graphify/"))
			assert.True(t, isExternalSkillPath(".codex/skills/graphify/references/a.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("似た名前のスキルを含めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isExternalSkillPath(".claude/skills/graphify-code/SKILL.md"))
		})
	})
}

func Test_repository_makeTargetExists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言したターゲットを実在とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, soundRepository(t).makeTargetExists("go-test"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無いターゲットを実在とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, soundRepository(t).makeTargetExists("ghost"))
		})
	})
}

func Test_repository_configFileExists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どこかにある設定ファイルの名前を実在とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, soundRepository(t).configFileExists("mise.toml"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どこにも無い名前を実在とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, soundRepository(t).configFileExists("none.toml"))
		})
	})
}

func Test_repository_repoPathExists(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("波括弧は、どれか 1 つが実在すればよい", func(t *testing.T) {
			t.Parallel()

			assert.True(t, soundRepository(t).repoPathExists("docs/{none,rules}.md", "."))
		})

		t.Run("印に当たる実体があれば実在とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, soundRepository(t).repoPathExists("internal/domain/<name>/*.go", "."))
		})

		t.Run("当たる実体が無くても、置き場があれば実在とみなす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, soundRepository(t).repoPathExists("internal/domain/<name>/error.go", "."))
		})

		t.Run("外から持ち込むスキルへの参照を、実体が無くても通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, openFiles(t, fstest.MapFS{}).repoPathExists(".claude/skills/graphify/a.md", "."))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実体も置き場も無ければ実在とみなさない", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.False(t, repo.repoPathExists("docs/none.md", "."))
			assert.False(t, repo.repoPathExists("docs/none/<name>.md", "."))
			assert.False(t, repo.repoPathExists("<name>/none.md", "."))
		})
	})
}

func Test_repository_existsFromEither(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートからも、参照を書いた場所からも解く", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.True(t, repo.existsFromEither("docs/rules.md", ".claude"))
			assert.True(t, repo.existsFromEither("domain/user", "internal"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どちらからも無ければ、無いと答える", func(t *testing.T) {
			t.Parallel()

			assert.False(t, soundRepository(t).existsFromEither("domain/user", "docs"))
		})
	})
}

func Test_repository_asRepoPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ルートの下のファイルとディレクトリの参照を返す", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			file, isFile := repo.asRepoPath("./docs/rules.md")
			directory, isDirectory := repo.asRepoPath("internal/domain/")
			assert.True(t, isFile)
			assert.Equal(t, "docs/rules.md", file)
			assert.True(t, isDirectory)
			assert.Equal(t, "internal/domain", directory)
		})

		t.Run("小文字の拡張子を、シンボルとみなさない", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, fstest.MapFS{"docs/x/a.go": {}})
			file, ok := repo.asRepoPath("docs/x.md")
			assert.True(t, ok)
			assert.Equal(t, "docs/x.md", file)
		})

		t.Run("シンボルの形でも、パッケージが無ければパスとして返す", func(t *testing.T) {
			t.Parallel()

			_, ok := soundRepository(t).asRepoPath("docs/none.Copy")
			assert.True(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスに使わない記号を含む語を対象にしない", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			assert.Empty(t, slices.DeleteFunc(strings.Split("$\\#?!\"'()|`:;@", ""), func(symbol string) bool {
				_, ok := repo.asRepoPath("docs/a.md" + symbol + "x.md")

				return !ok
			}))
		})

		t.Run("区切りの無い語と、ルートに無い名前で始まる語を対象にしない", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			_, bare := repo.asRepoPath("SKILL.md")
			_, unknown := repo.asRepoPath("nowhere/x.go")
			assert.False(t, bare)
			assert.False(t, unknown)
		})

		t.Run("拡張子の無い語・省いた書き方・空白や記号を含む語を対象にしない", func(t *testing.T) {
			t.Parallel()

			repo := soundRepository(t)
			_, imported := repo.asRepoPath("internal/domain/user")
			_, elided := repo.asRepoPath("internal/.../README.md")
			_, spaced := repo.asRepoPath("docs/a b.md")
			_, wide := repo.asRepoPath("docs/a　b.md")
			_, shell := repo.asRepoPath("docs/$(name).md")
			assert.False(t, imported)
			assert.False(t, elided)
			assert.False(t, spaced)
			assert.False(t, wide)
			assert.False(t, shell)
		})

		t.Run("パッケージとシンボルの組を対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := soundRepository(t).asRepoPath("internal/domain/user.Copy")
			assert.False(t, ok)
		})
	})
}
