package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	errWD checkError = "getwd failed"

	testDeclaration = `{"checks": [{"name": "a", "workflow": "a.yaml", "paths": [".github/workflows/a.yaml"]}]}`
	syncedWorkflow  = runNameLine + "\non:\n  pull_request:\n    paths:\n      - '.github/workflows/a.yaml'\n  workflow_dispatch:\n\n" + testConcurrency + testJobs
	testJobs        = "jobs:\n  a:\n    runs-on: ubuntu-latest\n"
	driftedWorkflow = "on:\n  pull_request:\n    paths:\n      - 'go.mod'\n  workflow_dispatch:\n\n" + testConcurrency + testJobs
)

func newTestRepo(t *testing.T, declaration string, workflows map[string]string) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, workflowDir), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(declarationFile)), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, declarationFile), []byte(declaration), filePerm))
	for name, body := range workflows {
		require.NoError(t, os.WriteFile(filepath.Join(root, workflowDir, name), []byte(body), filePerm))
	}
	return root
}

func readWorkflow(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, workflowDir, "a.yaml")) //nolint:gosec // path from t.TempDir
	require.NoError(t, err)
	return string(data)
}

func Test_checkError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文面をそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "getwd failed", errWD.Error())
		})
	})
}

func Test_detailError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("種類の後ろに対象を添える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "getwd failed: a.yaml", (&detailError{errWD, "a.yaml"}).Error())
		})
	})
}

func Test_detailError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("重ねても元の種類を判別できる", func(t *testing.T) {
			t.Parallel()
			err := &detailError{&detailError{errWD, "inner"}, "outer"}
			require.ErrorIs(t, err, errWD)
			assert.NotErrorIs(t, err, errUsage)
		})
	})
}

func Test_problemsError_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行に 1 件ずつ並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errWD.Error()+"\n"+errUsage.Error(), problemsError{errWD, errUsage}.Error())
		})
	})
}

func Test_problemsError_Unwrap(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("含むどの種類も判別できる", func(t *testing.T) {
			t.Parallel()
			err := problemsError{errWD, errUsage}
			require.ErrorIs(t, err, errWD)
			require.ErrorIs(t, err, errUsage)
			assert.NotErrorIs(t, err, errDrift)
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apply は書き換え、check はその結果を通す", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, testDeclaration, map[string]string{"a.yaml": driftedWorkflow})
			wd := func() (string, error) { return root, nil }
			require.NoError(t, run([]string{"apply"}, wd))
			assert.Equal(t, syncedWorkflow, readWorkflow(t, root))
			assert.NoError(t, run([]string{"check"}, wd))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サブコマンドが無いか未知なら使い方を返す", func(t *testing.T) {
			t.Parallel()
			wd := func() (string, error) { return t.TempDir(), nil }
			require.ErrorIs(t, run(nil, wd), errUsage)
			require.ErrorIs(t, run([]string{"verify"}, wd), errUsage)
		})

		t.Run("引数が 2 つなら verdict だけを受け、番号を確かめる", func(t *testing.T) {
			t.Parallel()
			wd := func() (string, error) { return t.TempDir(), nil }
			require.ErrorIs(t, run([]string{"check", "7"}, wd), errUsage)
			require.ErrorIs(t, run([]string{verdictCommand}, wd), errUsage)
			require.ErrorIs(t, run([]string{verdictCommand, ""}, wd), errPullNumber)
		})

		t.Run("作業ディレクトリの取得失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			err := run([]string{"check"}, func() (string, error) { return "", errWD })
			require.ErrorIs(t, err, errWD)
		})
	})
}

