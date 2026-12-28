package main

import (
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/lib/workflow"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const checkoutHead = "name: T\n\njobs:\n  one:\n    steps:\n"

func newWorkflowRepo(t *testing.T, workflows map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, filepath.FromSlash(workflow.Dir))
	require.NoError(t, os.MkdirAll(dir, 0o750))
	for name, body := range workflows {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), filePerm))
	}
	return root
}

func mustParseWorkflow(t *testing.T, body string) workflow.File {
	t.Helper()
	file, err := workflow.Parse(workflow.Dir+"/a.yaml", body)
	require.NoError(t, err)
	return file
}

func Test_checkCheckouts(t *testing.T) {
	t.Parallel()

	const (
		declared = checkoutHead + "      - uses: actions/checkout@x\n        env:\n          GIT_COMMITTER_EMAIL: ci@example.invalid\n"
		missing  = checkoutHead + "      - uses: actions/checkout@x\n"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全ての checkout に宣言があれば通る", func(t *testing.T) {
			t.Parallel()
			root := newWorkflowRepo(t, map[string]string{"a.yaml": declared, "b.yml": declared})
			require.NoError(t, checkCheckouts(root))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言の無い checkout を全てのファイルから集めて弾く", func(t *testing.T) {
			t.Parallel()
			root := newWorkflowRepo(t, map[string]string{"a.yaml": missing, "b.yaml": declared, "c.yml": missing})
			err := checkCheckouts(root)
			require.ErrorIs(t, err, errCheckoutEmail)
			assert.Contains(t, err.Error(), ".github/workflows/a.yaml:6（ジョブ one）, .github/workflows/c.yml:6（ジョブ one）")
			assert.NotContains(t, err.Error(), "b.yaml")
		})

		t.Run("workflow を読めなければ弾く", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkCheckouts(t.TempDir()), workflow.ErrNoWorkflows)
		})

		t.Run("解釈できない workflow があれば弾く", func(t *testing.T) {
			t.Parallel()
			root := newWorkflowRepo(t, map[string]string{"a.yaml": declared, "b.yaml": "name: T\n"})
			require.ErrorIs(t, checkCheckouts(root), workflow.ErrNoJobs)
		})
	})
}

func Test_checkoutsWithoutEmail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("with の後ろにある env の宣言を認める", func(t *testing.T) {
			t.Parallel()
			body := checkoutHead + "      - name: Checkout\n        if: always()\n        uses: actions/checkout@x\n" +
				"        with:\n          fetch-depth: 0\n        env:\n          OTHER: a\n          GIT_COMMITTER_EMAIL: ci@example.invalid\n"
			assert.Empty(t, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})

		t.Run("checkout を呼ばないステップとコメントは見ない", func(t *testing.T) {
			t.Parallel()
			body := checkoutHead + "      # uses: actions/checkout@x\n      - uses: actions/checkout-other@x\n" +
				"      - run: |\n          uses: actions/checkout@x\n"
			assert.Empty(t, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の違う宣言を返す", func(t *testing.T) {
			t.Parallel()
			body := checkoutHead + "      - uses: actions/checkout@x\n        env:\n          GIT_COMMITTER_EMAIL: someone@example.com\n"
			assert.Equal(t, []string{".github/workflows/a.yaml:6（ジョブ one）"}, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})

		t.Run("1 つのジョブに複数ある checkout を別々に見る", func(t *testing.T) {
			t.Parallel()
			body := checkoutHead + "      - uses: actions/checkout@x\n        env:\n          GIT_COMMITTER_EMAIL: ci@example.invalid\n" +
				"      - uses: actions/checkout@x\n        with:\n          path: other\n"
			assert.Equal(t, []string{".github/workflows/a.yaml:9（ジョブ one）"}, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})

		t.Run("ジョブやワークフロー全体の env は宣言と認めない", func(t *testing.T) {
			t.Parallel()
			body := "name: T\n\nenv:\n  GIT_COMMITTER_EMAIL: ci@example.invalid\n\njobs:\n  one:\n    env:\n" +
				"      GIT_COMMITTER_EMAIL: ci@example.invalid\n    steps:\n      - uses: actions/checkout@x\n"
			assert.Equal(t, []string{".github/workflows/a.yaml:11（ジョブ one）"}, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})

		t.Run("先頭でないジョブの、id と if を持つ checkout も見る", func(t *testing.T) {
			t.Parallel()
			body := "name: T\n\njobs:\n  called:\n    uses: ./.github/workflows/b.yaml\n  one:\n    steps:\n      - run: echo\n" +
				"  two:\n    steps:\n      - id: src\n        if: always()\n        uses: actions/checkout@x\n"
			assert.Equal(t, []string{".github/workflows/a.yaml:13（ジョブ two）"}, checkoutsWithoutEmail(mustParseWorkflow(t, body)))
		})
	})
}

func Test_isCheckout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版の付いた checkout を認める", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isCheckout("actions/checkout@x"))
		})

		t.Run("大文字と末尾の区切りの違いは同じ action とみなす", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isCheckout("Actions/Checkout/@x"))
		})

		t.Run("名前が続く別の action は認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isCheckout("actions/checkout-other@x"))
		})

		t.Run("下の階層の action は認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isCheckout("actions/checkout/sub@x"))
		})

		t.Run("ローカルの action と空の値は認めない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isCheckout("./actions/checkout"))
			assert.False(t, isCheckout("./actions/checkout@x"))
			assert.False(t, isCheckout(""))
		})
	})
}
