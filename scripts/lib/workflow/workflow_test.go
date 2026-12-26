package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const minimal = "jobs:\n  a:\n    runs-on: x\n"

func writeFile(t *testing.T, root, name, body string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func writeWorkflow(t *testing.T, root, name, body string) {
	t.Helper()

	writeFile(t, root, Dir+"/"+name, body)
}

func linkOutside(t *testing.T, root, name string) {
	t.Helper()

	outside := t.TempDir()
	writeFile(t, outside, "secret", minimal)
	link := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o750))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), link))
}

func parse(t *testing.T, lines ...string) File {
	t.Helper()

	file, err := Parse("w.yaml", strings.Join(lines, "\n"))
	require.NoError(t, err)

	return file
}

func Test_Step_Calls(t *testing.T) {
	t.Parallel()

	calls := func(t *testing.T, uses string) bool {
		t.Helper()

		return Step{Node: document(t, uses)}.Calls(CommentAction)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の無い値に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(t, "uses: ./.github/actions/upsert-pr-comment # 投稿"))
		})

		t.Run("引用符付きの値に当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(t, "uses: './.github/actions/upsert-pr-comment'"))
		})

		t.Run("末尾に / があっても当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(t, "uses: ./.github/actions/upsert-pr-comment/"))
		})

		t.Run("途中に余分な . があっても当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(t, "uses: ././.github//actions/upsert-pr-comment"))
		})

		t.Run("名前の続きがある別のアクションには当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, calls(t, "uses: ./.github/actions/upsert-pr-comment-v2"))
		})

		t.Run("パス中のドットを任意の文字として扱わない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, calls(t, "uses: ./Xgithub/actions/upsert-pr-comment"))
		})

		t.Run("uses: の無いステップには当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, calls(t, "run: ./.github/actions/upsert-pr-comment"))
		})

		t.Run("ほかのキーの後ろに書いた uses: にも当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(t, "name: Comment\nif: always()\nuses: ./.github/actions/upsert-pr-comment"))
		})
	})
}

func Test_Load(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow を名前順に読み、ほかのファイルは含めない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "b.yml", minimal)
			writeWorkflow(t, root, "a.yaml", minimal)
			writeWorkflow(t, root, "README.md", "x")

			got, err := Load(root)

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, ".github/workflows/a.yaml", got[0].Path)
			assert.Equal(t, ".github/workflows/b.yml", got[1].Path)
			assert.Equal(t, "a", got[1].Jobs[0].ID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場が無ければ対象なしとして失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Load(t.TempDir())

			require.ErrorIs(t, err, ErrNoWorkflows)
		})

		t.Run("置き場に workflow が 1 本も無ければ対象なしとして失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "README.md", "x")

			_, err := Load(root)

			require.ErrorIs(t, err, ErrNoWorkflows)
		})

		t.Run("置き場を一覧できなければ、対象なしと区別して失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, Dir, "x")

			_, err := Load(root)

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.NotErrorIs(t, err, ErrNoWorkflows)
		})

		t.Run("読めない workflow を飛ばさず、その名前を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "a.yaml", minimal)
			require.NoError(t, os.Mkdir(filepath.Join(root, ".github", "workflows", "b.yaml"), 0o750))

			_, err := Load(root)

			require.ErrorIs(t, err, syscall.EISDIR)
			require.ErrorContains(t, err, "read .github/workflows/b.yaml")
		})

		t.Run("中身の無い workflow を、検査済みに数えず失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "a.yaml", minimal)
			writeWorkflow(t, root, "b.yaml", "")

			_, err := Load(root)

			require.ErrorIs(t, err, errDocuments)
			require.ErrorContains(t, err, ".github/workflows/b.yaml")
		})
	})
}

func Test_listNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場にある名前を、種類を選ばずに返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeWorkflow(t, root, "a.yaml", "x")
			writeWorkflow(t, root, "README.md", "x")

			got, err := listNames(root)

			require.NoError(t, err)
			assert.ElementsMatch(t, []string{"a.yaml", "README.md"}, got)
		})

		t.Run("置き場が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := listNames(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場がフォルダでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, Dir, "x")

			_, err := listNames(root)

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "read .github/workflows")
		})

		t.Run("置き場がリポジトリの外を指すリンクなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			linkOutside(t, root, Dir)

			_, err := listNames(root)

			require.ErrorContains(t, err, "path escapes from parent")
		})
	})
}

func Test_ReadFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの中のファイルを読む", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "a/b.yaml", "x")

			got, err := ReadFile(root, "a/b.yaml")

			require.NoError(t, err)
			assert.Equal(t, "x", string(got))
		})

		t.Run("リポジトリの中を指すリンクはたどる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeFile(t, root, "b.yaml", "x")
			require.NoError(t, os.Symlink("b.yaml", filepath.Join(root, "a.yaml")))

			got, err := ReadFile(root, "a.yaml")

			require.NoError(t, err)
			assert.Equal(t, "x", string(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ、その名前を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := ReadFile(t.TempDir(), "a.yaml")

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "read a.yaml")
		})

		t.Run("フォルダなら失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "a.yaml"), 0o750))

			_, err := ReadFile(root, "a.yaml")

			require.ErrorIs(t, err, syscall.EISDIR)
		})

		t.Run("リポジトリの外を指すリンクは、先を読まずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			linkOutside(t, root, "a.yaml")

			got, err := ReadFile(root, "a.yaml")

			require.ErrorContains(t, err, "path escapes from parent")
			assert.Empty(t, got)
		})
	})
}

