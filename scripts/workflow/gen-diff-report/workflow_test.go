package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const command = "go run ./scripts/workflow/gen-diff-report"

// checkSteps は、生成物の検査 kind のステップを返す。
func checkSteps(t *testing.T, kind string) []workflow.Step {
	t.Helper()

	name := workflow.Dir + "/gen-" + kind + "-artifacts-check.yaml"
	source, err := workflow.ReadFile(filepath.Join("..", "..", ".."), name)
	require.NoError(t, err)
	file, err := workflow.Parse(name, string(source))
	require.NoError(t, err)
	require.Len(t, file.Jobs, 1)

	return file.Jobs[0].Steps
}

func reportStep(t *testing.T, kind string) workflow.Step {
	t.Helper()

	for _, step := range checkSteps(t, kind) {
		if strings.HasPrefix(step.Field("run").Text(), command) {
			return step
		}
	}

	require.Fail(t, "報告のステップが見つからない", kind)

	return workflow.Step{}
}

func workflowRules(t *testing.T, kind string) rules {
	t.Helper()

	env := reportStep(t, kind).Field("env")
	want, err := readRules(func(name string) string { return env.Field(name).Text() })
	require.NoError(t, err)

	return want
}

func namedStep(t *testing.T, kind, name string) workflow.Step {
	t.Helper()

	for _, step := range checkSteps(t, kind) {
		if step.Field("name").Text() == name {
			return step
		}
	}

	require.Fail(t, "ステップが見つからない", "%s: %s", kind, name)

	return workflow.Step{}
}

func detect(t *testing.T, step workflow.Step, repo repository) string {
	t.Helper()

	output := filepath.Join(t.TempDir(), "output")
	_, err := repo.Output(t.Context(), "", []string{"GITHUB_OUTPUT=" + output}, "bash", []string{"-c", step.Field("run").Text()})
	require.NoError(t, err)

	return readText(t, output)
}

func requireVerdictApart(t *testing.T, kind string) {
	t.Helper()

	detection := namedStep(t, kind, "Detect generated changes (file list)")
	assert.Equal(t, "gen_diff", detection.Field("id").Text())
	assert.False(t, detection.Field("if").Exists())

	repo := newRepository(t)
	assert.Equal(t, "has_diff=false\n", detect(t, detection, repo))
	repo.write(t, "src/new", "new\n")
	assert.Equal(t, "has_diff=true\n", detect(t, detection, repo))

	report := reportStep(t, kind)
	assert.Equal(t, "true", report.Field("continue-on-error").Text())
	assert.False(t, report.Field("if").Exists())
	assert.Contains(t, report.Field("run").Text(), `>> "$GITHUB_STEP_SUMMARY"`)

	verdict := namedStep(t, kind, "Fail if diff exists")
	assert.Equal(t, "steps.gen_diff.outputs.has_diff == 'true'", verdict.Field("if").Text())
	assert.Equal(t, "exit 1", verdict.Field("run").Text())
	assert.Greater(t, verdict.Line, detection.Line)
}

func TestWorkflowRules(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Go: OpenAPI の定義は源とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeSource,
				classify(workflowRules(t, "go"), []string{"openapi/paths/a.yaml"}, []drift{{status: "M", path: "pkg/exec/mock/mock_exec.go.gen.go"}}),
			)
		})

		t.Run("Go: 生成されたテストは生成物とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeArtifact,
				classify(
					workflowRules(t, "go"),
					[]string{"internal/controller/ctxhelper/recovered_ctx_test.go"},
					[]drift{{status: "M", path: "internal/controller/ctxhelper/recovered_ctx_test.go"}},
				),
			)
		})

		t.Run("Go: 道具の版の固定は生成器とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeGenerator,
				classify(workflowRules(t, "go"), []string{"mise.tool.toml"}, []drift{{status: "M", path: "pkg/exec/mock/mock_exec.go.gen.go"}}),
			)
		})

		t.Run("Go: 生成器の実装は、源でなく生成器とする", func(t *testing.T) {
			t.Parallel()

			generated := "internal/controller/ctxhelper/recovered_ctx.gen.go"

			assert.Equal(t, causeGenerator, classify(
				workflowRules(t, "go"), []string{"scripts/codegen/genctxkey/generator.go"}, []drift{{status: "M", path: generated}},
			))
		})

		t.Run("Go: 生成器の文書は、生成器とみなさない", func(t *testing.T) {
			t.Parallel()

			generated := "internal/controller/ctxhelper/recovered_ctx.gen.go"

			assert.Equal(t, causeArtifact, classify(
				workflowRules(t, "go"), []string{"scripts/codegen/genctxkey/README.md", generated}, []drift{{status: "M", path: generated}},
			))
		})

		t.Run("Go: テンプレートは生成器とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeGenerator,
				classify(
					workflowRules(t, "go"),
					[]string{"scripts/codegen/genctxkey/template_ctx.tpl"},
					[]drift{{status: "M", path: "pkg/exec/mock/mock_exec.go.gen.go"}},
				),
			)
		})

		t.Run("DB: マイグレーションは源とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeSource,
				classify(
					workflowRules(t, "db"),
					[]string{"database/migrations/1_a.up.sql"},
					[]drift{{status: "M", path: "docs/db-schema/index.html"}},
				),
			)
		})

		t.Run("DB: スキーマの書き出しは生成物とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeArtifact,
				classify(
					workflowRules(t, "db"),
					[]string{"database/gen/schema.gen.sql"},
					[]drift{{status: "M", path: "database/gen/schema.gen.sql"}},
				),
			)
		})

		t.Run("DB: 接続の設定は生成器とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeGenerator,
				classify(
					workflowRules(t, "db"),
					[]string{"internal/infrastructure/rdb/driver/config.go"},
					[]drift{{status: "M", path: "docs/db-schema/index.html"}},
				),
			)
		})

		t.Run("DB: 手書きの DAO の文書は、どれにも数えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeOutside,
				classify(
					workflowRules(t, "db"),
					[]string{"internal/infrastructure/rdb/dao/README.md"},
					[]drift{{status: "M", path: "docs/db-schema/index.html"}},
				),
			)
		})

		t.Run("OpenAPI: 手書きの定義は源とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeSource,
				classify(workflowRules(t, "oapi"), []string{"openapi/openapi.yaml"}, []drift{{status: "M", path: "openapi/openapi.gen.yaml"}}),
			)
		})

		t.Run("OpenAPI: まとめた定義は生成物とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeArtifact,
				classify(workflowRules(t, "oapi"), []string{"openapi/openapi.gen.yaml"}, []drift{{status: "M", path: "openapi/openapi.gen.yaml"}}),
			)
		})

		t.Run("OpenAPI: 道具の版の固定は生成器とする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				causeGenerator,
				classify(workflowRules(t, "oapi"), []string{"mise.tool.toml"}, []drift{{status: "M", path: "openapi/openapi.gen.yaml"}}),
			)
		})
	})
}

func TestWorkflowVerdict(t *testing.T) {
	t.Parallel()

	requireVerdictApart(t, "go")
	requireVerdictApart(t, "db")
	requireVerdictApart(t, "oapi")
}
