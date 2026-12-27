package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"
	"go-boilerplate/scripts/lib/workflow"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/markerbaseline"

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
func newTree(t *testing.T, baseline string) string {
	t.Helper()

	root := t.TempDir()
	write(t, root, "a.md", "<!-- "+"sample-api"+":begin -->\n<!-- "+"sample-api"+":end -->\n")
	write(t, root, markerbaseline.File, baseline)

	return root
}

func repositoryRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)
	root, err := reporoot.From(dir)
	require.NoError(t, err)

	return root
}

func readWorkflow(t *testing.T, root, name string) workflow.File {
	t.Helper()

	rel := workflow.Dir + "/" + name
	file, err := workflow.Parse(rel, read(t, root, rel))
	require.NoError(t, err)
	require.Len(t, file.Jobs, 1)

	return file
}

func comparesMarkers(step workflow.Step) bool {
	return step.Field("run").Text() == "go run ./scripts/lint/marker-baseline"
}

func Test_pullRequestTrigger(t *testing.T) {
	t.Parallel()

	const (
		entry  = "doc-references.yaml"
		called = "md-lint.yaml"
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("照合を走らせる検査は、どのファイルを変えた pull request でも起動する", func(t *testing.T) {
			t.Parallel()

			var declared struct {
				Checks []map[string]any `json:"checks"`
			}
			require.NoError(t, json.Unmarshal([]byte(read(t, repositoryRoot(t), ".github/settings/checks.json")), &declared))

			index := slices.IndexFunc(declared.Checks, func(check map[string]any) bool { return check["workflow"] == entry })
			require.GreaterOrEqual(t, index, 0)
			assert.NotEmpty(t, declared.Checks[index]["always"])
			assert.NotContains(t, declared.Checks[index], "paths")
			assert.NotContains(t, declared.Checks[index], "branches")
			assert.NotContains(t, declared.Checks[index], "skippableJobs")

			events := readWorkflow(t, repositoryRoot(t), entry).Root.Field("on")
			assert.Contains(t, events.Names(), "pull_request")
			assert.False(t, events.Field("pull_request").Exists())
		})

		t.Run("起動した検査は、照合の手順を持つ job を必ず呼ぶ", func(t *testing.T) {
			t.Parallel()

			caller := readWorkflow(t, repositoryRoot(t), entry).Jobs[0]
			assert.Equal(t, "./"+workflow.Dir+"/"+called, caller.Field("uses").Text())
			assert.Equal(t, "pull-request", caller.Field("with").Field("check").Text())
			assert.False(t, caller.Field("if").Exists())
			assert.False(t, caller.Field("needs").Exists())
		})

		t.Run("呼ばれた job は、前の手順が落ちても照合し、違いがあれば失敗する", func(t *testing.T) {
			t.Parallel()

			job := readWorkflow(t, repositoryRoot(t), called).Jobs[0]
			assert.False(t, job.Field("if").Exists())
			assert.False(t, job.Field("needs").Exists())
			assert.False(t, job.Field("continue-on-error").Exists())

			index := slices.IndexFunc(job.Steps, comparesMarkers)
			require.GreaterOrEqual(t, index, 0)
			assert.Equal(t, "${{ !cancelled() && inputs.check == 'pull-request' }}", job.Steps[index].Field("if").Text())
			assert.False(t, job.Steps[index].Field("continue-on-error").Exists())
		})

		t.Run("照合する前に、pull request の内容を取り出す", func(t *testing.T) {
			t.Parallel()

			steps := readWorkflow(t, repositoryRoot(t), called).Jobs[0].Steps
			checkout := slices.IndexFunc(steps, func(step workflow.Step) bool {
				return strings.HasPrefix(step.Field("uses").Text(), "actions/checkout@")
			})
			require.GreaterOrEqual(t, checkout, 0)
			assert.False(t, steps[checkout].Field("if").Exists())
			assert.Less(t, checkout, slices.IndexFunc(steps, comparesMarkers))

			for _, step := range steps {
				assert.False(t, step.Field("with").Field("ref").Exists())
			}
		})

		t.Run("照合の手順は、道具と一緒に撤去される区間に在る", func(t *testing.T) {
			t.Parallel()

			file := readWorkflow(t, repositoryRoot(t), called)
			begin := slices.Index(file.Lines, "      # "+"boilerplate-only"+":begin")
			end := slices.Index(file.Lines, "      # "+"boilerplate-only"+":end")
			index := slices.IndexFunc(file.Jobs[0].Steps, comparesMarkers)
			require.GreaterOrEqual(t, begin, 0)
			require.GreaterOrEqual(t, index, 0)

			command := file.Jobs[0].Steps[index].Field("run").Line - 1
			assert.Less(t, begin, command)
			assert.Less(t, command, end)
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基準値と同じなら通す", func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			require.NoError(t, run(newTree(t, `{"a.md": 2}`), nil, &stdout, io.Discard))
			assert.Equal(t, "✓ marker-baseline: 1 ファイル、差分なし\n", stdout.String())
		})

		t.Run("--write で、いまの行数へ書き直す", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, `{"gone.md": 9}`)

			var stdout bytes.Buffer

			require.NoError(t, run(root, []string{"--write"}, &stdout, io.Discard))
			assert.Equal(t, "✓ marker-baseline: 1 ファイルで更新しました\n", stdout.String())
			assert.JSONEq(t, `{"a.md": 2}`, read(t, root, markerbaseline.File))
		})

		t.Run("このリポジトリの印の行数が、基準値と同じになる", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run(repositoryRoot(t), nil, io.Discard, io.Discard))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違いがあれば、直し方を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			err := run(newTree(t, `{"a.md": 4}`), nil, io.Discard, io.Discard)
			require.ErrorIs(t, err, errMoved)
			require.ErrorContains(t, err, "4 → 2 行")
			require.ErrorContains(t, err, "--write")
		})

		t.Run("--dry-run を付けた --write は、書かずに照合する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, `{"a.md": 4}`)

			require.ErrorIs(t, run(root, []string{"--write", "--dry-run"}, io.Discard, io.Discard), errMoved)
			assert.JSONEq(t, `{"a.md": 4}`, read(t, root, markerbaseline.File))
		})

		t.Run("基準値が無ければ、全部の印を違いとして失敗する", func(t *testing.T) {
			t.Parallel()

			root := newTree(t, "{}")
			require.NoError(t, os.Remove(filepath.Join(root, markerbaseline.File)))

			require.ErrorIs(t, run(root, nil, io.Discard, io.Discard), errMoved)
		})

		t.Run("基準値の形が壊れていれば失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t, "[]"), nil, io.Discard, io.Discard), markerbaseline.ErrShape)
		})

		t.Run("引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.TempDir(), []string{"extra"}, io.Discard, io.Discard), cliargs.ErrCount)
		})

		t.Run("結果を書き出せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(newTree(t, `{"a.md": 2}`), nil, brokenWriter{}, io.Discard), io.ErrClosedPipe)
			require.ErrorIs(t, run(newTree(t, `{"a.md": 2}`), []string{"--write"}, brokenWriter{}, io.Discard), io.ErrClosedPipe)
		})
	})
}

func Test_diff(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じなら、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, diff(markerbaseline.Baseline{"a.md": 2}, markerbaseline.Baseline{"a.md": 2}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("現れた、変わった、無くなったを、パスの順に返す", func(t *testing.T) {
			t.Parallel()

			got := diff(markerbaseline.Baseline{"b.md": 4, "a.md": 1}, markerbaseline.Baseline{"b.md": 2, "c.md": 2})
			require.Len(t, got, 3)
			assert.Contains(t, got[0], "マーカー行が現れました: a.md（1 行）")
			assert.Equal(t, "マーカー行数が変わりました: b.md（2 → 4 行）", got[1])
			assert.Contains(t, got[2], "マーカー行が無くなりました: c.md")
		})
	})
}
