package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	errFakeGit checkError = "fake git failed"

	headSHA  = "1111111111111111111111111111111111111111"
	otherSHA = "2222222222222222222222222222222222222222"
	mainLine = "release/v1.0.0"
	nul      = "\x00"

	goOnly        = `{"name": "Go", "workflow": "go.yaml", "paths": ["**.go"]}`
	goRemovable   = `{"name": "Go", "workflow": "go.yaml", "paths": ["**.go"], "removable": "撤去の対象"}`
	docsOnly      = `{"name": "Docs", "workflow": "docs.yaml", "paths": ["docs/**"]}`
	brokenDeclare = `{"checks": [`
)

var mergeCommit = revisions{base: "HEAD^1", head: "HEAD^2", merged: "HEAD"}

// fakeTree は、merge commit の中身を文字列で表した git の代わりです。空の宣言はファイルが無いことを表します。
type fakeTree struct {
	secondParent string
	files        []string
	base         string
	merged       string
	workflows    []string
	failOn       string
}

func (f fakeTree) run(_ context.Context, args ...string) (string, error) {
	command := strings.Join(args, " ")
	if f.failOn != "" && strings.HasPrefix(command, f.failOn) {
		return "", errFakeGit
	}
	declarations := map[string]string{"HEAD^1": f.base, "HEAD": f.merged}
	switch {
	case args[0] == "rev-parse":
		return f.secondParent + "\n", nil
	case args[0] == "diff":
		var diff strings.Builder
		for _, file := range f.files {
			diff.WriteString("M" + nul + file + nul)
		}
		return diff.String(), nil
	case args[0] == "show":
		rev, _, _ := strings.Cut(args[1], ":")
		return declarations[rev], nil
	case args[len(args)-1] == declarationFile:
		if declarations[args[2]] == "" {
			return "", nil
		}
		return declarationFile + "\n", nil
	default:
		paths := make([]string, 0, len(f.workflows))
		for _, name := range f.workflows {
			paths = append(paths, workflowDir+"/"+name)
		}
		return strings.Join(paths, nul) + nul, nil
	}
}

// mergedRepo は、base と PR の両方が進んだあとの merge commit を実際の git で作り、そのパスと PR の head を返します。
func mergedRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := newTestRepo(t, declare(goOnly, docsOnly), map[string]string{"go.yaml": "", "docs.yaml": ""})
	git := func(args ...string) string {
		out, err := runGit(t.Context(), append([]string{"-C", dir}, args...)...)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}
	commit := func(name string) {
		file := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(name), filePerm))
		git("add", "--all")
		git("commit", "--quiet", "--message", name)
	}
	git("init", "--quiet", "--initial-branch", "main")
	git("config", "user.email", "pr-checks-test@example.com")
	git("config", "user.name", "pr-checks-test")
	git("config", "commit.gpgsign", "false")
	commit("old.txt")
	git("switch", "--quiet", "--create", "feature")
	git("mv", "old.txt", "new.txt")
	commit("空白 を含む.go")
	head := git("rev-parse", "HEAD")
	git("switch", "--quiet", "main")
	commit("docs/base.md")
	git("merge", "--quiet", "--no-ff", "--no-edit", "feature")
	return dir, head
}

func Test_runGit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を返す", func(t *testing.T) {
			t.Parallel()
			out, err := runGit(t.Context(), "--version")
			require.NoError(t, err)
			assert.Contains(t, out, "git version")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したコマンドを名指しする", func(t *testing.T) {
			t.Parallel()
			_, err := runGit(t.Context(), "no-such-command")
			require.ErrorIs(t, err, errGit)
			require.ErrorContains(t, err, "git no-such-command")
		})
	})
}

