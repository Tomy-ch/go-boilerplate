package moduletarget

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func Test_List(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象だけを、ルートからの相対パスで返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			for _, rel := range []string{
				"go.mod", "cmd/main.go", "LICENSE", "docs/a.md", "vendor/a.go", "sub/node_modules/a.js", "tmp/a.go", ".git/a.go",
			} {
				write(t, root, rel, "")
			}

			got, err := List(root)
			require.NoError(t, err)
			assert.Equal(t, []string{"cmd/main.go", "go.mod"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("走査できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := List(filepath.Join(t.TempDir(), "absent"))
			require.Error(t, err)
		})
	})
}

func Test_Is(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("モジュール名が現れるファイルを対象にする", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{
				"internal/domain/user/user.go", "go.mod", "docker-compose.yaml", ".github/workflows/ci.yml", "README.md",
				"scripts/tool.js", "scripts/tool.cjs", "scripts/tool.mjs", "package.json", "public/index.html",
				".makefiles/graphify/export.mk", ".codex/scripts/runtime-check.sh", ".claude/scripts/graph-affected.ts",
				"docker/api/Dockerfile", "env/.env", "env/.env.dast",
			} {
				assert.True(t, Is(rel), rel)
			}
		})

		t.Run("初期設定の道具は、Go だけを対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Is("scripts/setup/lib/files/files.go"))
			assert.True(t, Is("scripts/setup/lib/files/files_test.go"))
			assert.False(t, Is("scripts/setup/README.md"))
			assert.False(t, Is("scripts/setup/tool.ts"))
			assert.False(t, Is("scripts/setup/verify-setup/localize-ci.sh"))
		})

		t.Run("前半が同じだけのパスは外さない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Is("docs-assets/src/main.html"))
			assert.True(t, Is("scripts/setup-notes.md"))
			assert.True(t, Is("openapi/my-openapi.gen.yaml"))
		})

		t.Run("生成物のうち GORM の DAO だけは対象にする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, Is("internal/infrastructure/rdb/gormpoc/gen/query/outbox.gen.go"))
			assert.True(t, Is("internal/infrastructure/rdb/dao/gen/system/query/outbox.gen.go"))
			assert.False(t, Is("internal/infrastructure/rdb/sqlc/gen/models.gen.go"))
			assert.False(t, Is("internal/infrastructure/rdb/gormpoc/genx/outbox.gen.go"))
			assert.False(t, Is("internal/infrastructure/rdb/dao/genx/outbox.gen.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書と、マージ先を確かめるスクリプトを外す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, Is("docs/architecture.md"))
			assert.False(t, Is(".codex/scripts/gh-pr-merge.sh"))
		})

		t.Run("生成物を外す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, Is("internal/gen/server.gen.go"))
			assert.False(t, Is("internal/gen/user.gen.sql.go"))
			assert.False(t, Is("openapi/openapi.gen.yaml"))
			assert.False(t, Is("internal/domain/user/user_repository_mock.go"))
		})

		t.Run("名指ししていない env を外す", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{
				"env/.env.ci", "env/.env.local", "env/.env.dev", "env/.env.stg", "env/.env.prd",
				"other/env/.env", "other/env/.env.dast",
			} {
				assert.False(t, Is(rel), rel)
			}
		})

		t.Run("対象でない種類のファイルを外す", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{"database/a.up.sql", "mise.toml", "LICENSE", "a/item.png", "docker/api/Dockerfile.dev", "a/.go"} {
				assert.False(t, Is(rel), rel)
			}
		})
	})
}

func Test_isGenerated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物を見分ける", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{
				"internal/gen/server.gen.go", "internal/gen/user.gen.sql.go", "openapi/openapi.gen.yaml",
				"internal/usecase/user/mock_user.go", "internal/domain/user/user_repository_mock.go",
			} {
				assert.True(t, isGenerated(rel), rel)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORM の DAO は、作り直す生成物として扱わない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isGenerated("internal/infrastructure/rdb/gormpoc/gen/model/outbox.gen.go"))
			assert.False(t, isGenerated("internal/infrastructure/rdb/dao/gen/system/model/outbox.gen.go"))
		})

		t.Run("名前の似た手書きのファイルを、生成物とみなさない", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{"openapi/my-openapi.gen.yaml", "internal/mock/user.go", "docs/mock_user.md"} {
				assert.False(t, isGenerated(rel), rel)
			}
		})
	})
}