func Test_SelectFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("yaml と yml の双方を選ぶ", func(t *testing.T) {
			t.Parallel()

			got := SelectFiles([]string{"a.yaml", "b.yml"}, ".github/workflows")

			assert.Equal(t, []string{".github/workflows/a.yaml", ".github/workflows/b.yml"}, got)
		})

		t.Run("読み取り順に依らず名前順へ整列する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"d/a.yaml", "d/b.yaml"}, SelectFiles([]string{"b.yaml", "a.yaml"}, "d"))
		})

		t.Run("渡されたディレクトリを前置したパスを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"some/dir/a.yaml"}, SelectFiles([]string{"a.yaml"}, "some/dir"))
		})

		t.Run("ワークフローでない拡張子は選ばない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, SelectFiles([]string{"README.md", "a.yaml.bak", "notes.txt"}, "d"))
		})

		t.Run("空のディレクトリは空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, SelectFiles(nil, "d"))
		})
	})
}

func Test_Parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パス、元の行、定義の全体、ジョブを渡す", func(t *testing.T) {
			t.Parallel()

			got := parse(t, "name: X", "jobs:", "  build:", "    runs-on: x")

			assert.Equal(t, "w.yaml", got.Path)
			assert.Equal(t, []string{"name: X", "jobs:", "  build:", "    runs-on: x"}, got.Lines)
			assert.Equal(t, "X", got.Root.Field("name").Text())
			require.Len(t, got.Jobs, 1)
			assert.Equal(t, "build", got.Jobs[0].ID)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("YAML として読めなければ、パスを挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("w.yaml", "jobs: [")

			require.ErrorContains(t, err, "w.yaml: parse: yaml: ")
		})

		t.Run("ジョブが無ければ、パスを挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := Parse("w.yaml", "name: X")

			require.ErrorIs(t, err, ErrNoJobs)
			require.ErrorContains(t, err, "w.yaml")
		})
	})
}

func Test_ParseAction(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("runs.steps のステップを返す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseAction("action.yaml", "runs:\n  steps:\n    - run: x\n")

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "x", got[0].Field("run").Text())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("YAML として読めなければ、パスを挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := ParseAction("action.yaml", "runs: [")

			require.ErrorContains(t, err, "action.yaml: parse: yaml: ")
		})

		t.Run("ステップの形が違えば、パスを挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := ParseAction("action.yaml", "runs:\n  steps: x\n")

			require.ErrorIs(t, err, ErrShape)
			require.ErrorContains(t, err, "action.yaml")
		})

		t.Run("ステップが 1 つも無ければ、パスを挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := ParseAction("action.yaml", "runs:\n  steps: []\n")

			require.ErrorIs(t, err, errNoSteps)
			require.ErrorContains(t, err, "action.yaml")
		})

		t.Run("runs: が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := ParseAction("action.yaml", "name: X\n")

			require.ErrorIs(t, err, errNoSteps)
		})
	})
}

func Test_readJobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ジョブの id、見出しの行、中身を、書かれた順に返す", func(t *testing.T) {
			t.Parallel()

			got, err := readJobs(document(t, "jobs: # 一覧", "  a: # 主", "    runs-on: x", "# 区切り", "  'b':", "    steps: [{run: y}]"))

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, "a", got[0].ID)
			assert.Equal(t, 2, got[0].Line)
			assert.Equal(t, "x", got[0].Field("runs-on").Text())
			assert.Empty(t, got[0].Steps)
			assert.Equal(t, "b", got[1].ID)
			assert.Equal(t, 5, got[1].Line)
			assert.Len(t, got[1].Steps, 1)
		})

		t.Run("字下げが 4 桁のジョブも読む", func(t *testing.T) {
			t.Parallel()

			got, err := readJobs(document(t, "jobs:", "    a:", "        steps:", "            - run: x"))

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Len(t, got[0].Steps, 1)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("jobs: が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readJobs(document(t, "on: push"))

			require.ErrorIs(t, err, ErrNoJobs)
		})

		t.Run("jobs: が空なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readJobs(document(t, "jobs: {}"))

			require.ErrorIs(t, err, ErrNoJobs)
		})

		t.Run("中身の無いジョブを読み飛ばさず、行を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readJobs(document(t, "jobs:", "  a:", "    runs-on: x", "  b:"))

			require.ErrorIs(t, err, ErrShape)
			require.ErrorContains(t, err, "4 行目: ジョブがマップではありません")
		})

		t.Run("ステップを読めないジョブがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readJobs(document(t, "jobs:", "  a:", "    steps: x"))

			require.ErrorIs(t, err, ErrShape)
		})
	})
}

func Test_readSteps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステップを、最初のキーの行と一緒に返す", func(t *testing.T) {
			t.Parallel()

			got, err := readSteps(document(t, "steps:", "  # 先頭の説明", "  - uses: x", "    with:", "      k: v", "  - run: y"))

			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, 3, got[0].Line)
			assert.Equal(t, "v", got[0].Field("with").Field("k").Text())
			assert.Equal(t, 6, got[1].Line)
		})

		t.Run("steps: が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			got, err := readSteps(document(t, "uses: ./x.yaml"))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("steps: の値が無ければ、ステップの無い形と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readSteps(document(t, "steps:"))

			require.ErrorIs(t, err, ErrShape)
			require.ErrorContains(t, err, "1 行目: steps: が列ではありません")
		})

		t.Run("マップでないステップがあれば、行を挙げて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := readSteps(document(t, "steps:", "  - run: x", "  - y"))

			require.ErrorIs(t, err, ErrShape)
			require.ErrorContains(t, err, "3 行目: ステップがマップではありません")
		})
	})
}

func Test_shapeError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行と理由を持つ ErrShape を返す", func(t *testing.T) {
			t.Parallel()

			err := shapeError(3, "理由")

			require.ErrorIs(t, err, ErrShape)
			assert.Equal(t, "3 行目: 理由: 定義の形が違います", err.Error())
		})
	})
}