func Test_selectFrom(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したコミットと木だけを読む", func(t *testing.T) {
			t.Parallel()
			var read []string
			tree := fakeTree{files: []string{"main.go"}, base: declare(goOnly), merged: declare(goOnly), workflows: []string{"go.yaml"}}
			git := func(ctx context.Context, args ...string) (string, error) {
				read = append(read, strings.Join(args, " "))
				renamed := make([]string, 0, len(args))
				for _, arg := range args {
					renamed = append(renamed, strings.NewReplacer("base-rev", "HEAD^1", "merged-rev", "HEAD").Replace(arg))
				}
				return tree.run(ctx, renamed...)
			}
			got, err := selectFrom(
				t.Context(),
				git,
				revisions{base: "base-rev", head: "head-rev", merged: "merged-rev"},
				destination{branch: mainLine},
			)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Contains(t, strings.Join(read, "\n"), "base-rev...head-rev")
			assert.NotContains(t, strings.Join(read, "\n"), "HEAD")
		})
	})
}

func Test_changedFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前を変えたファイルは元と先の両方を返し 1 件に数える", func(t *testing.T) {
			t.Parallel()
			dir, _ := mergedRepo(t)
			git := func(ctx context.Context, args ...string) (string, error) {
				return runGit(ctx, append([]string{"-C", dir}, args...)...)
			}
			paths, changed, err := changedFiles(t.Context(), git, mergeCommit)
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"old.txt", "new.txt", "空白 を含む.go"}, paths)
			assert.Equal(t, 2, changed)
		})

		t.Run("変更が無ければ何も返さない", func(t *testing.T) {
			t.Parallel()
			paths, changed, err := changedFiles(t.Context(), fakeTree{}.run, mergeCommit)
			require.NoError(t, err)
			assert.Empty(t, paths)
			assert.Zero(t, changed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の変更に移動先が無い", func(t *testing.T) {
			t.Parallel()
			git := func(context.Context, ...string) (string, error) { return "R100" + nul + "old.txt" + nul, nil }
			_, _, err := changedFiles(t.Context(), git, mergeCommit)
			require.ErrorIs(t, err, errGit)
		})

		t.Run("差分を取れない", func(t *testing.T) {
			t.Parallel()
			_, _, err := changedFiles(t.Context(), fakeTree{failOn: "diff"}.run, mergeCommit)
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("状態だけでパスが無い", func(t *testing.T) {
			t.Parallel()
			git := func(context.Context, ...string) (string, error) { return "M" + nul, nil }
			_, _, err := changedFiles(t.Context(), git, mergeCommit)
			require.ErrorIs(t, err, errGit)
		})
	})
}

