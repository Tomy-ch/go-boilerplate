package main

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/reporoot"
)

func Test_secretScanPushRecipe(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("push の一覧をこの道具に、tar を push 用の検査に渡す", func(t *testing.T) {
			t.Parallel()

			dir, err := os.Getwd()
			require.NoError(t, err)

			root, err := reporoot.From(dir)
			require.NoError(t, err)

			cmd := exec.CommandContext(t.Context(), "make", "-n", "--no-print-directory", "REMOTE=origin", "secret-scan-push")
			cmd.Dir = root

			output, err := cmd.Output()
			require.NoError(t, err)

			recipe := string(output)
			assert.Regexp(t, `^go run \./scripts/workflow/push-additions -remote 'origin' -- \\\n\s*sh -c '`, recipe)
			assert.Contains(t, recipe, `tool-image go_tool_runner < /dev/null)" || exit 1;`)
			assert.Contains(t, recipe, `export TOOL_IMAGE_TAG DOCKER_DEFAULT_PLATFORM="${DOCKER_DEFAULT_PLATFORM-}";`)
			assert.Contains(t, recipe, "run --rm -T go_tool_runner make secret-scan-push-ci'")
		})
	})
}