func Test_applyOrCheck(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言のファイルが無ければ弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, applyOrCheck(t.TempDir(), true), os.ErrNotExist)
		})

		t.Run("読めない宣言を弾く", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, "", map[string]string{"a.yaml": syncedWorkflow})
			require.ErrorIs(t, applyOrCheck(root, true), errSyntax)
		})

		t.Run("workflow が 1 本も無ければ弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, applyOrCheck(newTestRepo(t, testDeclaration, nil), true), errNoWorkflow)
		})

		t.Run("check はずれた workflow を名指しし、書き換えない", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, testDeclaration, map[string]string{"a.yaml": driftedWorkflow})
			err := applyOrCheck(root, true)
			require.ErrorIs(t, err, errDrift)
			assert.Contains(t, err.Error(), "a.yaml")
			assert.Equal(t, driftedWorkflow, readWorkflow(t, root))
		})

		t.Run("実在しない path と飛ばされうる job を、check も apply も弾く", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, strings.Replace(testDeclaration, `a.yaml"]`, `a.yaml", "gone.txt"]`, 1), map[string]string{
				"a.yaml": driftedWorkflow + "    if: github.actor == 'x'\n",
			})
			err := applyOrCheck(root, true)
			require.ErrorIs(t, err, errPathGone)
			require.ErrorIs(t, err, errJobSkipped)
			err = applyOrCheck(root, false)
			require.ErrorIs(t, err, errPathGone)
			require.ErrorIs(t, err, errJobSkipped)
			assert.Equal(t, driftedWorkflow+"    if: github.actor == 'x'\n", readWorkflow(t, root))
		})

		t.Run("起動口も外す理由も無い検査は check も apply も弾き、何も書かない", func(t *testing.T) {
			t.Parallel()
			prOnly := strings.Replace(driftedWorkflow, "  workflow_dispatch:\n", "", 1)
			root := newTestRepo(t, testDeclaration, map[string]string{"a.yaml": prOnly})
			require.ErrorIs(t, applyOrCheck(root, true), errNotDispatchable)
			require.ErrorIs(t, applyOrCheck(root, false), errNotDispatchable)
			assert.Equal(t, prOnly, readWorkflow(t, root))
		})

		t.Run("ほかに違反があれば apply は何も書かない", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, testDeclaration, map[string]string{
				"a.yaml": driftedWorkflow,
				"b.yaml": strings.Replace(syncedWorkflow, "a.yaml", "b.yaml", 1),
			})
			require.ErrorIs(t, applyOrCheck(root, false), errNotDeclared)
			assert.Equal(t, driftedWorkflow, readWorkflow(t, root))
		})
	})
}

func Test_loadWorkflows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("yaml と yml だけを名前順に読む", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, "", map[string]string{"b.yml": "on:\n", "a.yaml": "on:\n", "README.md": "x"})
			require.NoError(t, os.Mkdir(filepath.Join(root, workflowDir, "dir.yaml"), 0o750))
			workflows, err := loadWorkflows(root)
			require.NoError(t, err)
			require.Len(t, workflows, 2)
			assert.Equal(t, "a.yaml", workflows[0].name)
			assert.Equal(t, "b.yml", workflows[1].name)
			assert.Equal(t, []string{"on:", ""}, workflows[0].lines)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow の置き場所が無ければ弾く", func(t *testing.T) {
			t.Parallel()
			_, err := loadWorkflows(t.TempDir())
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("読めないファイルの失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, "", nil)
			require.NoError(t, os.Symlink(filepath.Join(root, "missing"), filepath.Join(root, workflowDir, "a.yaml")))
			_, err := loadWorkflows(root)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_writeWorkflows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("末尾の改行を保って書く", func(t *testing.T) {
			t.Parallel()
			root := newTestRepo(t, "", nil)
			w := newWorkflow("a.yaml", syncedWorkflow)
			w.path = filepath.Join(root, workflowDir, w.name)
			require.NoError(t, writeWorkflows([]workflow{w}))
			assert.Equal(t, syncedWorkflow, readWorkflow(t, root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き込みの失敗を伝播する", func(t *testing.T) {
			t.Parallel()
			w := workflow{name: "a.yaml", path: filepath.Join(t.TempDir(), "missing", "a.yaml")}
			require.ErrorIs(t, writeWorkflows([]workflow{w}), os.ErrNotExist)
		})
	})
}