func Test_selectChecks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変更したファイルに当たる検査だけを待つ", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go", "README.md"},
				base: declare(goOnly, docsOnly), merged: declare(goOnly, docsOnly), workflows: []string{"go.yaml", "docs.yaml"},
			}
			got, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.NoError(t, err)
			assert.Equal(t, selection{
				required: []string{"go.yaml"}, changedFiles: 2,
				names: map[string]string{"go.yaml": "Go", "docs.yaml": "Docs"},
			}, got)
		})

		t.Run("実際の merge commit では PR の側の変更だけを数える", func(t *testing.T) {
			t.Parallel()
			dir, head := mergedRepo(t)
			git := func(ctx context.Context, args ...string) (string, error) {
				return runGit(ctx, append([]string{"-C", dir}, args...)...)
			}
			got, err := selectChecks(t.Context(), git, head, destination{branch: mainLine})
			require.NoError(t, err)
			assert.Equal(t, selection{
				required: []string{"go.yaml"}, changedFiles: 2,
				names: map[string]string{"go.yaml": "Go", "docs.yaml": "Docs"},
			}, got)
		})

		t.Run("base に宣言が無ければ PR の側の宣言で決める", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				merged: declare(goOnly), workflows: []string{"go.yaml"},
			}
			got, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
		})

		t.Run("PR が name を変えても、base にある検査は base の name で示す", func(t *testing.T) {
			t.Parallel()
			renamed := strings.Replace(goOnly, `"Go"`, `"Renamed"`, 1)
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: declare(goOnly), merged: declare(renamed, docsOnly), workflows: []string{"go.yaml", "docs.yaml"},
			}
			got, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"go.yaml": "Go", "docs.yaml": "Docs"}, got.names)
		})

		t.Run("PR が宣言を消しても base の宣言で待つ", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: declare(goOnly), workflows: []string{"go.yaml"},
			}
			got, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("第 2 の親が PR の head と違う", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{secondParent: otherSHA, base: declare(goOnly), merged: declare(goOnly)}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errMergeCommit)
		})

		t.Run("どちらの側にも宣言が無い", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{secondParent: headSHA, files: []string{"main.go"}}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errNoDeclaration)
		})

		t.Run("base の宣言が壊れていれば PR の側が正しくても落ちる", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: brokenDeclare, merged: declare(goOnly), workflows: []string{"go.yaml"},
			}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errSyntax)
			require.ErrorContains(t, err, "HEAD^1")
		})

		t.Run("base の宣言が空のファイルなら、無いと扱わずに落ちる", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: "\n", merged: declare(goOnly), workflows: []string{"go.yaml"},
			}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errSyntax)
			require.ErrorContains(t, err, "HEAD^1")
		})

		t.Run("base の宣言の中身を取れなければ、PR の側で決めずに落ちる", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: declare(goOnly), merged: declare(goOnly), workflows: []string{"go.yaml"}, failOn: "show HEAD^1",
			}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("PR の側の宣言が壊れていれば base が正しくても落ちる", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go"},
				base: declare(goOnly), merged: brokenDeclare, workflows: []string{"go.yaml"},
			}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errSyntax)
		})

		t.Run("消せない検査を消した PR でも変更の件数を返す", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, files: []string{"main.go", "README.md"}, base: declare(goOnly), merged: declare(docsOnly),
			}
			got, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errNotRemovable)
			assert.Equal(t, 2, got.changedFiles)
		})

		t.Run("merge commit の親を読めない", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{secondParent: headSHA, base: declare(goOnly), merged: declare(goOnly), failOn: "rev-parse"}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("差分を取れない", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{secondParent: headSHA, base: declare(goOnly), merged: declare(goOnly), failOn: "diff"}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("workflow の一覧を取れない", func(t *testing.T) {
			t.Parallel()
			tree := fakeTree{
				secondParent: headSHA, base: declare(goOnly), merged: declare(goOnly),
				failOn: "ls-tree --name-only -z",
			}
			_, err := selectChecks(t.Context(), tree.run, headSHA, destination{branch: mainLine})
			require.ErrorIs(t, err, errFakeGit)
		})
	})
}

func Test_declarationsAt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言を読む", func(t *testing.T) {
			t.Parallel()
			got, err := declarationsAt(t.Context(), fakeTree{base: declare(goOnly)}.run, "HEAD^1")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, []string{"go.yaml"}, got.names)
		})

		t.Run("ファイルが無ければ nil を返す", func(t *testing.T) {
			t.Parallel()
			got, err := declarationsAt(t.Context(), fakeTree{}.run, "HEAD^1")
			require.NoError(t, err)
			assert.Nil(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有無を調べられないときは無いと扱わない", func(t *testing.T) {
			t.Parallel()
			_, err := declarationsAt(t.Context(), fakeTree{failOn: "ls-tree"}.run, "HEAD^1")
			require.ErrorIs(t, err, errFakeGit)
		})

		t.Run("中身を取れないときは無いと扱わない", func(t *testing.T) {
			t.Parallel()
			_, err := declarationsAt(t.Context(), fakeTree{base: declare(goOnly), failOn: "show"}.run, "HEAD^1")
			require.ErrorIs(t, err, errFakeGit)
		})
	})
}

func Test_workflowsAt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリを除いた名前で返す", func(t *testing.T) {
			t.Parallel()
			got, err := workflowsAt(t.Context(), fakeTree{workflows: []string{"a.yaml", "b.yml"}}.run, "HEAD")
			require.NoError(t, err)
			assert.True(t, got["a.yaml"])
			assert.True(t, got["b.yml"])
			assert.False(t, got["c.yaml"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を取れない", func(t *testing.T) {
			t.Parallel()
			_, err := workflowsAt(t.Context(), fakeTree{failOn: "ls-tree"}.run, "HEAD")
			require.ErrorIs(t, err, errFakeGit)
		})
	})
}

