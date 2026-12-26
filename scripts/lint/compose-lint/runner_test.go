package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// goRunner は、規則に合うツールランナーの override の本文です。
const goRunner = "services:\n  go_runner:\n    image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}\n    pull_policy: never\n"

// runnerServices は、ツールランナー 1 つと、ほかの Dockerfile から組むサービス 1 つの宣言です。
func runnerServices() map[string]service {
	return map[string]service{
		"go_runner": {Build: build{Dockerfile: runnerDockerfile, Target: "go_tools"}},
		"api":       {Build: build{Dockerfile: "docker/server/Dockerfile", Target: "tooling"}},
	}
}

func Test_loadOverride(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らないキーも落とさずに読み出す", func(t *testing.T) {
			t.Parallel()

			got, err := loadOverride(writeFile(t, "compose.yaml", "services: {}\nextra: 1\n"))

			require.NoError(t, err)
			assert.Equal(t, map[string]any{"services": map[string]any{}, "extra": 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadOverride(filepath.Join(t.TempDir(), "absent.yaml"))

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadOverride(writeFile(t, "compose.yaml", "services: [\n"))

			require.ErrorContains(t, err, "failed to parse")
		})
	})
}

func Test_checkRunners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前と pull_policy だけを決めていれば問題なしとする", func(t *testing.T) {
			t.Parallel()

			got, err := checkRunners(runnerServices(), parseOverride(t, goRunner))

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ツールランナーが compose に無ければ、問題なしと数えず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := checkRunners(map[string]service{"api": {}}, parseOverride(t, goRunner))

			require.ErrorIs(t, err, errNoRunner)
		})

		t.Run("宣言の無いツールランナーを報告する", func(t *testing.T) {
			t.Parallel()

			got, err := checkRunners(runnerServices(), nil)

			require.NoError(t, err)
			assert.Contains(t, got, "go_runner: image は")
		})

		t.Run("ツールランナーでないサービスを報告する", func(t *testing.T) {
			t.Parallel()

			got, err := checkRunners(runnerServices(), parseOverride(t, goRunner+"  api:\n    image: postgres:18\n"))

			require.NoError(t, err)
			assert.Contains(t, got, "api: ")
			assert.NotContains(t, got, "go_runner: ")
		})

		t.Run("services のほかのキーを報告する", func(t *testing.T) {
			t.Parallel()

			got, err := checkRunners(runnerServices(), parseOverride(t, goRunner+"volumes: {}\n"))

			require.NoError(t, err)
			assert.Contains(t, got, "volumes: ")
		})
	})
}

func Test_checkRunner(t *testing.T) {
	t.Parallel()

	const image = "localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた形なら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRunner("go_tools", map[string]any{"image": image, "pull_policy": "never"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上流のイメージを名指せば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("go_tools", map[string]any{"image": "golang:1", "pull_policy": "never"}), "image は")
		})

		t.Run("別の段の名前なら報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("node_tools", map[string]any{"image": image, "pull_policy": "never"}), "node_tools")
		})

		t.Run("タグが無くても起動できる形なら報告する", func(t *testing.T) {
			t.Parallel()

			loose := "localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:-latest}"

			assert.Contains(t, checkRunner("go_tools", map[string]any{"image": loose, "pull_policy": "never"}), "image は")
		})

		t.Run("registry から取れる設定なら報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("go_tools", map[string]any{"image": image}), "pull_policy")
		})

		t.Run("ほかの指定が在れば報告する", func(t *testing.T) {
			t.Parallel()

			declared := map[string]any{"image": image, "pull_policy": "never", "user": "root"}

			assert.Contains(t, checkRunner("go_tools", declared), "ほかは書けません")
		})
	})
}

// parseOverride は、override の本文を読み出します。
func parseOverride(t *testing.T, body string) map[string]any {
	t.Helper()

	var override map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(body), &override))

	return override
}
