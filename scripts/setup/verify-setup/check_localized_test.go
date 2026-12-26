package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mockConfig      = "docker/mock-auth-server/config.json"
	runtimeCheck    = ".codex/scripts/runtime-check.sh"
	dastWorkflow    = ".github/workflows/zap-api-scan.yaml"
	sonarWorkflow   = ".github/workflows/sonarqube.yaml"
	sonarProperties = "sonar-project.properties"

	// 続けて書くと、名前の置き換えがこのテストの入力も書き換える。
	upstreamName = "go-" + "boilerplate\n"
)

func sonar(key, organization, name string) string {
	return "sonar.projectKey=" + key + "\nsonar.organization=" + organization + "\nsonar.projectName=" + name + "\n"
}

func mockProvider(mappings string) string {
	return `{"tokenCallbacks":[{"requestMappings":[` + mappings + `]}]}`
}

// newLocalizedTree は、置き換えが終わって値が揃ったリポジトリを作る。
func newLocalizedTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()

	write(t, root, "env/.env", "APP_NAME=example-app\nAUTH_AUDIENCE=example-module-api\n")
	write(t, root, "env/.env.dast", "APP_NAME=example-app\nAUTH_AUDIENCE=example-module-api\n")
	write(t, root, "env/.env.ci", "APP_NAME=example-app\n")
	write(t, root, mockConfig, mockProvider(`{"claims":{"aud":["example-module-api","example-module-client"],"azp":"example-module-client"}}`))
	write(t, root, runtimeCheck, "curl --data 'client_id=example-module-client' \\\n")
	write(t, root, dastWorkflow, "  -d 'client_id=example-module-client' \\\n")
	write(t, root, sonarWorkflow, "name: SonarQube\n")
	write(t, root, sonarProperties, sonar("Example-Org_example-repo", "example-org", "example-repo"))

	return root
}

// checkLocalized は、root の全ファイルを git に載せて check-localized.sh を走らせ、終了コードと出力を返す。
func checkLocalized(t *testing.T, root string) (int, string, string) {
	t.Helper()

	script, err := filepath.Abs("check-localized.sh")
	require.NoError(t, err)

	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1",
		"MODULE=example-module", "REPOSITORY=Example-Org/example-repo", "APP_NAME=example-app",
	}

	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--all", "--force"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // 引数はすぐ上の固定値
		cmd.Dir, cmd.Env = root, env

		output, err := cmd.CombinedOutput()
		require.NoError(t, err, string(output))
	}

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), "bash", script) //nolint:gosec // このフォルダにあるスクリプト
	cmd.Dir, cmd.Env = root, env
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); cmd.ProcessState == nil {
		require.NoError(t, err)
	}

	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// rejects は、揃った木の rel を content に変えると、reported を示して拒むことを確かめる。
func rejects(t *testing.T, rel, content, reported string) {
	t.Helper()

	root := newLocalizedTree(t)
	write(t, root, rel, content)

	code, stdout, _ := checkLocalized(t, root)
	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, reported)
	assert.NotContains(t, stdout, "OK")
}

func TestCheckLocalized(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値が揃っていれば通す", func(t *testing.T) {
			t.Parallel()

			code, stdout, stderr := checkLocalized(t, newLocalizedTree(t))
			assert.Zero(t, code)
			assert.Equal(t, "localized values: OK\n", stdout)
			assert.Empty(t, stderr)
		})

		t.Run("置換しないと決めた場所に残る古い名前は通す", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			write(t, root, "docs/guide.md", upstreamName)
			write(t, root, "scripts/setup/README.md", upstreamName)
			write(t, root, "scripts/setup/tool.ts", upstreamName)
			write(t, root, "internal/api.gen.go", upstreamName)
			write(t, root, "openapi/openapi.gen.yaml", upstreamName)
			write(t, root, ".codex/scripts/gh-pr-merge.sh", upstreamName)

			code, stdout, _ := checkLocalized(t, root)
			assert.Zero(t, code, stdout)
		})

		t.Run("SonarQube が撤去済みでも通す", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, sonarWorkflow)))
			require.NoError(t, os.Remove(filepath.Join(root, sonarProperties)))

			code, stdout, _ := checkLocalized(t, root)
			assert.Zero(t, code, stdout)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い名前が残ったファイルを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "tool.mk", upstreamName, "tool.mk")
		})

		t.Run("古い名前が残った初期設定の道具の Go を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "scripts/setup/lib/tool.go", upstreamName, "scripts/setup/lib/tool.go")
		})

		t.Run("env の audience の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env", "APP_NAME=example-app\nAUTH_AUDIENCE=example-repo-api\n", "env/.env AUTH_AUDIENCE")
		})

		t.Run("DAST の env の audience の欠落を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env.dast", "APP_NAME=example-app\n", "env/.env.dast AUTH_AUDIENCE")
		})

		t.Run("発行者の aud の不足を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig,
				mockProvider(`{"claims":{"aud":["example-module-client"],"azp":"example-module-client"}}`), "mock provider aud")
		})

		t.Run("発行者の azp の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig,
				mockProvider(`{"claims":{"aud":["example-module-api","example-module-client"],"azp":"example-module-api"}}`), "mock provider azp")
		})

		t.Run("発行者の設定が空なら拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, `{"tokenCallbacks":[]}`, "mock provider aud")
		})

		t.Run("2 つ目の対応だけ azp が無い設定を拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(
				`{"claims":{"aud":["example-module-api","example-module-client"],"azp":"example-module-client"}},`+
					`{"claims":{"aud":["example-module-api","example-module-client"]}}`,
			), "mock provider azp")
		})

		t.Run("ローカルの確認の client_id の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, runtimeCheck, "curl --data \"client_id=example-repo-client\"\n", runtimeCheck+" client_id")
		})

		t.Run("DAST の client_id の欠落を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, dastWorkflow, "\n", dastWorkflow+" client_id")
		})

		t.Run("client_id の後ろの余分な文字を拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, dastWorkflow, "-d 'client_id=example-module-client%20'\n", dastWorkflow+" client_id")
		})

		t.Run("アプリ名の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env.ci", "APP_NAME=example-module\n", "env/.env.ci APP_NAME")
		})

		t.Run("解析の送り先の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_example-module", "example-org", "example-repo"), "sonar.projectKey")
		})

		t.Run("解析の組織の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_example-repo", "tomy-ch", "example-repo"), "sonar.organization")
		})

		t.Run("解析の表示名の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_example-repo", "example-org", "example-module"), "sonar.projectName")
		})

		t.Run("発行者の設定が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, mockConfig)))

			code, stdout, stderr := checkLocalized(t, root)
			assert.Positive(t, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, mockConfig)
		})

		t.Run("解析の設定が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, sonarProperties)))

			code, stdout, stderr := checkLocalized(t, root)
			assert.Positive(t, code)
			assert.Contains(t, stdout, "sonar.projectKey")
			assert.Contains(t, stderr, sonarProperties)
		})
	})
}