func Test_checkNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ workflow の name は後に渡した宣言を採り、無い宣言は飛ばす", func(t *testing.T) {
			t.Parallel()
			renamed := `{"name": "PR が変えた名前", "workflow": "go.yaml", "paths": ["**.go"]}`
			got := checkNames(mustParse(t, renamed, docsOnly), nil, mustParse(t, goOnly))
			assert.Equal(t, map[string]string{"go.yaml": "Go", "docs.yaml": "Docs"}, got)
		})
	})
}

func Test_resolveChecks(t *testing.T) {
	t.Parallel()

	files := []string{"main.go"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base だけにある検査も待つ", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, docsOnly), map[string]bool{"go.yaml": true}, destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
		})

		t.Run("PR の側だけにある検査も待つ", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, docsOnly), mustParse(t, goOnly), map[string]bool{"docs.yaml": true, "go.yaml": true},
				destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
		})

		t.Run("両方にある検査は 1 回だけ数える", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, goOnly), map[string]bool{"go.yaml": true}, destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
		})

		t.Run("base に印があり workflow が消えていれば待たない", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, goRemovable), mustParse(t, docsOnly), map[string]bool{}, destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Empty(t, got.required)
			assert.Equal(t, []string{"go.yaml"}, got.released)
		})

		t.Run("PR の側に宣言が残っていても、待たないと決めた検査は待たない", func(t *testing.T) {
			t.Parallel()
			marked, err := resolveChecks(
				mustParse(t, goRemovable), mustParse(t, goRemovable), map[string]bool{},
				destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, selection{released: []string{"go.yaml"}}, marked)

			promoted, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, goOnly), map[string]bool{},
				destination{branch: "develop", promotion: true}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, selection{promoted: []string{"go.yaml"}}, promoted)
		})

		t.Run("昇格でも、PR が足した検査は workflow が無くても待つ", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, docsOnly), mustParse(t, docsOnly, goOnly), map[string]bool{"docs.yaml": true},
				destination{branch: "develop", promotion: true}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, selection{required: []string{"go.yaml"}}, got)
		})

		t.Run("昇格でも workflow が残っている検査は待つ", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, goOnly), map[string]bool{"go.yaml": true},
				destination{branch: "develop", promotion: true}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, selection{required: []string{"go.yaml"}}, got)
		})

		t.Run("base に印があっても workflow が残っていれば待つ", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(
				mustParse(t, goRemovable), mustParse(t, goRemovable), map[string]bool{"go.yaml": true}, destination{branch: mainLine}, files,
			)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Empty(t, got.released)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base に印が無い検査の workflow を消すと落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, docsOnly), map[string]bool{}, destination{branch: mainLine}, files,
			)
			require.ErrorIs(t, err, errNotRemovable)
			require.ErrorContains(t, err, "go.yaml")
		})

		t.Run("PR の側だけで付けた印は効かない", func(t *testing.T) {
			t.Parallel()
			_, err := resolveChecks(
				mustParse(t, goOnly), mustParse(t, goRemovable), map[string]bool{}, destination{branch: mainLine}, files,
			)
			require.ErrorIs(t, err, errNotRemovable)
		})

		t.Run("base に宣言が無いとき PR の側の印で待つ検査は減らない", func(t *testing.T) {
			t.Parallel()
			got, err := resolveChecks(nil, mustParse(t, goRemovable), map[string]bool{}, destination{branch: mainLine}, files)
			require.NoError(t, err)
			assert.Equal(t, []string{"go.yaml"}, got.required)
			assert.Empty(t, got.released)
		})
	})
}

func Test_declarations_resolve(t *testing.T) {
	t.Parallel()

	files := []string{"main.go"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("base に印があれば、この PR で走らない検査が消えたことも名指しする", func(t *testing.T) {
			t.Parallel()
			got, problems := mustParse(t, goRemovable).resolve(map[string]bool{}, destination{branch: mainLine}, []string{"README.md"})
			require.Empty(t, problems)
			assert.Equal(t, selection{released: []string{"go.yaml"}}, got)
		})
		t.Run("昇格では base に印が無くても待たずに名指しする", func(t *testing.T) {
			t.Parallel()
			got, problems := mustParse(t, goOnly).resolve(map[string]bool{}, destination{branch: "develop", promotion: true}, files)
			require.Empty(t, problems)
			assert.Equal(t, selection{promoted: []string{"go.yaml"}}, got)
		})
		t.Run("昇格でも base に印があれば印による検査として名指しする", func(t *testing.T) {
			t.Parallel()
			got, problems := mustParse(t, goRemovable).resolve(map[string]bool{}, destination{branch: "develop", promotion: true}, files)
			require.Empty(t, problems)
			assert.Equal(t, selection{released: []string{"go.yaml"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("この PR で走らない検査でも base に印が無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			promotionOnly := `{"name": "scan", "workflow": "scan.yaml", "branches": ["production"]}`
			_, problems := mustParse(t, promotionOnly).resolve(map[string]bool{}, destination{branch: mainLine}, files)
			require.ErrorIs(t, problems, errNotRemovable)
			require.ErrorContains(t, problems, "scan.yaml")
		})

		t.Run("印のある検査と一緒に消えても、印の無い検査だけを名指しして落ちる", func(t *testing.T) {
			t.Parallel()
			got, problems := mustParse(t, goRemovable, docsOnly).resolve(map[string]bool{}, destination{branch: mainLine}, files)
			require.ErrorIs(t, problems, errNotRemovable)
			require.ErrorContains(t, problems, "docs.yaml")
			assert.NotContains(t, problems.Error(), "go.yaml")
			assert.Equal(t, selection{released: []string{"go.yaml"}}, got)
		})
	})
}

func Test_prCheck_applies(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("paths に当たるファイルがあれば当たる", func(t *testing.T) {
			t.Parallel()
			check := mustParse(t, goOnly).checks["go.yaml"]
			assert.True(t, check.applies(mainLine, []string{"README.md", "main.go"}))
			assert.False(t, check.applies(mainLine, []string{"README.md"}))
		})

		t.Run("宛先が違えば paths に当たっても当たらない", func(t *testing.T) {
			t.Parallel()
			check := mustParse(t,
				`{"name": "a", "workflow": "a.yaml", "branches": ["production"], "paths": ["**.go"]}`).checks["a.yaml"]
			assert.True(t, check.applies("production", []string{"main.go"}))
			assert.False(t, check.applies(mainLine, []string{"main.go"}))
			assert.False(t, check.applies("production", []string{"README.md"}))
		})

		t.Run("branches だけの宣言は変更にかかわらず宛先で決まる", func(t *testing.T) {
			t.Parallel()
			check := mustParse(t, `{"name": "a", "workflow": "a.yaml", "branches": ["production"]}`).checks["a.yaml"]
			assert.True(t, check.applies("production", nil))
			assert.False(t, check.applies(mainLine, nil))
		})

		t.Run("always は変更にかかわらず当たる", func(t *testing.T) {
			t.Parallel()
			check := mustParse(t, `{"name": "a", "workflow": "a.yaml", "always": "全体を見る"}`).checks["a.yaml"]
			assert.True(t, check.applies(mainLine, nil))
		})
	})
}

func Test_selection_note(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限ちょうどでは何も書かない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, selection{changedFiles: maxFilteredFiles}.note())
		})

		t.Run("上限を超えると件数と手順の場所を書く", func(t *testing.T) {
			t.Parallel()
			got := selection{changedFiles: maxFilteredFiles + 1}.note()
			assert.Contains(t, got, "3001 ファイル")
			assert.Contains(t, got, setupGuide)
		})
	})
}
